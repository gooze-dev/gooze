package domain

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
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

func TestBuildFileSchemata_RewritesEligibleFunctionsAndSkipsUnsupported(t *testing.T) {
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

	mutConst := m.Mutation{ID: "m-const", MutatedCode: []byte(strings.Replace(string(original), "pkgConst = 1", "pkgConst = 0", 1))}
	mutAddSub := m.Mutation{ID: "m-sub", MutatedCode: []byte(strings.Replace(string(original), "x + b", "x - b", 1))}
	mutAddMul := m.Mutation{ID: "m-mul", MutatedCode: []byte(strings.Replace(string(original), "x + b", "x * b", 1))}
	// Starts at the exact first byte of Add's body (innerStart) and ends at innerEnd.
	mutAddStart := m.Mutation{ID: "m-start", MutatedCode: []byte(strings.Replace(string(original), "x := a + b", "y := a + b", 1))}
	mutSingle := m.Mutation{ID: "m-single", MutatedCode: []byte(strings.Replace(string(original), "x + 1}", "x + 2}", 1))}
	mutLabel := m.Mutation{ID: "m-label", MutatedCode: []byte(strings.Replace(string(original), "x > 0", "x >= 0", 1))}

	edits := testEditsFromMutations(original, []m.Mutation{mutConst, mutAddSub, mutAddMul, mutAddStart, mutSingle, mutLabel})
	pkgName, code, ranges, err := buildFileSchemata(original, edits, map[string]bool{"m-mul": true})
	require.NoError(t, err)

	included := map[string]bool{}
	for _, r := range ranges {
		included[r.id] = true
	}

	assert.Equal(t, "sample", pkgName)
	assert.True(t, included["m-sub"])
	assert.True(t, included["m-start"])
	assert.True(t, included["m-single"])
	assert.False(t, included["m-mul"])
	assert.False(t, included["m-const"])
	assert.False(t, included["m-label"])
	// Unmutated functions must not be wrapped in an empty switch, and mutated bodies must preserve exact slices.
	assert.Contains(t, string(code), "func Pad() int { return 999 }")
	assert.Contains(t, string(code), "return x - b")
	assert.Contains(t, string(code), "y := a + b")

	// Recorded line ranges must match the exact case lines in the rewritten output.
	lines := strings.Split(string(code), "\n")
	for _, r := range ranges {
		assert.Equal(t, "case "+strconv.Quote(r.id)+":", lines[r.start-1])
		assert.GreaterOrEqual(t, r.end, r.start)
	}

	// Rewritten file must parse cleanly as valid Go.
	fset := token.NewFileSet()
	_, parseErr := parser.ParseFile(fset, "sample.go", code, 0)
	require.NoError(t, parseErr, "rewritten code:\n%s", string(code))

	// File with no eligible mutants returns nil code and ranges.
	pkgName, code, ranges, err = buildFileSchemata(original, testEditsFromMutations(original, []m.Mutation{mutConst, mutLabel}), nil)
	require.NoError(t, err)
	assert.Equal(t, "sample", pkgName)
	assert.Nil(t, code)
	assert.Nil(t, ranges)

	// Invalid Go source returns a parse error.
	_, _, _, err = buildFileSchemata([]byte("package ???"), edits, nil)
	require.Error(t, err)
}

func TestBuildFileSchemata_RespectsSizeCap(t *testing.T) {
	assert.Equal(t, 256*1024, maxSchemataFuncBytes)

	original := []byte("package sample\n\nfunc F(a, b int) int { return a + b }\n")
	// Inner body is " return a + b " (14 bytes). With 2 edits, expanded size is 28 bytes.
	edits := testEditsFromMutations(original, []m.Mutation{
		{ID: "m1", MutatedCode: []byte(strings.Replace(string(original), "a + b", "a - b", 1))},
		{ID: "m2", MutatedCode: []byte(strings.Replace(string(original), "a + b", "a * b", 1))},
	})

	origCap := maxSchemataFuncBytes
	t.Cleanup(func() { maxSchemataFuncBytes = origCap })

	// Exactly at the cap: included.
	maxSchemataFuncBytes = 28
	_, code, ranges, err := buildFileSchemata(original, edits, nil)
	require.NoError(t, err)
	assert.NotNil(t, code)
	assert.Len(t, ranges, 2)

	// One byte below the cap: skipped.
	maxSchemataFuncBytes = 27
	_, code, ranges, err = buildFileSchemata(original, edits, nil)
	require.NoError(t, err)
	assert.Nil(t, code)
	assert.Empty(t, ranges)
}

