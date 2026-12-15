package adapter

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

func TestOther(t *testing.T) {}
`)

	ovDir := t.TempDir()
	mutated := filepath.Join(ovDir, "calc.go")
	helper := filepath.Join(ovDir, "gooze_schemata_active.go")
	overlay := filepath.Join(ovDir, "overlay.json")
	binName := "calc.test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(ovDir, binName)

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

	// Selecting only TestOther passes even with the mutant active.
	out, err = runner.RunTestBinary(context.Background(), root, root, binPath, "m-sub", []string{"TestOther"})
	require.NoError(t, err, "selected run output: %s", out)

	// Skipping TestAdd passes even with the mutant active.
	runner.SkipTests(".", []string{"TestAdd"})
	out, err = runner.RunTestBinary(context.Background(), root, root, binPath, "m-sub", nil)
	require.NoError(t, err, "skipped run output: %s", out)
}

func TestBinaryTestFlags(t *testing.T) {
	got := binaryTestFlags([]string{"-tags=integration", "-race", "-short", "-skip=TestSlow", "-test.parallel=2"})
	assert.Equal(t, []string{"-test.short", "-test.skip=TestSlow", "-test.parallel=2"}, got)
}
