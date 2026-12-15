package adapter

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalTestRunnerAdapter_SchemataCompileAndRun(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		p := filepath.Join(root, name)
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		return p
	}

	write("go.mod", "module calc\n\ngo 1.26\n")
	source := write("calc.go", "package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	write("calc_test.go", "package calc\nimport \"testing\"\nfunc TestAdd(t *testing.T) { if Add(2, 3) != 5 { t.Fatal(\"sum\") } }\nfunc TestOther(t *testing.T) {}\n")

	rewritten := []byte("package calc\nfunc Add(a, b int) int {\nswitch __goozeActiveMutant {\ncase \"m-sub\":\nreturn a - b\ndefault:\nreturn a + b\n}\n}\n")

	runner := NewLocalTestRunnerAdapter()
	compiled, out, err := runner.CompilePackage(context.Background(), root, root, "calc", map[string][]byte{source: rewritten})
	require.NoError(t, err, "compile output: %s", out)

	out, err = compiled.Run(context.Background(), "", nil)
	require.NoError(t, err, "default run: %s", out)

	out, err = compiled.Run(context.Background(), "m-sub", nil)
	require.Error(t, err)
	assert.Contains(t, out, "--- FAIL: TestAdd")

	out, err = compiled.Run(context.Background(), "m-sub", []string{"TestOther"})
	require.NoError(t, err, "selected run: %s", out)

	runner.SkipTests(".", []string{"TestAdd"})
	out, err = compiled.Run(context.Background(), "m-sub", nil)
	require.NoError(t, err, "skipped run: %s", out)

	tmpDir := compiled.(*compiledPackage).tmpDir
	require.NoError(t, compiled.Close())
	_, statErr := os.Stat(tmpDir)
	assert.ErrorIs(t, statErr, os.ErrNotExist)

	// Compile failure cleans up temp dir and returns error.
	badPkg, _, err := runner.CompilePackage(context.Background(), root, root, "calc", map[string][]byte{source: []byte("package calc\nfunc Broken(")})
	require.Error(t, err)
	assert.Nil(t, badPkg)

	// Package with no test files produces no binary and returns error.
	noTests := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(noTests, "go.mod"), []byte("module nt\n\ngo 1.26\n"), 0o600))
	ntSrc := filepath.Join(noTests, "nt.go")
	require.NoError(t, os.WriteFile(ntSrc, []byte("package nt\nfunc F() int { return 1 }\n"), 0o600))
	ntPkg, _, err := runner.CompilePackage(context.Background(), noTests, noTests, "nt", map[string][]byte{ntSrc: []byte("package nt\nfunc F() int { return 1 }\n")})
	require.Error(t, err)
	assert.Nil(t, ntPkg)
}

func TestSchemataHelpers(t *testing.T) {
	assert.Equal(t, []string{"-test.short", "-test.skip=TestSlow", "-test.cpuprofile=cpu.out", "-test.parallel=2"}, binaryTestFlags([]string{"-tags=integration", "-race", "-short", "-skip=TestSlow", "-cpuprofile=cpu.out", "-test.parallel=2"}))
	assert.Equal(t, "pkg.test.exe", schemataBinaryName("windows"))
	assert.Equal(t, "pkg.test", schemataBinaryName("linux"))
	assert.Equal(t, "pkg.test", schemataBinaryName("zos"))

	// Unwritable temp dir fails writeSchemataOverlay cleanly.
	_, err := writeSchemataOverlay(filepath.Join(t.TempDir(), "missing"), "/pkg", "calc", map[string][]byte{"/pkg/a.go": []byte("package calc\n")})
	require.Error(t, err)
	_, err = writeSchemataOverlay(filepath.Join(t.TempDir(), "missing"), "/pkg", "calc", nil)
	require.Error(t, err)
}

func TestLocalTestRunnerAdapter_SchemataLineDirectives(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		p := filepath.Join(root, name)
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		return p
	}

	write("go.mod", "module trace\n\ngo 1.26\n")
	source := write("trace.go", "package trace\n\nimport \"runtime\"\n\nfunc First(x int) (int, string, int) {\n\t_, file, line, _ := runtime.Caller(0)\n\treturn x + 1, file, line\n}\n\nfunc Second() (string, int) {\n\t_, file, line, _ := runtime.Caller(0)\n\treturn file, line\n}\n")
	write("trace_test.go", "package trace\nimport (\n\t\"path/filepath\"\n\t\"testing\"\n)\nfunc TestLines(t *testing.T) {\n\tval, f1, l1 := First(1)\n\tf2, l2 := Second()\n\tif filepath.Base(f1) != \"trace.go\" || l1 != 6 || filepath.Base(f2) != \"trace.go\" || l2 != 11 {\n\t\tt.Fatalf(\"got (%s:%d, %s:%d)\", f1, l1, f2, l2)\n\t}\n\tif val != 2 {\n\t\tt.Fatalf(\"mutated val=%d at %s:%d\", val, f1, l1)\n\t}\n}\n")

	slashSrc := filepath.ToSlash(source)
	rewritten := []byte("package trace\n\nimport \"runtime\"\n\nfunc First(x int) (int, string, int) {\nswitch __goozeActiveMutant {\ncase \"m1\":\n//line " + slashSrc + ":5\n\n\t_, file, line, _ := runtime.Caller(0)\n\treturn x - 1, file, line\n\ndefault:\n//line " + slashSrc + ":5\n\n\t_, file, line, _ := runtime.Caller(0)\n\treturn x + 1, file, line\n\n}\n//line " + slashSrc + ":8\n}\n\nfunc Second() (string, int) {\n\t_, file, line, _ := runtime.Caller(0)\n\treturn file, line\n}\n")

	runner := NewLocalTestRunnerAdapter()
	compiled, out, err := runner.CompilePackage(context.Background(), root, root, "trace", map[string][]byte{source: rewritten})
	require.NoError(t, err, "compile output: %s", out)
	defer func() { _ = compiled.Close() }()

	out, err = compiled.Run(context.Background(), "", nil)
	require.NoError(t, err, "default run: %s", out)

	out, err = compiled.Run(context.Background(), "m1", nil)
	require.Error(t, err)
	assert.Contains(t, out, "mutated val=0 at "+slashSrc+":6")
}