func TestDiffRange(t *testing.T) {
	_, _, _, ok := diffRange([]byte("same"), []byte("same"))
	assert.False(t, ok)

	start, end, repl, ok := diffRange([]byte("a"), []byte("b"))
	require.True(t, ok)
	assert.Equal(t, 0, start)
	assert.Equal(t, 1, end)
	assert.Equal(t, []byte("b"), repl)

	// Pure insertion and pure deletion.
	start, end, repl, ok = diffRange([]byte("ab"), []byte("axb"))
	require.True(t, ok)
	assert.Equal(t, 1, start)
	assert.Equal(t, 1, end)
	assert.Equal(t, []byte("x"), repl)

	start, end, repl, ok = diffRange([]byte("axb"), []byte("ab"))
	require.True(t, ok)
	assert.Equal(t, 1, start)
	assert.Equal(t, 2, end)
	assert.Empty(t, repl)

	// Non-equal trailing bytes in both byte-order directions.
	start, end, repl, ok = diffRange([]byte("az"), []byte("ab"))
	require.True(t, ok)
	assert.Equal(t, 1, start)
	assert.Equal(t, 2, end)
	assert.Equal(t, []byte("b"), repl)

	start, end, repl, ok = diffRange([]byte("ab"), []byte("az"))
	require.True(t, ok)
	assert.Equal(t, 1, start)
	assert.Equal(t, 2, end)
	assert.Equal(t, []byte("z"), repl)
}

func TestOffendingMutants(t *testing.T) {
	byBase := map[string][]mutantLineRange{
		"m0_a.go": {
			{id: "m1", start: 10, end: 14},
			{id: "m2", start: 15, end: 19},
			{id: "m3", start: 20, end: 24},
		},
	}

	out := strings.Join([]string{
		"/tmp/m0_a.go:10:5: start line hit",
		"/tmp/m0_a.go:17:5: interior line hit",
		"/tmp/m0_a.go:24:5: end line hit",
		"/tmp/other.go:10:5: ignored file",
	}, "\n")

	assert.Equal(t, map[string]bool{"m1": true, "m2": true, "m3": true}, offendingMutants(out, byBase))
}

func TestSchemataBinaryName(t *testing.T) {
	assert.Equal(t, "pkg.test.exe", schemataBinaryName("windows"))
	assert.Equal(t, "pkg.test", schemataBinaryName("linux"))
	assert.Equal(t, "pkg.test", schemataBinaryName("zos"))
}

