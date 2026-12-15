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
	write := func(path, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}

	source := filepath.Join(root, "calc.go")
	write(filepath.Join(root, "go.mod"), "module calc\n\ngo 1.26\n")
	write(source, "package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	write(filepath.Join(root, "calc_test.go"), `package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("wrong sum")
	}
}
`)

	ovDir := t.TempDir()
	mutated := filepath.Join(ovDir, "calc.go")
	helper := filepath.Join(ovDir, "gooze_schemata_active.go")
	overlay := filepath.Join(ovDir, "overlay.json")
	binPath := filepath.Join(ovDir, "calc.test")

	write(mutated, `package calc

func Add(a, b int) int {
switch __goozeActiveMutant {
case "m-sub":
 return a - b
default:
 return a + b
}
}
`)
	write(helper, "package calc\n\nimport __gooze_os \"os\"\n\nvar __goozeActiveMutant = __gooze_os.Getenv(\"GOOZE_ACTIVE_MUTANT\")\n")
	write(overlay, `{"Replace":{"`+filepath.ToSlash(source)+`":"`+filepath.ToSlash(mutated)+`","`+filepath.ToSlash(filepath.Join(root, "gooze_schemata_active.go"))+`":"`+filepath.ToSlash(helper)+`"}}`)

	runner := NewLocalTestRunnerAdapter()
	out, err := runner.CompileTestBinary(context.Background(), root, source, overlay, binPath)
	require.NoError(t, err, "compile output: %s", out)

	// Unmutated default passes.
	out, err = runner.RunTestBinary(context.Background(), root, root, binPath, "", nil)
	require.NoError(t, err, "default run output: %s", out)

	// Active mutant fails and names TestAdd.
	out, err = runner.RunTestBinary(context.Background(), root, root, binPath, "m-sub", nil)
	require.Error(t, err)
	assert.Contains(t, out, "--- FAIL: TestAdd")
}

func TestSplitSchemataFlags(t *testing.T) {
	build, test, ok := splitSchemataFlags([]string{"-tags=integration", "-short", "-skip=TestSlow", "-test.parallel=2"})
	require.True(t, ok)
	assert.Equal(t, []string{"-tags=integration"}, build)
	assert.Equal(t, []string{"-test.short", "-test.skip=TestSlow", "-test.parallel=2"}, test)

	_, _, ok = splitSchemataFlags([]string{"-customflag=1"})
	assert.False(t, ok)
}
