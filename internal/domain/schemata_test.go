package domain

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestBuildFileSchemata(t *testing.T) {
	original := []byte(`package sample

func Add(a, b int) int {x := a + b
	// pad so edit offset exceeds innerStart (making - differ from / and %)
	return x + b
}

func Pad() int { return 999 }

func Single(x int) int { return x + 1}

const pkgConst = 1

func WithLabel(xs []int) int {
outer:
	for _, x := range xs {
		if x > 0 {
			break outer
		}
	}
	return 0
}
`)
	mkEdit := func(id, old, rep string) mutantEdit {
		start, end, r, ok := diffRange(original, []byte(strings.Replace(string(original), old, rep, 1)))
		require.True(t, ok)
		return mutantEdit{id: id, start: start, end: end, repl: r}
	}

	edits := []mutantEdit{
		mkEdit("m-const", "pkgConst = 1", "pkgConst = 0"),
		mkEdit("m-sub", "x + b", "x - b"),
		mkEdit("m-mul", "x + b", "x * b"),
		mkEdit("m-start", "x := a + b", "y := a + b"),
		mkEdit("m-single", "x + 1}", "x + 2}"),
		mkEdit("m-label", "x > 0", "x >= 0"),
	}

	pkgName, code, ranges, err := buildFileSchemata(original, edits, map[string]bool{"m-mul": true})
	require.NoError(t, err)
	assert.Equal(t, "sample", pkgName)

	included := map[string]bool{}
	lines := strings.Split(string(code), "\n")
	for _, r := range ranges {
		included[r.id] = true
		assert.Equal(t, "case "+strconv.Quote(r.id)+":", lines[r.start-1])
		assert.GreaterOrEqual(t, r.end, r.start)
	}

	assert.Equal(t, map[string]bool{"m-sub": true, "m-start": true, "m-single": true}, included)
	assert.Contains(t, string(code), "func Pad() int { return 999 }")
	assert.Contains(t, string(code), "return x - b")
	assert.Contains(t, string(code), "y := a + b")

	_, parseErr := parser.ParseFile(token.NewFileSet(), "sample.go", code, 0)
	require.NoError(t, parseErr)

	// No eligible mutants -> nil code/ranges; invalid Go -> error.
	pkgName, code, ranges, err = buildFileSchemata(original, edits[:1], nil)
	require.NoError(t, err)
	assert.Equal(t, "sample", pkgName)
	assert.Nil(t, code)
	assert.Nil(t, ranges)

	_, _, _, err = buildFileSchemata([]byte("package ???"), edits, nil)
	require.Error(t, err)

	// Size cap boundary: body " return x + 1" is 13 bytes * 1 edit; check exact cap on 2 edits.
	assert.Equal(t, 256*1024, maxSchemataFuncBytes)
	origCap := maxSchemataFuncBytes
	t.Cleanup(func() { maxSchemataFuncBytes = origCap })

	small := []byte("package s\n\nfunc F(a, b int) int { return a + b }\n")
	sEdits := []mutantEdit{
		func() mutantEdit { s, e, r, _ := diffRange(small, []byte(strings.Replace(string(small), "+", "-", 1))); return mutantEdit{"m1", s, e, r} }(),
		func() mutantEdit { s, e, r, _ := diffRange(small, []byte(strings.Replace(string(small), "+", "*", 1))); return mutantEdit{"m2", s, e, r} }(),
	}
	maxSchemataFuncBytes = 28 // 14-byte body * 2 edits
	_, code, ranges, err = buildFileSchemata(small, sEdits, nil)
	require.NoError(t, err)
	assert.NotNil(t, code)
	assert.Len(t, ranges, 2)

	maxSchemataFuncBytes = 27
	_, code, ranges, err = buildFileSchemata(small, sEdits, nil)
	require.NoError(t, err)
	assert.Nil(t, code)
	assert.Empty(t, ranges)
}