func TestSchemataCache_LifecycleRetryFallbackAndClose(t *testing.T) {
	ctx := context.Background()
	srcPath := "/repo/calc/calc.go"
	testPath := "/repo/calc/calc_test.go"
	original := []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	source := rpt.Source{
		Origin: &rpt.File{FullPath: srcPath, ShortPath: "calc/calc.go"},
		Test:   &rpt.File{FullPath: testPath, ShortPath: "calc/calc_test.go"},
	}

	mut1 := m.Mutation{ID: "m1", Source: source, Type: mgen.Arithmetic, Line: 3, MutatedCode: []byte(strings.Replace(string(original), "a + b", "a - b", 1))}
	mut2 := m.Mutation{ID: "m2", Source: source, Type: mgen.Arithmetic, Line: 3, MutatedCode: []byte(strings.Replace(string(original), "a + b", "a * b", 1))}
	mut3 := m.Mutation{ID: "m3", Source: source, Type: mgen.Arithmetic, Line: 3, MutatedCode: []byte(strings.Replace(string(original), "a + b", "a / b", 1))}
	mut4 := m.Mutation{ID: "m4", Source: source, Type: mgen.Arithmetic, Line: 3, MutatedCode: []byte(strings.Replace(string(original), "a + b", "a % b", 1))}
	mutEq := m.Mutation{ID: "m-eq", Source: source, Type: mgen.Arithmetic, Equivalent: &m.Equivalent{Rule: "eq"}, MutatedCode: mut1.MutatedCode}
	mutNoTest := m.Mutation{ID: "m-notest", Source: rpt.Source{Origin: &rpt.File{FullPath: "/repo/notest/a.go", ShortPath: "notest/a.go"}}, Type: mgen.Arithmetic, MutatedCode: mut1.MutatedCode}
	mutEmpty := m.Mutation{ID: "m-empty", Source: rpt.Source{Origin: &rpt.File{FullPath: "/repo/empty/a.go", ShortPath: "empty/a.go"}, Test: source.Test}, Type: mgen.Arithmetic}
	mutOneByte := m.Mutation{ID: "m-one", Source: rpt.Source{Origin: &rpt.File{FullPath: "/repo/one/a.go", ShortPath: "one/a.go"}, Test: source.Test}, Type: mgen.Arithmetic, MutatedCode: []byte("x")}
	mutNoOrigin := m.Mutation{ID: "m-noorigin", Source: rpt.Source{Test: source.Test}, Type: mgen.Arithmetic, MutatedCode: mut1.MutatedCode}
	mutUncovered := m.Mutation{ID: "m-uncov", Source: source, Type: mgen.Arithmetic, Line: 99, MutatedCode: mut1.MutatedCode}

	gate, err := ParseCoverage([]byte("mode: set\ncalc/calc.go:3.1,3.50 1 1\ncalc/calc.go:99.1,99.10 1 0\n"))
	require.NoError(t, err)

	fs := newMemSchemataFS("/repo", map[string][]byte{
		srcPath:        original,
		"/repo/one/a.go": []byte("y"),
	})
	runner := &fakeSchemataRunner{
		fs: fs,
		// Fail attempt 1 on m3, fail attempt 2 on m4, succeed on attempt 3 with m1+m2.
		badByAttempt: []string{"m3", "m4"},
		runResults: map[string]struct {
			out string
			err error
		}{
			"m1": {out: "--- FAIL: TestAdd (0.00s)\n", err: errors.New("exit 1")},
			"m2": {out: "PASS\n", err: nil},
		},
	}

	spill, err := pkg.FromSlice([]m.Mutation{mut1, mut2, mut3, mut4, mutEq, mutNoTest, mutEmpty, mutOneByte, mutNoOrigin, mutUncovered})
	require.NoError(t, err)
	defer spill.Close()

	// Deep-copy, non-schemata runner, and nil runner return nil; empty WorkspaceMode means overlay.
	assert.Nil(t, newSchemataCache(ctx, WorkspaceDeepCopy, fs, runner, spill, gate))
	assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fs, nil, spill, gate))
	assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fs, &plainTestCommand{}, spill, gate))
	assert.NotNil(t, newSchemataCache(ctx, "", fs, runner, spill, gate))
	fs.reads = map[string]int{}

	cache := newSchemataCache(ctx, WorkspaceOverlay, fs, runner, spill, gate)
	require.NotNil(t, cache)
	// Original source file was read only once despite 4 indexed mutants; skipped files were not read.
	assert.Equal(t, 1, fs.reads[srcPath])
	assert.Equal(t, 0, fs.reads["/repo/notest/a.go"])
	assert.Equal(t, 0, fs.reads["/repo/empty/a.go"])
	assert.Equal(t, 1, fs.reads["/repo/one/a.go"])

	// Prepare triggers 3 compile attempts (excluding m3, then m4, then succeeding with m1+m2).
	cache.prepare(ctx, mut1)
	assert.Equal(t, 3, runner.compileCalls)

	// Nil-safe and missing origin/test guards (using included ID "m1" to verify early return).
	var nilCache *schemataCache
	nilCache.prepare(ctx, mut1)
	nilCache.Close(ctx)
	_, ok := nilCache.run(ctx, mut1)
	assert.False(t, ok)
	_, ok = cache.run(ctx, mutNoOrigin)
	assert.False(t, ok)
	_, ok = cache.run(ctx, m.Mutation{ID: "m1", Source: rpt.Source{Origin: source.Origin}})
	assert.False(t, ok)

	// Included mutants run through schemataWorkspace; excluded mutants fall back to fallbackWS.
	fallback := &stubFallbackWorkspace{}
	ws := &schemataWorkspace{Workspace: fallback, schemata: cache}

	res1, err := ws.Run(ctx, mut1)
	require.NoError(t, err)
	assert.Equal(t, rpt.Killed, res1[mgen.Arithmetic][0].Status)
	assert.Equal(t, "TestAdd", res1[mgen.Arithmetic][0].KilledBy)

	res2, err := ws.Run(ctx, mut2)
	require.NoError(t, err)
	assert.Equal(t, rpt.Survived, res2[mgen.Arithmetic][0].Status)

	// Excluded mutant m3 falls back to underlying workspace.
	res3, err := ws.Run(ctx, mut3)
	require.NoError(t, err)
	assert.Equal(t, 1, fallback.calls)
	assert.Equal(t, rpt.Survived, res3[mgen.Arithmetic][0].Status)

	// Canceled context returns Timeout without invoking runner or fallback.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	resCanceled, handled := cache.run(canceled, mut1)
	assert.True(t, handled)
	assert.Equal(t, rpt.Timeout, resCanceled[mgen.Arithmetic][0].Status)

	// Close deletes the compiled temp dir and clears binPath.
	cache.Close(ctx)
	assert.Len(t, fs.removed, 1)
	_, handled = cache.run(ctx, mut1)
	assert.False(t, handled)
}

