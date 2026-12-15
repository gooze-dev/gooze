package adapter

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalTestRunnerAdapter_PackageCoverage(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\nfunc Sub(a, b int) int {\n\treturn a - b\n}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal()\n\t}\n}\n"), 0o600))

	coverage, err := NewLocalTestRunnerAdapter().TestCoverage(context.Background(), dir, filepath.Join(dir, "p_test.go"), false)
	require.NoError(t, err)

	tests, measured := coverage.At("p.go", 4, 11)
	assert.True(t, measured)
	assert.Len(t, tests, 1, "one run of every test covers Add")

	tests, measured = coverage.At("p.go", 8, 11)
	assert.True(t, measured)
	assert.Empty(t, tests, "no test runs Sub")
}

func TestLocalTestRunnerAdapter_PerTestCoverageFallbackAndErrors(t *testing.T) {
	t.Run("custom test flag falls back to go test", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n\nimport (\n\t\"flag\"\n\t\"testing\"\n)\n\nvar custom = flag.Bool(\"custom\", false, \"\")\n\nfunc TestAdd(t *testing.T) {\n\tif !*custom || Add(1, 2) != 3 {\n\t\tt.Fatal()\n\t}\n}\n"), 0o600))

		a := NewLocalTestRunnerAdapter()
		a.SetTestFlags([]string{"-custom=true"})

		coverage, err := a.TestCoverage(context.Background(), dir, filepath.Join(dir, "p_test.go"), true)
		require.NoError(t, err)

		tests, measured := coverage.At("p.go", 4, 11)
		assert.True(t, measured)
		assert.Equal(t, []string{"TestAdd"}, tests)
	})

	t.Run("missing binary fails compiled binary listing", func(t *testing.T) {
		dir := t.TempDir()
		_, err := NewLocalTestRunnerAdapter().binaryPerTestCoverage(context.Background(), dir, filepath.Join(dir, "p_test.go"), dir, filepath.Join(dir, "missing"))
		require.ErrorContains(t, err, "list tests:")
	})

	t.Run("uncompilable package fails fallback listing", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n\nfunc Broken(\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {}\n"), 0o600))

		_, err := NewLocalTestRunnerAdapter().TestCoverage(context.Background(), dir, filepath.Join(dir, "p_test.go"), true)
		require.ErrorContains(t, err, "list tests:")
	})
}