func TestDiffRangeAndOffendingMutants(t *testing.T) {
	_, _, _, ok := diffRange([]byte("same"), []byte("same"))
	assert.False(t, ok)

	for _, tc := range []struct {
		a, b, repl string
		start, end int
	}{
		{"a", "b", "b", 0, 1},
		{"ab", "axb", "x", 1, 1},
		{"axb", "ab", "", 1, 2},
		{"az", "ab", "b", 1, 2},
		{"ab", "az", "z", 1, 2},
		{"aa", "aaa", "a", 2, 2},
		{"aba", "acba", "c", 1, 1},
	} {
		start, end, repl, ok := diffRange([]byte(tc.a), []byte(tc.b))
		require.True(t, ok)
		assert.Equal(t, tc.start, start)
		assert.Equal(t, tc.end, end)
		assert.Equal(t, tc.repl, string(repl))
	}

	byBase := map[string][]mutantLineRange{
		"a.go": {{id: "m1", start: 10, end: 14}, {id: "m2", start: 15, end: 19}, {id: "m3", start: 20, end: 24}},
	}
	out := "/tmp/gooze_m_a.go:10:5: start\n/tmp/gooze_m_a.go:17:5: mid\n/tmp/gooze_m_a.go:24:5: end\n/dep/a.go:10:5: unrelated dep file with same basename\n"
	assert.Equal(t, map[string]bool{"m1": true, "m2": true, "m3": true}, offendingMutants(out, byBase))
}