func TestSchemataCache_FallbackEdgeCases(t *testing.T) {
	ctx := context.Background()
	srcA := "/repo/p/a.go"
	srcB := "/repo/p/b.go"
	origA := []byte("package pa\n\nfunc A(x int) int { return x + 1 }\n")
	origB := []byte("package pb\n\nfunc B(x int) int { return x + 1 }\n")
	sourceA := rpt.Source{
		Origin: &rpt.File{FullPath: srcA, ShortPath: "p/a.go"},
		Test:   &rpt.File{FullPath: "/repo/p/a_test.go", ShortPath: "p/a_test.go"},
	}
	sourceB := rpt.Source{
		Origin: &rpt.File{FullPath: srcB, ShortPath: "p/b.go"},
		Test:   &rpt.File{FullPath: "/repo/p/a_test.go", ShortPath: "p/a_test.go"},
	}

	mutA1 := m.Mutation{ID: "a1", Source: sourceA, Type: mgen.Arithmetic, MutatedCode: []byte(strings.Replace(string(origA), "+", "-", 1))}
	mutA2 := m.Mutation{ID: "a2", Source: sourceA, Type: mgen.Arithmetic, MutatedCode: []byte(strings.Replace(string(origA), "+", "*", 1))}
	mutB1 := m.Mutation{ID: "b1", Source: sourceB, Type: mgen.Arithmetic, MutatedCode: []byte(strings.Replace(string(origB), "+", "-", 1))}

	// Single mutant (< 2) falls back without compiling.
	t.Run("fewer than two mutants", func(t *testing.T) {
		fs := newMemSchemataFS("/repo", map[string][]byte{srcA: origA})
		runner := &fakeSchemataRunner{fs: fs}
		spill, err := pkg.FromSlice([]m.Mutation{mutA1})
		require.NoError(t, err)
		defer spill.Close()

		c := newSchemataCache(ctx, WorkspaceOverlay, fs, runner, spill, nil)
		c.prepare(ctx, mutA1)
		assert.Equal(t, 0, runner.compileCalls)
		assert.Len(t, fs.removed, 1)
		assert.Empty(t, c.pkgs[filepath.Dir(srcA)].tmpDir)
		_, handled := c.run(ctx, mutA1)
		assert.False(t, handled)
		c.Close(ctx)
		assert.Len(t, fs.removed, 1)
	})

	// Mixed package names in one directory (both pa < pb and pb > pa) fall back.
	t.Run("mixed package names", func(t *testing.T) {
		for _, files := range []map[string][]byte{
			{srcA: origA, srcB: origB},
			{srcA: origB, srcB: origA},
		} {
			fs := newMemSchemataFS("/repo", files)
			runner := &fakeSchemataRunner{fs: fs}
			m1 := m.Mutation{ID: "a1", Source: sourceA, Type: mgen.Arithmetic, MutatedCode: []byte(strings.Replace(string(files[srcA]), "+", "-", 1))}
			m2 := m.Mutation{ID: "b1", Source: sourceB, Type: mgen.Arithmetic, MutatedCode: []byte(strings.Replace(string(files[srcB]), "+", "-", 1))}
			spill, err := pkg.FromSlice([]m.Mutation{m1, m2})
			require.NoError(t, err)

			c := newSchemataCache(ctx, WorkspaceOverlay, fs, runner, spill, nil)
			c.prepare(ctx, m1)
			assert.Equal(t, 0, runner.compileCalls)
			c.Close(ctx)
			_ = spill.Close()
		}
	})

	// Unreadable source file, FindProjectRoot error, CreateTempDir error, WriteFile errors, missing binary, and Range error all fall back cleanly.
	t.Run("io and build errors", func(t *testing.T) {
		spill, err := pkg.FromSlice([]m.Mutation{mutA1, mutA2})
		require.NoError(t, err)
		defer spill.Close()

		// Unreadable source during indexMutation.
		fsMissing := newMemSchemataFS("/repo", map[string][]byte{})
		cMissing := newSchemataCache(ctx, WorkspaceOverlay, fsMissing, &fakeSchemataRunner{fs: fsMissing}, spill, nil)
		cMissing.prepare(ctx, mutA1)
		_, handled := cMissing.run(ctx, mutA1)
		assert.False(t, handled)

		// FindProjectRoot error.
		fsNoRoot := newMemSchemataFS("/repo", map[string][]byte{srcA: origA})
		fsNoRoot.rootErr = errors.New("no go.mod")
		cNoRoot := newSchemataCache(ctx, WorkspaceOverlay, fsNoRoot, &fakeSchemataRunner{fs: fsNoRoot}, spill, nil)
		cNoRoot.prepare(ctx, mutA1)
		_, handled = cNoRoot.run(ctx, mutA1)
		assert.False(t, handled)

		// CreateTempDir error.
		fsNoTmp := newMemSchemataFS("/repo", map[string][]byte{srcA: origA})
		fsNoTmp.tmpErr = errors.New("no tmp")
		cNoTmp := newSchemataCache(ctx, WorkspaceOverlay, fsNoTmp, &fakeSchemataRunner{fs: fsNoTmp}, spill, nil)
		cNoTmp.prepare(ctx, mutA1)
		_, handled = cNoTmp.run(ctx, mutA1)
		assert.False(t, handled)

		// WriteFile failures on rewritten file, helper file, and overlay.json clean up tmpDir.
		for _, failAt := range []string{"m0_a.go", "gooze_schemata_active.go", "overlay.json"} {
			fsW := newMemSchemataFS("/repo", map[string][]byte{srcA: origA})
			fsW.failWrite = failAt
			cW := newSchemataCache(ctx, WorkspaceOverlay, fsW, &fakeSchemataRunner{fs: fsW}, spill, nil)
			cW.prepare(ctx, mutA1)
			assert.Len(t, fsW.removed, 1)
			assert.Empty(t, cW.pkgs[filepath.Dir(srcA)].tmpDir)
			_, handled = cW.run(ctx, mutA1)
			assert.False(t, handled)
		}

		// Compile succeeds without creating binary -> FileInfo error triggers fallback.
		fsNoBin := newMemSchemataFS("/repo", map[string][]byte{srcA: origA})
		rNoBin := &fakeSchemataRunner{fs: fsNoBin, skipWriteBin: true}
		cNoBin := newSchemataCache(ctx, WorkspaceOverlay, fsNoBin, rNoBin, spill, nil)
		cNoBin.prepare(ctx, mutA1)
		assert.Equal(t, 1, rNoBin.compileCalls)
		_, handled = cNoBin.run(ctx, mutA1)
		assert.False(t, handled)

		// Compile fails with unrelated error (no matching mutant line) -> falls back after 1 attempt.
		fsFail := newMemSchemataFS("/repo", map[string][]byte{srcA: origA})
		rFail := &fakeSchemataRunner{fs: fsFail, compileErr: errors.New("build failed")}
		cFail := newSchemataCache(ctx, WorkspaceOverlay, fsFail, rFail, spill, nil)
		cFail.prepare(ctx, mutA1)
		assert.Equal(t, 1, rFail.compileCalls)
		_, handled = cFail.run(ctx, mutA1)
		assert.False(t, handled)

		// Mutations spill Range error returns nil cache.
		badSpill, err := pkg.FromSlice([]m.Mutation{mutA1})
		require.NoError(t, err)
		require.NoError(t, badSpill.Close())
		assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fsNoBin, rNoBin, badSpill, nil))

		// Unparseable file and zero-eligible-mutant file are skipped while two 1-mutant files compile together.
		srcC := "/repo/p/c.go"
		srcD := "/repo/p/d.go"
		origC := []byte("package pa\n\nconst onlyConst = 1\n")
		origD := []byte("package pa\n\nfunc D(x int) int { return x + 2 }\n")
		sourceC := rpt.Source{Origin: &rpt.File{FullPath: srcC, ShortPath: "p/c.go"}, Test: sourceA.Test}
		sourceD := rpt.Source{Origin: &rpt.File{FullPath: srcD, ShortPath: "p/d.go"}, Test: sourceA.Test}
		fsMixed := newMemSchemataFS("/repo", map[string][]byte{
			srcA: origA,
			srcB: []byte("package ???"),
			srcC: origC,
			srcD: origD,
		})
		rMixed := &fakeSchemataRunner{fs: fsMixed}
		mBadB := m.Mutation{ID: "badb", Source: sourceB, Type: mgen.Arithmetic, MutatedCode: []byte("package !!!")}
		mConstC := m.Mutation{ID: "constc", Source: sourceC, Type: mgen.Numbers, MutatedCode: []byte("package pa\n\nconst onlyConst = 0\n")}
		mD1 := m.Mutation{ID: "d1", Source: sourceD, Type: mgen.Arithmetic, MutatedCode: []byte(strings.Replace(string(origD), "+", "-", 1))}
		spillMixed, err := pkg.FromSlice([]m.Mutation{mutA1, mBadB, mConstC, mD1})
		require.NoError(t, err)
		defer spillMixed.Close()
		cMixed := newSchemataCache(ctx, WorkspaceOverlay, fsMixed, rMixed, spillMixed, nil)
		cMixed.prepare(ctx, mutA1)
		assert.Equal(t, 1, rMixed.compileCalls)
		assert.True(t, cMixed.pkgs[filepath.Dir(srcA)].included["a1"])
		assert.True(t, cMixed.pkgs[filepath.Dir(srcA)].included["d1"])
		assert.False(t, cMixed.pkgs[filepath.Dir(srcA)].included["constc"])
		var mixedOv overlay
		require.NoError(t, json.Unmarshal(fsMixed.files[rMixed.lastOverlay], &mixedOv))
		assert.NotContains(t, mixedOv.Replace, srcB)
		assert.NotContains(t, mixedOv.Replace, srcC)
		cMixed.Close(ctx)
		_ = mutB1
	})
}

