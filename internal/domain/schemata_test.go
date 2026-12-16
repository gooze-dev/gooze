package domain

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	original := []byte("//go:build !ignore_me\n\npackage sample\n" +
		"func Before() int { return 0 }\n" +
		"func Add(a, b int) int {x := a + b\n\t// pad so edit offset exceeds 2*innerStart, making edit.start-innerStart differ from edit.start%innerStart\n\treturn x + b\n}\n" +
		"func Pad() int { return 999 }\n" +
		"func Single(x int) int { return x + 1}\n" +
		"const pkgConst = 1\n" +
		"func WithLabel(xs []int) int { outer: for _, x := range xs { if x > 0 { break outer } }; return 0 }\n")
	mkEdit := func(src []byte, id, old, rep string) mutantEdit {
		start, end, r, ok := diffRange(src, []byte(strings.Replace(string(src), old, rep, 1)))
		require.True(t, ok)
		return mutantEdit{id: id, start: start, end: end, repl: r}
	}

	edits := []mutantEdit{
		mkEdit(original, "m-const", "pkgConst = 1", "pkgConst = 0"),
		mkEdit(original, "m-sub", "x + b", "x - b"),
		mkEdit(original, "m-mul", "x + b", "x * b"),
		mkEdit(original, "m-start", "x := a + b", "y := a + b"),
		mkEdit(original, "m-single", "x + 1}", "x + 2}"),
		mkEdit(original, "m-label", "x > 0", "x >= 0"),
	}

	pkgName, code, ranges, err := buildFileSchemata("", original, edits, map[string]bool{"m-mul": true})
	require.NoError(t, err)
	assert.Equal(t, "sample", pkgName)
	assert.NotContains(t, string(code), "//line ")

	included, lines := map[string]bool{}, strings.Split(string(code), "\n")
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

	// With lineFile set, //go:build stays at line 1 and //line directives preserve original file and line numbers
	// for declarations before, inside (case and default), and after rewritten functions.
	_, linedCode, _, err := buildFileSchemata("/repo/sample.go", original, edits, map[string]bool{"m-mul": true})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(linedCode), "//go:build !ignore_me\n\n//line /repo/sample.go:3\npackage sample\n"))
	assert.Contains(t, string(linedCode), "case \"m-sub\":\n//line /repo/sample.go:5\n")
	fset := token.NewFileSet()
	parsed, parseErr := parser.ParseFile(fset, "gooze_m_sample.go", linedCode, 0)
	require.NoError(t, parseErr)
	wantLines := map[string]int{"Before": 4, "Add": 5, "Pad": 9, "Single": 10, "WithLabel": 12}
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		pos := fset.Position(fn.Pos())
		assert.Equal(t, "/repo/sample.go", pos.Filename, fn.Name.Name)
		assert.Equal(t, wantLines[fn.Name.Name], pos.Line, fn.Name.Name)
		if fn.Name.Name == "Add" {
			for _, clause := range fn.Body.List[0].(*ast.SwitchStmt).Body.List {
				cc := clause.(*ast.CaseClause)
				assert.Equal(t, "/repo/sample.go", fset.Position(cc.Body[0].Pos()).Filename)
				assert.Equal(t, 5, fset.Position(cc.Body[0].Pos()).Line)
				assert.Equal(t, 7, fset.Position(cc.Body[1].Pos()).Line)
			}
		}
	}

	// No eligible mutants -> nil code/ranges; invalid Go -> error.
	pkgName, code, ranges, err = buildFileSchemata("", original, edits[:1], nil)
	require.NoError(t, err)
	assert.Equal(t, "sample", pkgName)
	assert.Nil(t, code)
	assert.Nil(t, ranges)

	_, _, _, err = buildFileSchemata("", []byte("package ???"), edits, nil)
	require.Error(t, err)

	// Inline comments before package still place //line at column 1; offset-0 package emits no leading blank line.
	for _, prefix := range []string{"", " ", "\t", "/* c */ "} {
		src := []byte(prefix + "package s\nfunc F(a, b int) int { return a + b }\n")
		_, out, _, err := buildFileSchemata("/repo/s.go", src, []mutantEdit{mkEdit(src, "m1", "+", "-")}, nil)
		require.NoError(t, err)
		wantPrefix := "//line /repo/s.go:1\npackage s\n"
		if prefix != "" {
			wantPrefix = prefix + "\n" + wantPrefix
		}
		assert.True(t, strings.HasPrefix(string(out), wantPrefix), "prefix=%q", prefix)
	}

	// Size cap boundary: 14-byte body * 2 edits = 28 bytes.
	assert.Equal(t, 256*1024, maxSchemataFuncBytes)
	origCap := maxSchemataFuncBytes
	t.Cleanup(func() { maxSchemataFuncBytes = origCap })

	small := []byte("package s\n\nfunc F(a, b int) int { return a + b }\n")
	sEdits := []mutantEdit{mkEdit(small, "m1", "+", "-"), mkEdit(small, "m2", "+", "*")}
	maxSchemataFuncBytes = 28
	_, code, ranges, err = buildFileSchemata("", small, sEdits, nil)
	require.NoError(t, err)
	assert.NotNil(t, code)
	assert.Len(t, ranges, 2)

	maxSchemataFuncBytes = 27
	_, code, ranges, err = buildFileSchemata("", small, sEdits, nil)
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
	orig := []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	fs := newStubFS("/repo", map[string][]byte{"calc/calc.go": orig, "one/a.go": []byte("y")})

	calcDir := filepath.Join("/repo", "calc")
	srcPath, onePath := filepath.Join(calcDir, "calc.go"), filepath.Join("/repo", "one", "a.go")
	mut1 := testMut(calcDir, "calc", "m1", "calc.go", subPlus(orig, "-"))
	mut2 := testMut(calcDir, "calc", "m2", "calc.go", subPlus(orig, "*"))
	mut3 := testMut(calcDir, "calc", "m3", "calc.go", subPlus(orig, "/"))
	mut4 := testMut(calcDir, "calc", "m4", "calc.go", subPlus(orig, "%"))
	source := mut1.Source
	gate, err := ParseCoverage([]byte("mode: set\ncalc/calc.go:3.1,3.50 1 1\ncalc/calc.go:99.1,99.10 1 0\n"))
	require.NoError(t, err)

	runner := &fakeSchemataRunner{
		badIDs: []string{"m3", "m4"},
		runResults: map[string]fakeRun{
			"m1": {out: "--- FAIL: TestAdd (0.00s)\n", err: errors.New("exit 1")},
			"m2": {out: "PASS\n"},
		},
	}

	spill, err := pkg.FromSlice([]m.Mutation{
		mut1, mut2, mut3, mut4,
		{ID: "m-eq", Source: source, Type: mgen.Arithmetic, Equivalent: &m.Equivalent{Rule: "eq"}, MutatedCode: mut1.MutatedCode},
		{ID: "m-notest", Source: rpt.Source{Origin: &rpt.File{FullPath: filepath.Join("/repo", "notest", "a.go")}}, Type: mgen.Arithmetic, MutatedCode: mut1.MutatedCode},
		{ID: "m-empty", Source: rpt.Source{Origin: &rpt.File{FullPath: filepath.Join("/repo", "empty", "a.go")}, Test: source.Test}, Type: mgen.Arithmetic},
		{ID: "m-one", Source: rpt.Source{Origin: &rpt.File{FullPath: onePath}, Test: source.Test}, Type: mgen.Arithmetic, MutatedCode: []byte("x")},
		{ID: "m-noorigin", Source: rpt.Source{Test: source.Test}, Type: mgen.Arithmetic, MutatedCode: mut1.MutatedCode},
		{ID: "m-uncov", Source: source, Type: mgen.Arithmetic, Line: 99, MutatedCode: mut1.MutatedCode},
	})
	require.NoError(t, err)
	defer spill.Close()

	orch := NewOrchestrator(fs, runner)
	for _, bad := range []struct {
		ws   WorkspaceMode
		orch Orchestrator
	}{{WorkspaceDeepCopy, orch}, {WorkspaceOverlay, nil}, {WorkspaceOverlay, plainOrchestrator{}}, {WorkspaceOverlay, NewOrchestrator(fs, nil)}} {
		assert.Nil(t, newSchemataCache(ctx, bad.ws, fs, bad.orch, spill, gate))
	}
	assert.NotNil(t, newSchemataCache(ctx, "", fs, orch, spill, gate))
	fs.reads = map[string]int{}

	cache := newSchemataCache(ctx, WorkspaceOverlay, fs, orch, spill, gate)
	require.NotNil(t, cache)
	assert.Equal(t, map[string]int{srcPath: 1, onePath: 1}, fs.reads)

	entry := cache.pkgs[calcDir]
	assert.Equal(t, schemataPending, entry.state)
	_, handled := cache.run(ctx, mut1)
	assert.False(t, handled)
	cache.prepare(ctx, m.Mutation{ID: "m1", Source: rpt.Source{Origin: source.Origin}}, 0)
	assert.Equal(t, 0, runner.compileCalls)

	cache.prepare(ctx, mut1, time.Nanosecond)
	assert.Equal(t, 5, runner.compileCalls)
	assert.True(t, runner.lastHasDeadline)
	assert.Contains(t, string(runner.lastFiles[srcPath]), "//line "+filepath.ToSlash(srcPath)+":")
	assert.Equal(t, schemataReady, entry.state)
	assert.Nil(t, entry.byFile)
	assert.Equal(t, map[string]int{srcPath: 2, onePath: 1}, fs.reads)

	// Nil and invalid-source guards.
	var nilCache *schemataCache
	nilCache.prepare(ctx, mut1, 0)
	nilCache.finish(mut1)
	nilCache.Close()
	_, handled = nilCache.run(ctx, mut1)
	assert.False(t, handled)
	for _, bad := range []rpt.Source{
		{Test: source.Test},
		{Origin: source.Origin},
		{Origin: &rpt.File{FullPath: filepath.Join("/repo", "unknown", "x.go")}, Test: source.Test},
	} {
		_, handled = cache.run(ctx, m.Mutation{ID: "m1", Source: bad})
		assert.False(t, handled)
	}

	fallback := &stubFallbackWorkspace{}
	ws := cache.wrap(fallback)

	res1, err := ws.Run(ctx, mut1)
	require.NoError(t, err)
	assert.Equal(t, rpt.Killed, res1[mgen.Arithmetic][0].Status)
	assert.Equal(t, "TestAdd", res1[mgen.Arithmetic][0].KilledBy)

	res2, err := ws.Run(ctx, mut2)
	require.NoError(t, err)
	assert.Equal(t, rpt.Survived, res2[mgen.Arithmetic][0].Status)

	res3, err := ws.Run(ctx, mut3)
	require.NoError(t, err)
	assert.Equal(t, 1, fallback.calls)
	assert.Equal(t, rpt.Survived, res3[mgen.Arithmetic][0].Status)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	resCanceled, handled := cache.run(canceled, mut1)
	assert.True(t, handled)
	assert.Equal(t, rpt.Timeout, resCanceled[mgen.Arithmetic][0].Status)

	// Per-package eviction on final tracked mutant; Close is idempotent.
	for _, mut := range []m.Mutation{{ID: "untracked", Source: source}, mut1, mut2, mut3} {
		cache.finish(mut)
	}
	assert.Equal(t, 0, runner.closeCalls)
	assert.Equal(t, schemataReady, entry.state)

	cache.finish(mut4)
	assert.Equal(t, 1, runner.closeCalls)
	assert.Equal(t, schemataClosed, entry.state)
	assert.Nil(t, entry.compiled)

	entry.state = schemataPending
	cache.finish(mut1)
	assert.Equal(t, schemataPending, entry.state)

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
	aSub, aMul, bSub := subPlus(origA, "-"), subPlus(origA, "*"), subPlus(origB, "-")

	for _, tc := range []struct {
		name                string
		files               map[string][]byte
		muts                [][3]string
		rootErr, compileErr error
		wantCalls           int
	}{
		{"fewer than two mutants", map[string][]byte{"a.go": origA}, [][3]string{{"a1", "a.go", aSub}}, nil, nil, 0},
		{"mixed package names pa<pb", map[string][]byte{"a.go": origA, "b.go": origB}, [][3]string{{"a1", "a.go", aSub}, {"b1", "b.go", bSub}}, nil, nil, 0},
		{"mixed package names pb>pa", map[string][]byte{"a.go": origB, "b.go": origA}, [][3]string{{"a1", "a.go", bSub}, {"b1", "b.go", aSub}}, nil, nil, 0},
		{"unreadable source", nil, [][3]string{{"a1", "a.go", aSub}, {"a2", "a.go", aMul}}, nil, nil, 0},
		{"FindProjectRoot error", map[string][]byte{"a.go": origA}, [][3]string{{"a1", "a.go", aSub}, {"a2", "a.go", aMul}}, errors.New("no go.mod"), nil, 0},
		{"unrelated compile failure", map[string][]byte{"a.go": origA}, [][3]string{{"a1", "a.go", aSub}, {"a2", "a.go", aMul}}, nil, errors.New("build failed"), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkgDir := filepath.Join("/repo", "p")
			muts := make([]m.Mutation, len(tc.muts))
			for i, s := range tc.muts {
				muts[i] = testMut(pkgDir, "p", s[0], s[1], s[2])
			}
			spill, err := pkg.FromSlice(muts)
			require.NoError(t, err)
			defer spill.Close()

			fs := newStubFS(pkgDir, tc.files)
			fs.rootErr = tc.rootErr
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

	t.Run("spill error and partial package files", func(t *testing.T) {
		pkgDir := filepath.Join("/repo", "p")
		origD := []byte("package pa\n\nfunc D(x int) int { return x + 2 }\n")
		origE := []byte("package pa\n\nfunc E(x int) int { return x + 3 }\n")
		fs := newStubFS(pkgDir, map[string][]byte{
			"a.go": origA, "b.go": []byte("package ???"), "c.go": []byte("package pa\n\nconst onlyConst = 1\n"), "d.go": origD, "e.go": origE,
		})

		runner := &fakeSchemataRunner{}
		orch := NewOrchestrator(fs, runner)
		mutA1 := testMut(pkgDir, "p", "a1", "a.go", aSub)

		badSpill, err := pkg.FromSlice([]m.Mutation{mutA1})
		require.NoError(t, err)
		require.NoError(t, badSpill.Close())
		assert.Nil(t, newSchemataCache(ctx, WorkspaceOverlay, fs, orch, badSpill, nil))

		spill, err := pkg.FromSlice([]m.Mutation{
			testMut(pkgDir, "p", "d1", "d.go", subPlus(origD, "-")),
			mutA1,
			testMut(pkgDir, "p", "badb", "b.go", "package !!!"),
			testMut(pkgDir, "p", "constc", "c.go", "package pa\n\nconst onlyConst = 0\n"),
			testMut(pkgDir, "p", "e1", "e.go", subPlus(origE, "-")),
		})
		require.NoError(t, err)
		defer spill.Close()

		c := newSchemataCache(ctx, WorkspaceOverlay, fs, orch, spill, nil)
		delete(fs.files, filepath.Join(pkgDir, "e.go"))
		c.prepare(ctx, mutA1, -time.Second)
		assert.Equal(t, 1, runner.compileCalls)
		assert.False(t, runner.lastHasDeadline)
		for _, skipped := range []string{"b.go", "c.go", "e.go"} {
			assert.NotContains(t, runner.lastFiles, filepath.Join(pkgDir, skipped))
		}
		assert.Equal(t, map[string]bool{"a1": true, "d1": true}, c.pkgs[pkgDir].included)
		c.Close()
	})
}

func TestSchemataCache_CheckTests(t *testing.T) {
	ctx := context.Background()
	orig := []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	calcDir := filepath.Join("/repo", "calc")
	mut1, mut2 := testMut(calcDir, "calc", "m1", "calc.go", subPlus(orig, "-")), testMut(calcDir, "calc", "m2", "calc.go", subPlus(orig, "*"))

	mk := func(runner *fakeSchemataRunner) (*schemataCache, *int, TestChecker) {
		fs := newStubFS("/repo", map[string][]byte{"calc/calc.go": orig})
		spill, err := pkg.FromSlice([]m.Mutation{mut1, mut2})
		require.NoError(t, err)
		t.Cleanup(func() { _ = spill.Close() })
		c := newSchemataCache(ctx, WorkspaceOverlay, fs, NewOrchestrator(fs, runner), spill, nil)
		t.Cleanup(c.Close)
		calls := 0
		return c, &calls, testCheckerFunc(func(context.Context, m.Mutation) error { calls++; return nil })
	}

	// Passing baseline compiles once and runs with ""; mutant run reuses the binary.
	r := &fakeSchemataRunner{runResults: map[string]fakeRun{"": {out: "PASS\n"}, "m1": {out: "--- FAIL: TestAdd (0.00s)\n", err: errors.New("exit 1")}}}
	c, fbCalls, fb := mk(r)
	require.NoError(t, c.checkTests(ctx, mut1, fb))
	res, ok := c.run(ctx, mut1)
	require.True(t, ok)
	assert.Equal(t, rpt.Killed, res[mgen.Arithmetic][0].Status)
	assert.Equal(t, 1, r.compileCalls)
	assert.Equal(t, 0, *fbCalls)
	assert.Equal(t, []string{"", "m1"}, r.runIDs)

	// Failing baseline returns FailingTestsError without fallback; finish evicts binary.
	failR := &fakeSchemataRunner{runResults: map[string]fakeRun{"": {out: "--- FAIL: TestAdd\n", err: ErrMemoryLimit}}}
	fc, fCalls, ffb := mk(failR)
	var failing *FailingTestsError
	require.ErrorAs(t, fc.checkTests(ctx, mut1, ffb), &failing)
	assert.True(t, failing.OverMemory)
	assert.Equal(t, 0, *fCalls)
	fc.finish(mut1)
	fc.finish(mut2)
	assert.Equal(t, 1, failR.closeCalls)

	// Compile failure and nil cache fall back; untracked mutants bypass schemata.
	bc, bCalls, bfb := mk(&fakeSchemataRunner{compileErr: errors.New("boom")})
	require.NoError(t, bc.checkTests(ctx, mut1, bfb))
	require.NoError(t, (*schemataCache)(nil).checkTests(ctx, mut1, bfb))
	assert.Equal(t, 2, *bCalls)
	_, ok = bc.run(ctx, testMut(calcDir, "calc", "untracked", "calc.go", subPlus(orig, "-")))
	assert.False(t, ok)

	// Cancellation during compile returns TimedOut without falling back.
	runCtx, cancel := context.WithCancel(ctx)
	cc, cCalls, cfb := mk(&fakeSchemataRunner{compileErr: context.Canceled, onCompile: func(context.Context) { cancel() }})
	require.ErrorAs(t, cc.checkTests(runCtx, mut1, cfb), &failing)
	assert.True(t, failing.TimedOut)
	assert.Equal(t, 0, *cCalls)
}

func TestSchemataCache_DuplicateID(t *testing.T) {
	ctx := context.Background()
	orig := []byte("package greet\n\nfunc Hello() string { return \"abc\" }\nfunc Extra() string { return \"xyz\" }\n")
	pkgDir := filepath.Join("/repo", "greet")
	sameCode := strings.Replace(string(orig), "\"abc\"", "\"\"", 1)

	mutRet := testMut(pkgDir, "greet", "same-id", "greet.go", sameCode)
	mutRet.Type = mgen.Return
	mutStr := testMut(pkgDir, "greet", "same-id", "greet.go", sameCode)
	mutStr.Type = mgen.Strings
	mutOther := testMut(pkgDir, "greet", "other-id", "greet.go", strings.Replace(string(orig), "\"xyz\"", "\"\"", 1))

	spill, err := pkg.FromSlice([]m.Mutation{mutRet, mutStr, mutOther})
	require.NoError(t, err)
	defer spill.Close()

	fs := newStubFS("/repo", map[string][]byte{"greet/greet.go": orig})
	runner := &fakeSchemataRunner{runResults: map[string]fakeRun{
		"same-id":  {out: "--- FAIL: TestHello (0.00s)\n", err: errors.New("exit 1")},
		"other-id": {out: "PASS\n"},
	}}
	cache := newSchemataCache(ctx, WorkspaceOverlay, fs, NewOrchestrator(fs, runner), spill, nil)
	require.NotNil(t, cache)
	defer cache.Close()

	cache.prepare(ctx, mutRet, 0)
	assert.Equal(t, 1, runner.compileCalls)
	code := runner.lastFiles[filepath.Join(pkgDir, "greet.go")]
	assert.Equal(t, 1, strings.Count(string(code), `case "same-id":`))
	_, parseErr := parser.ParseFile(token.NewFileSet(), "greet.go", code, 0)
	require.NoError(t, parseErr)

	for _, mut := range []m.Mutation{mutRet, mutStr} {
		res, handled := cache.run(ctx, mut)
		require.True(t, handled)
		assert.Equal(t, rpt.Killed, res[mut.Type][0].Status)
		cache.finish(mut)
		assert.Equal(t, 0, runner.closeCalls)
	}

	res, handled := cache.run(ctx, mutOther)
	require.True(t, handled)
	assert.Equal(t, rpt.Survived, res[mutOther.Type][0].Status)
	cache.finish(mutOther)
	assert.Equal(t, 1, runner.closeCalls)
}

func TestSchemataCache_ConcurrentRunAndClose(t *testing.T) {
	ctx := context.Background()
	orig := []byte("package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	calcDir := filepath.Join("/repo", "calc")
	mut1 := testMut(calcDir, "calc", "m1", "calc.go", subPlus(orig, "-"))
	mut1Dup := testMut(calcDir, "calc", "m1", "calc.go", subPlus(orig, "-"))
	mut1Dup.Type = mgen.Return
	mut2 := testMut(calcDir, "calc", "m2", "calc.go", subPlus(orig, "*"))

	// Parallel workers with duplicate IDs finish cleanly under -race.
	muts := []m.Mutation{mut1, mut1Dup, mut2, mut1, mut2}
	fs := newStubFS("/repo", map[string][]byte{"calc/calc.go": orig})
	spill, err := pkg.FromSlice(muts)
	require.NoError(t, err)
	defer spill.Close()

	runner := &fakeSchemataRunner{runResults: map[string]fakeRun{"m1": {out: "PASS\n"}, "m2": {out: "PASS\n"}}}
	cache := newSchemataCache(ctx, WorkspaceOverlay, fs, NewOrchestrator(fs, runner), spill, nil)
	defer cache.Close()

	var wg sync.WaitGroup
	for _, mut := range muts {
		wg.Add(1)
		go func(mut m.Mutation) {
			defer wg.Done()
			defer cache.finish(mut)
			cache.prepare(ctx, mut, 0)
			res, handled := cache.run(ctx, mut)
			assert.True(t, handled)
			assert.Equal(t, rpt.Survived, res[mut.Type][0].Status)
		}(mut)
	}
	wg.Wait()
	assert.Equal(t, 1, runner.compileCalls)
	assert.Equal(t, 1, runner.closeCalls)

	// Close waits for an in-flight Run to finish before removing the binary.
	inRun, releaseRun, closeDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	blockRunner := &fakeSchemataRunner{
		runResults: map[string]fakeRun{"m1": {out: "PASS\n"}},
		onRun:      func() { close(inRun); <-releaseRun },
	}
	spill2, err := pkg.FromSlice([]m.Mutation{mut1, mut2})
	require.NoError(t, err)
	defer spill2.Close()

	cache2 := newSchemataCache(ctx, WorkspaceOverlay, fs, NewOrchestrator(fs, blockRunner), spill2, nil)
	cache2.prepare(ctx, mut1, 0)

	runDone := make(chan m.Result, 1)
	go func() {
		res, _ := cache2.run(ctx, mut1)
		runDone <- res
	}()
	<-inRun

	go func() { cache2.Close(); close(closeDone) }()
	select {
	case <-closeDone:
		t.Fatal("Close returned while Run was still in flight")
	case <-time.After(10 * time.Millisecond):
	}

	close(releaseRun)
	assert.Equal(t, rpt.Survived, (<-runDone)[mut1.Type][0].Status)
	<-closeDone
	assert.Equal(t, 1, blockRunner.closeCalls)
	_, handled := cache2.run(ctx, mut1)
	assert.False(t, handled)
}

func subPlus(src []byte, op string) string { return strings.Replace(string(src), "+", op, 1) }

func testMut(pkgDir, shortPkg, id, file, code string) m.Mutation {
	return m.Mutation{
		ID: id, Type: mgen.Arithmetic, Line: 3, MutatedCode: []byte(code),
		Source: rpt.Source{
			Origin: &rpt.File{FullPath: filepath.Join(pkgDir, file), ShortPath: shortPkg + "/" + file},
			Test:   &rpt.File{FullPath: filepath.Join(pkgDir, "a_test.go"), ShortPath: shortPkg + "/a_test.go"},
		},
	}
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
	files   map[string][]byte
	reads   map[string]int
	rootErr error
}

func newStubFS(base string, relFiles map[string][]byte) *stubSchemataFS {
	files := make(map[string][]byte, len(relFiles))
	for rel, data := range relFiles {
		files[filepath.Join(base, filepath.FromSlash(rel))] = data
	}
	return &stubSchemataFS{files: files, reads: map[string]int{}}
}

func (f *stubSchemataFS) ReadFile(_ context.Context, path m.Path) ([]byte, error) {
	f.reads[string(path)]++
	data, ok := f.files[string(path)]
	if !ok {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func (f *stubSchemataFS) FindProjectRoot(_ context.Context, _ m.Path) (m.Path, error) {
	return "/repo", f.rootErr
}

type fakeRun struct {
	out string
	err error
}

type fakeSchemataRunner struct {
	TestRunnerAdapter
	mu              sync.Mutex
	badIDs          []string
	compileErr      error
	onCompile       func(context.Context)
	onRun           func()
	compileCalls    int
	closeCalls      int
	closed          bool
	lastHasDeadline bool
	lastFiles       map[string][]byte
	runResults      map[string]fakeRun
	runIDs          []string
}

func (r *fakeSchemataRunner) CompilePackage(ctx context.Context, _, _, _ string, files map[string][]byte) (CompiledPackage, string, error) {
	r.mu.Lock()
	r.compileCalls++
	attempt := r.compileCalls
	_, r.lastHasDeadline = ctx.Deadline()
	r.lastFiles = files
	hook := r.onCompile
	r.mu.Unlock()

	if hook != nil {
		hook(ctx)
	}
	if attempt > 10 {
		panic("unexpected retry loop in CompilePackage")
	}
	if r.compileErr != nil {
		return nil, "fatal compiler error", r.compileErr
	}
	for _, badID := range r.badIDs {
		for origPath, code := range files {
			for i, line := range strings.Split(string(code), "\n") {
				if strings.Contains(line, strconv.Quote(badID)) {
					if strings.Contains(string(code), "//line ") {
						return nil, filepath.ToSlash(origPath) + ":3:1: simulated error", errors.New("compile error")
					}
					return nil, SchemataFilePrefix + filepath.Base(origPath) + ":" + strconv.Itoa(i+1) + ":1: simulated error", errors.New("compile error")
				}
			}
		}
	}

	return r, "", nil
}

func (r *fakeSchemataRunner) Run(_ context.Context, mutantID string, _ []string) (string, error) {
	r.mu.Lock()
	closed := r.closed
	r.runIDs = append(r.runIDs, mutantID)
	res, hook := r.runResults[mutantID], r.onRun
	r.mu.Unlock()

	if closed {
		return "", errors.New("run after close")
	}
	if hook != nil {
		hook()
	}

	return res.out, res.err
}

func (r *fakeSchemataRunner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.closeCalls++
	return nil
}