func TestSchemataCache_Lifecycle(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	srcPath := filepath.Join(root, "calc", "calc.go")
	testPath := filepath.Join(root, "calc", "calc_test.go")
	onePath := filepath.Join(root, "one", "a.go")
	original := []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	require.NoError(t, os.MkdirAll(filepath.Dir(srcPath), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Dir(onePath), 0o750))
	require.NoError(t, os.WriteFile(srcPath, original, 0o600))
	require.NoError(t, os.WriteFile(onePath, []byte("y"), 0o600))

	source := rpt.Source{
		Origin: &rpt.File{FullPath: srcPath, ShortPath: "calc/calc.go"},
		Test:   &rpt.File{FullPath: testPath, ShortPath: "calc/calc_test.go"},
	}
	mkMut := func(id, op string) m.Mutation {
		return m.Mutation{ID: id, Source: source, Type: mgen.Arithmetic, Line: 3, MutatedCode: []byte(strings.Replace(string(original), "a + b", "a "+op+" b", 1))}
	}
	mut1, mut2, mut3, mut4 := mkMut("m1", "-"), mkMut("m2", "*"), mkMut("m3", "/"), mkMut("m4", "%")
	gate, err := ParseCoverage([]byte("mode: set\ncalc/calc.go:3.1,3.50 1 1\ncalc/calc.go:99.1,99.10 1 0\n"))
	require.NoError(t, err)

	fs := &stubSchemataFS{root: m.Path(root), reads: map[string]int{}}
	runner := &fakeSchemataRunner{
		badByAttempt: []string{"m3", "m4"},
		runResults: map[string]struct {
			out string
			err error
		}{
			"m1": {out: "--- FAIL: TestAdd (0.00s)\n", err: errors.New("exit 1")},
			"m2": {out: "PASS\n"},
		},
	}

	spill, err := pkg.FromSlice([]m.Mutation{
		mut1, mut2, mut3, mut4,
		{ID: "m-eq", Source: source, Type: mgen.Arithmetic, Equivalent: &m.Equivalent{Rule: "eq"}, MutatedCode: mut1.MutatedCode},
		{ID: "m-notest", Source: rpt.Source{Origin: &rpt.File{FullPath: filepath.Join(root, "notest", "a.go")}}, Type: mgen.Arithmetic, MutatedCode: mut1.MutatedCode},
		{ID: "m-empty", Source: rpt.Source{Origin: &rpt.File{FullPath: filepath.Join(root, "empty", "a.go")}, Test: source.Test}, Type: mgen.Arithmetic},
		{ID: "m-one", Source: rpt.Source{Origin: &rpt.File{FullPath: onePath}, Test: source.Test}, Type: mgen.Arithmetic, MutatedCode: []byte("x")},
		{ID: "m-noorigin", Source: rpt.Source{Test: source.Test}, Type: mgen.Arithmetic, MutatedCode: mut1.MutatedCode},
		{ID: "m-uncov", Source: source, Type: mgen.Arithmetic, Line: 99, MutatedCode: mut1.MutatedCode},
	})
	require.NoError(t, err)
	defer spill.Close()

	orch := NewOrchestrator(fs, runner)
	assert.Nil(t, newSchemataCache(ctx, WorkspaceDeepCopy, fs, orch, spill, gate))
	assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fs, nil, spill, gate))
	assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fs, plainOrchestrator{}, spill, gate))
	assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fs, NewOrchestrator(fs, nil), spill, gate))
	assert.NotNil(t, newSchemataCache(ctx, "", fs, orch, spill, gate))
	fs.reads = map[string]int{}

	cache := newSchemataCache(ctx, WorkspaceOverlay, fs, orch, spill, gate)
	require.NotNil(t, cache)
	assert.Equal(t, 1, fs.reads[srcPath])
	assert.Equal(t, 0, fs.reads[filepath.Join(root, "notest", "a.go")])
	assert.Equal(t, 0, fs.reads[filepath.Join(root, "empty", "a.go")])
	assert.Equal(t, 1, fs.reads[onePath])

	entry := cache.pkgs[filepath.Dir(srcPath)]
	assert.Equal(t, schemataPending, entry.state)
	_, handled := cache.run(ctx, mut1)
	assert.False(t, handled)
	// prepare ignores mutations missing Test or Origin without compiling.
	cache.prepare(ctx, m.Mutation{ID: "m1", Source: rpt.Source{Origin: source.Origin}}, 0)
	assert.Equal(t, 0, runner.compileCalls)

	cache.prepare(ctx, mut1, time.Nanosecond)
	assert.Equal(t, 3, runner.compileCalls)
	assert.True(t, runner.lastHasDeadline)
	assert.Equal(t, schemataReady, entry.state)
	assert.Equal(t, 2, fs.reads[srcPath])
	assert.Equal(t, 1, fs.reads[onePath])

	// Nil/missing-source guards.
	var nilCache *schemataCache
	nilCache.prepare(ctx, mut1, 0)
	nilCache.finish(mut1)
	nilCache.Close()
	_, handled = nilCache.run(ctx, mut1)
	assert.False(t, handled)
	_, handled = cache.run(ctx, m.Mutation{ID: "m1", Source: rpt.Source{Test: source.Test}})
	assert.False(t, handled)
	_, handled = cache.run(ctx, m.Mutation{ID: "m1", Source: rpt.Source{Origin: source.Origin}})
	assert.False(t, handled)
	_, handled = cache.run(ctx, m.Mutation{ID: "m1", Source: rpt.Source{Origin: &rpt.File{FullPath: filepath.Join(root, "unknown", "x.go")}, Test: source.Test}})
	assert.False(t, handled)

	fallback := &stubFallbackWorkspace{}
	ws := cache.wrap(fallback)

	res1, err := ws.Run(ctx, mut1)
	require.NoError(t, err)
	assert.Equal(t, rpt.Killed, res1[mgen.Arithmetic][0].Status)
	assert.Equal(t, "TestAdd", res1[mgen.Arithmetic][0].KilledBy)

	res2, err := ws.Run(ctx, mut2)
	require.NoError(t, err)
	assert.Equal(t, rpt.Survived, res2[mgen.Arithmetic][0].Status)

	// Excluded mutant falls back to underlying workspace.
	res3, err := ws.Run(ctx, mut3)
	require.NoError(t, err)
	assert.Equal(t, 1, fallback.calls)
	assert.Equal(t, rpt.Survived, res3[mgen.Arithmetic][0].Status)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	resCanceled, handled := cache.run(canceled, mut1)
	assert.True(t, handled)
	assert.Equal(t, rpt.Timeout, resCanceled[mgen.Arithmetic][0].Status)

	// Per-package eviction: untracked and non-final mutants keep the binary alive; final mutant closes it.
	cache.finish(m.Mutation{ID: "untracked", Source: source})
	cache.finish(mut1)
	cache.finish(mut2)
	cache.finish(mut3)
	assert.Equal(t, 0, runner.closeCalls)
	assert.Equal(t, schemataReady, entry.state)

	cache.finish(mut4)
	assert.Equal(t, 1, runner.closeCalls)
	assert.Equal(t, schemataClosed, entry.state)

	// Extra finish below zero does not close again.
	entry.state = schemataPending
	cache.finish(mut1)
	assert.Equal(t, schemataPending, entry.state)

	// Running after close hits the non-ready state switch and falls back; Close is idempotent.
	cache.Close()
	assert.Equal(t, schemataClosed, entry.state)
	_, handled = cache.run(ctx, mut1)
	assert.False(t, handled)
	cache.Close()
	assert.Equal(t, 1, runner.closeCalls)
}