func testEditsFromMutations(original []byte, mutations []m.Mutation) []mutantEdit {
	edits := make([]mutantEdit, 0, len(mutations))
	for _, mut := range mutations {
		start, end, repl, ok := diffRange(original, mut.MutatedCode)
		if !ok {
			continue
		}

		edits = append(edits, mutantEdit{id: mut.ID, start: start, end: end, repl: repl})
	}

	return edits
}

type plainTestCommand struct{}

func (*plainTestCommand) SetTestFlags([]string)      {}
func (*plainTestCommand) SetMemoryLimit(int64)       {}
func (*plainTestCommand) SetDiskLimit(int64)         {}
func (*plainTestCommand) SkipTests(string, []string) {}

type stubFallbackWorkspace struct{ calls int }

func (s *stubFallbackWorkspace) Run(_ context.Context, mut m.Mutation) (m.Result, error) {
	s.calls++
	return resultForStatus(mut, rpt.Survived), nil
}

func (*stubFallbackWorkspace) Close(context.Context) {}

type memSchemataFS struct {
	SourceFSAdapter
	root      m.Path
	files     map[string][]byte
	reads     map[string]int
	removed   []m.Path
	rootErr   error
	tmpErr    error
	failWrite string
	tmpSeq    int
}

func newMemSchemataFS(root string, files map[string][]byte) *memSchemataFS {
	copied := make(map[string][]byte, len(files))
	for k, v := range files {
		copied[k] = v
	}

	return &memSchemataFS{root: m.Path(root), files: copied, reads: map[string]int{}}
}

func (f *memSchemataFS) ReadFile(_ context.Context, path m.Path) ([]byte, error) {
	f.reads[string(path)]++
	data, ok := f.files[string(path)]
	if !ok {
		return nil, os.ErrNotExist
	}

	return data, nil
}

func (f *memSchemataFS) WriteFile(_ context.Context, path m.Path, content []byte, _ os.FileMode) error {
	if f.failWrite != "" && filepath.Base(string(path)) == f.failWrite {
		return errors.New("write failed")
	}

	f.files[string(path)] = append([]byte(nil), content...)

	return nil
}

func (f *memSchemataFS) FindProjectRoot(_ context.Context, _ m.Path) (m.Path, error) {
	return f.root, f.rootErr
}

func (f *memSchemataFS) CreateTempDir(_ context.Context, pattern string) (m.Path, error) {
	if f.tmpErr != nil {
		return "", f.tmpErr
	}

	f.tmpSeq++

	return m.Path("/tmp/" + strings.TrimSuffix(pattern, "*") + strconv.Itoa(f.tmpSeq)), nil
}

func (f *memSchemataFS) RemoveAll(_ context.Context, path m.Path) error {
	f.removed = append(f.removed, path)
	return nil
}

func (f *memSchemataFS) JoinPath(_ context.Context, elem ...string) m.Path {
	return m.Path(filepath.Join(elem...))
}