func TestSchemataCache_FallbackCases(t *testing.T) {
	ctx := context.Background()
	origA := []byte("package pa\n\nfunc A(x int) int { return x + 1 }\n")
	origB := []byte("package pb\n\nfunc B(x int) int { return x + 1 }\n")

	for _, tc := range []struct {
		name       string
		files      map[string][]byte
		muts       [][3]string // id, relFile, mutatedContent
		rootErr    error
		compileErr error
		wantCalls  int
	}{
		{
			name:      "fewer than two mutants",
			files:     map[string][]byte{"a.go": origA},
			muts:      [][3]string{{"a1", "a.go", strings.Replace(string(origA), "+", "-", 1)}},
			wantCalls: 0,
		},
		{
			name:  "mixed package names pa<pb",
			files: map[string][]byte{"a.go": origA, "b.go": origB},
			muts: [][3]string{
				{"a1", "a.go", strings.Replace(string(origA), "+", "-", 1)},
				{"b1", "b.go", strings.Replace(string(origB), "+", "-", 1)},
			},
			wantCalls: 0,
		},
		{
			name:  "mixed package names pb>pa",
			files: map[string][]byte{"a.go": origB, "b.go": origA},
			muts: [][3]string{
				{"a1", "a.go", strings.Replace(string(origB), "+", "-", 1)},
				{"b1", "b.go", strings.Replace(string(origA), "+", "-", 1)},
			},
			wantCalls: 0,
		},
		{
			name:  "unreadable source",
			files: map[string][]byte{},
			muts: [][3]string{
				{"a1", "a.go", strings.Replace(string(origA), "+", "-", 1)},
				{"a2", "a.go", strings.Replace(string(origA), "+", "*", 1)},
			},
			wantCalls: 0,
		},
		{
			name:  "FindProjectRoot error",
			files: map[string][]byte{"a.go": origA},
			muts: [][3]string{
				{"a1", "a.go", strings.Replace(string(origA), "+", "-", 1)},
				{"a2", "a.go", strings.Replace(string(origA), "+", "*", 1)},
			},
			rootErr:   errors.New("no go.mod"),
			wantCalls: 0,
		},
		{
			name:  "unrelated compile failure",
			files: map[string][]byte{"a.go": origA},
			muts: [][3]string{
				{"a1", "a.go", strings.Replace(string(origA), "+", "-", 1)},
				{"a2", "a.go", strings.Replace(string(origA), "+", "*", 1)},
			},
			compileErr: errors.New("build failed"),
			wantCalls:  1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pkgDir := filepath.Join(root, "p")
			require.NoError(t, os.MkdirAll(pkgDir, 0o750))
			for name, data := range tc.files {
				require.NoError(t, os.WriteFile(filepath.Join(pkgDir, name), data, 0o600))
			}

			var muts []m.Mutation
			for _, spec := range tc.muts {
				muts = append(muts, m.Mutation{
					ID: spec[0], Type: mgen.Arithmetic, MutatedCode: []byte(spec[2]),
					Source: rpt.Source{
						Origin: &rpt.File{FullPath: filepath.Join(pkgDir, spec[1]), ShortPath: "p/" + spec[1]},
						Test:   &rpt.File{FullPath: filepath.Join(pkgDir, "a_test.go"), ShortPath: "p/a_test.go"},
					},
				})
			}

			spill, err := pkg.FromSlice(muts)
			require.NoError(t, err)
			defer spill.Close()

			fs := &stubSchemataFS{root: m.Path(root), rootErr: tc.rootErr, reads: map[string]int{}}
			runner := &fakeSchemataRunner{compileErr: tc.compileErr}
			cache := newSchemataCache(ctx, WorkspaceOverlay, fs, NewOrchestrator(fs, runner), spill, nil)
			cache.prepare(ctx, muts[0], 0)

			assert.Equal(t, tc.wantCalls, runner.compileCalls)
			assert.False(t, runner.lastHasDeadline)
			if len(tc.files) == 0 {
				assert.Nil(t, cache.pkgs[pkgDir])
			} else {
				assert.Equal(t, schemataClosed, cache.pkgs[pkgDir].state)
			}
			_, handled := cache.run(ctx, muts[0])
			assert.False(t, handled)
			cache.Close()
		})
	}

	// Spill Range error returns nil; unparseable and zero-eligible files are skipped while two 1-mutant files compile together.
	t.Run("spill error and partial package files", func(t *testing.T) {
		root := t.TempDir()
		pkgDir := filepath.Join(root, "p")
		require.NoError(t, os.MkdirAll(pkgDir, 0o750))
		origC := []byte("package pa\n\nconst onlyConst = 1\n")
		origD := []byte("package pa\n\nfunc D(x int) int { return x + 2 }\n")
		origE := []byte("package pa\n\nfunc E(x int) int { return x + 3 }\n")
		for name, data := range map[string][]byte{"a.go": origA, "b.go": []byte("package ???"), "c.go": origC, "d.go": origD, "e.go": origE} {
			require.NoError(t, os.WriteFile(filepath.Join(pkgDir, name), data, 0o600))
		}

		mk := func(id, name, code string) m.Mutation {
			return m.Mutation{
				ID: id, Type: mgen.Arithmetic, MutatedCode: []byte(code),
				Source: rpt.Source{
					Origin: &rpt.File{FullPath: filepath.Join(pkgDir, name), ShortPath: "p/" + name},
					Test:   &rpt.File{FullPath: filepath.Join(pkgDir, "a_test.go"), ShortPath: "p/a_test.go"},
				},
			}
		}

		badSpill, err := pkg.FromSlice([]m.Mutation{mk("a1", "a.go", strings.Replace(string(origA), "+", "-", 1))})
		require.NoError(t, err)
		require.NoError(t, badSpill.Close())
		fs := &stubSchemataFS{root: m.Path(root), reads: map[string]int{}}
		runner := &fakeSchemataRunner{}
		orch := NewOrchestrator(fs, runner)
		assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fs, orch, badSpill, nil))

		mutA1 := mk("a1", "a.go", strings.Replace(string(origA), "+", "-", 1))
		spill, err := pkg.FromSlice([]m.Mutation{
			mk("d1", "d.go", strings.Replace(string(origD), "+", "-", 1)),
			mutA1,
			mk("badb", "b.go", "package !!!"),
			mk("constc", "c.go", "package pa\n\nconst onlyConst = 0\n"),
			mk("e1", "e.go", strings.Replace(string(origE), "+", "-", 1)),
		})
		require.NoError(t, err)
		defer spill.Close()

		c := newSchemataCache(ctx, WorkspaceOverlay, fs, orch, spill, nil)
		require.NoError(t, os.Remove(filepath.Join(pkgDir, "e.go")))
		c.prepare(ctx, mutA1, -time.Second)
		assert.Equal(t, 1, runner.compileCalls)
		assert.False(t, runner.lastHasDeadline)
		assert.NotContains(t, runner.lastFiles, filepath.Join(pkgDir, "b.go"))
		assert.NotContains(t, runner.lastFiles, filepath.Join(pkgDir, "c.go"))
		assert.NotContains(t, runner.lastFiles, filepath.Join(pkgDir, "e.go"))
		assert.True(t, c.pkgs[pkgDir].included["a1"])
		assert.True(t, c.pkgs[pkgDir].included["d1"])
		c.Close()
	})
}