func (f *memSchemataFS) FileInfo(_ context.Context, path m.Path) (os.FileInfo, error) {
	if _, ok := f.files[string(path)]; !ok {
		return nil, os.ErrNotExist
	}

	return fakeFileInfo{}, nil
}

type fakeFileInfo struct{}

func (fakeFileInfo) Name() string       { return "pkg.test" }
func (fakeFileInfo) Size() int64        { return 1 }
func (fakeFileInfo) Mode() fs.FileMode  { return 0o755 }
func (fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (fakeFileInfo) IsDir() bool        { return false }
func (fakeFileInfo) Sys() any           { return nil }

type fakeSchemataRunner struct {
	plainTestCommand
	fs           *memSchemataFS
	badByAttempt []string
	compileErr   error
	skipWriteBin bool
	compileCalls int
	lastOverlay  string
	runResults   map[string]struct {
		out string
		err error
	}
}

func (r *fakeSchemataRunner) CompileTestBinary(_ context.Context, _, _, overlayPath, outPath string) (string, error) {
	r.compileCalls++
	r.lastOverlay = overlayPath
	if r.compileCalls > 10 {
		panic("unexpected retry loop in CompileTestBinary")
	}
	if r.compileErr != nil {
		return "fatal compiler error", r.compileErr
	}

	if r.compileCalls <= len(r.badByAttempt) {
		badID := r.badByAttempt[r.compileCalls-1]
		var ov overlay
		_ = json.Unmarshal(r.fs.files[overlayPath], &ov)
		for _, rewrittenPath := range ov.Replace {
			lines := strings.Split(string(r.fs.files[rewrittenPath]), "\n")
			for i, line := range lines {
				if strings.Contains(line, strconv.Quote(badID)) {
					return rewrittenPath + ":" + strconv.Itoa(i+1) + ":1: simulated compile error", errors.New("compile error")
				}
			}
		}
	}

	if !r.skipWriteBin {
		r.fs.files[outPath] = []byte("bin")
	}

	return "", nil
}

func (r *fakeSchemataRunner) RunTestBinary(_ context.Context, _, _, _, mutantID string, _ []string) (string, error) {
	res := r.runResults[mutantID]
	return res.out, res.err
}