type plainOrchestrator struct{ Orchestrator }

type stubFallbackWorkspace struct{ calls int }

func (s *stubFallbackWorkspace) Run(_ context.Context, mut m.Mutation) (m.Result, error) {
	s.calls++
	return resultForStatus(mut, rpt.Survived), nil
}

func (*stubFallbackWorkspace) Close(context.Context) {}

type stubSchemataFS struct {
	SourceFSAdapter
	root    m.Path
	rootErr error
	reads   map[string]int
}

func (f *stubSchemataFS) ReadFile(_ context.Context, path m.Path) ([]byte, error) {
	f.reads[string(path)]++
	return os.ReadFile(string(path))
}

func (f *stubSchemataFS) FindProjectRoot(_ context.Context, _ m.Path) (m.Path, error) {
	return f.root, f.rootErr
}

type fakeSchemataRunner struct {
	TestRunnerAdapter
	badByAttempt    []string
	compileErr      error
	compileCalls    int
	closeCalls      int
	lastHasDeadline bool
	lastFiles       map[string][]byte
	runResults      map[string]struct {
		out string
		err error
	}
}

func (r *fakeSchemataRunner) CompilePackage(ctx context.Context, _, _, _ string, files map[string][]byte) (CompiledPackage, string, error) {
	r.compileCalls++
	_, r.lastHasDeadline = ctx.Deadline()
	r.lastFiles = files
	if r.compileCalls > 10 {
		panic("unexpected retry loop in CompilePackage")
	}

	if r.compileErr != nil {
		return nil, "fatal compiler error", r.compileErr
	}

	if r.compileCalls <= len(r.badByAttempt) {
		badID := r.badByAttempt[r.compileCalls-1]
		for origPath, code := range files {
			for i, line := range strings.Split(string(code), "\n") {
				if strings.Contains(line, strconv.Quote(badID)) {
					return nil, SchemataFilePrefix + filepath.Base(origPath) + ":" + strconv.Itoa(i+1) + ":1: simulated error", errors.New("compile error")
				}
			}
		}
	}

	return &fakeCompiledPackage{runner: r}, "", nil
}

type fakeCompiledPackage struct{ runner *fakeSchemataRunner }

func (p *fakeCompiledPackage) Run(_ context.Context, mutantID string, _ []string) (string, error) {
	res := p.runner.runResults[mutantID]
	return res.out, res.err
}

func (p *fakeCompiledPackage) Close() error {
	p.runner.closeCalls++
	return nil
}
