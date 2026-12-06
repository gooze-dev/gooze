package adapter

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gooze.dev/pkg/gooze/internal/domain"
)

// These tests exercise LocalTestRunnerAdapter against the real example
// modules in the repo instead of embedding Go source in strings.

func TestLocalTestRunnerAdapter_RunGoTest_Success(t *testing.T) {
	adapter := NewLocalTestRunnerAdapter()

	// Use the basic example module and run its tests via ./...
	workDir := filepath.Join("..", "..", "examples", "basic")
	testTarget := "./..."

	out, err := adapter.RunGoTest(context.Background(), workDir, testTarget, "")
	if err != nil {
		t.Fatalf("RunGoTest() error = %v, output = %s", err, out)
	}

	// We don't assert exact text, just that it looks like go test output.
	if !strings.Contains(out, "=== RUN") && !strings.Contains(out, "ok ") {
		t.Fatalf("RunGoTest() output does not look like go test output: %q", out)
	}
}

func TestLocalTestRunnerAdapter_RunGoTest_Failure(t *testing.T) {
	adapter := NewLocalTestRunnerAdapter()

	// Same example module, but point go test at a non-existent package.
	workDir := filepath.Join("..", "..", "examples", "basic")
	testTarget := filepath.Join(workDir, "does_not_exist", "missing_test.go")

	out, err := adapter.RunGoTest(context.Background(), workDir, testTarget, "")
	if err == nil {
		t.Fatalf("RunGoTest() expected error for missing test target, got nil (output=%s)", out)
	}

	if out == "" {
		t.Fatalf("RunGoTest() expected some diagnostic output for failure, got empty string")
	}
}

func TestLocalTestRunnerAdapter_RunGoTest_RunsWholePackage(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module calc\n\ngo 1.26\n")
	write("calc.go", "package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	write("other_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n")

	adapter := NewLocalTestRunnerAdapter()

	out, err := adapter.RunGoTest(context.Background(), root, filepath.Join(root, "other_test.go"), "")
	if err != nil {
		t.Fatalf("RunGoTest() error = %v, output = %s", err, out)
	}
}

func TestLocalTestRunnerAdapter_RunGoTest_Overlay(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	source := filepath.Join(root, "calc.go")
	original := "package calc\n\nfunc Add(a, b int) int { return a + b }\n"

	write(filepath.Join(root, "go.mod"), "module calc\n\ngo 1.26\n")
	write(source, original)
	write(filepath.Join(root, "calc_test.go"), "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n")

	mutantDir := t.TempDir()
	mutant := filepath.Join(mutantDir, "mutant.go")
	overlay := filepath.Join(mutantDir, "overlay.json")
	write(mutant, "package calc\n\nfunc Add(a, b int) int { return a - b }\n")
	write(overlay, `{"Replace":{"`+filepath.ToSlash(source)+`":"`+filepath.ToSlash(mutant)+`"}}`)

	adapter := NewLocalTestRunnerAdapter()

	out, err := adapter.RunGoTest(context.Background(), root, source, overlay)
	if err == nil {
		t.Fatalf("RunGoTest() with the mutant overlay passed, want the test to fail (output=%s)", out)
	}

	if !strings.Contains(out, "--- FAIL: TestAdd") {
		t.Fatalf("RunGoTest() output = %q, want TestAdd to fail", out)
	}

	content, readErr := os.ReadFile(source)
	if readErr != nil {
		t.Fatal(readErr)
	}

	if string(content) != original {
		t.Fatalf("source on disk changed to %q", content)
	}
}

// sleepingModule writes a module whose test never finishes in time.
func sleepingModule(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	files := map[string]string{
		"go.mod":    "module sleeping\n\ngo 1.21\n",
		"a_test.go": "package sleeping\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSleep(t *testing.T) { time.Sleep(20 * time.Second) }\n",
	}

	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}

	return dir
}

func TestLocalTestRunnerAdapter_RunGoTest_TimeoutLeavesNothingInTempDir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("GOTMPDIR", "")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_, err := NewLocalTestRunnerAdapter().RunGoTest(ctx, sleepingModule(t), "./...", "")
	require.Error(t, err)

	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestLocalTestRunnerAdapter_RunGoTest_TimeoutLeavesNothingInGOTMPDIR(t *testing.T) {
	tmp, goTmp := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("GOTMPDIR", goTmp)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_, err := NewLocalTestRunnerAdapter().RunGoTest(ctx, sleepingModule(t), "./...", "")
	require.Error(t, err)

	for _, dir := range []string{tmp, goTmp} {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Empty(t, entries, dir)
	}
}

func TestBuildTempDir_IsUnderGOTMPDIRWhenSet(t *testing.T) {
	goTmp := t.TempDir()
	t.Setenv("GOTMPDIR", goTmp)

	dir := buildTempDir()

	assert.Equal(t, goTmp, filepath.Dir(dir))
	assert.DirExists(t, dir)
}

func TestBuildTempDir_UnusableParentFallsBackToGoDefault(t *testing.T) {
	t.Setenv("GOTMPDIR", filepath.Join(t.TempDir(), "missing"))

	assert.Empty(t, buildTempDir())
}

func TestLocalTestRunnerAdapter_RunGoTest_PassLeavesNothingInGOTMPDIR(t *testing.T) {
	goTmp := t.TempDir()
	t.Setenv("GOTMPDIR", goTmp)

	out, err := NewLocalTestRunnerAdapter().RunGoTest(context.Background(), filepath.Join("..", "..", "examples", "basic"), "./...", "")
	require.NoError(t, err, out)

	entries, err := os.ReadDir(goTmp)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestPackageArg(t *testing.T) {
	sep := string(filepath.Separator)

	for name, tt := range map[string]struct{ workDir, testFile, want string }{
		"inside the work dir": {"/w", "/w/p/x_test.go", "." + sep + "p"},
		"the work dir":        {"/w", "/w/x_test.go", "." + sep + "."},
		"not relative to it":  {"w", "/abs/x_test.go", "/abs"},
	} {
		assert.Equal(t, tt.want, packageArg(tt.workDir, tt.testFile), name)
	}
}

func TestNewGoTestCommand(t *testing.T) {
	cmd := newGoTestCommand(context.Background(), "/w", "/w/p/x_test.go", "", nil)

	assert.Equal(t, "/w", cmd.Dir)
	assert.Equal(t, 5*time.Second, cmd.WaitDelay)
	assert.Equal(t, []string{"test", "-count=1", "-vet=off", "-v", "." + string(filepath.Separator) + "p"}, cmd.Args[1:])
}

func TestNewGoTestCommand_TestFlags(t *testing.T) {
	cmd := newGoTestCommand(context.Background(), "/w", "/w/p/x_test.go", "o.json", []string{"-short", "-tags=integration"})

	assert.Equal(t, []string{"test", "-count=1", "-vet=off", "-v", "-overlay", "o.json", "-short", "-tags=integration", "." + string(filepath.Separator) + "p"}, cmd.Args[1:],
		"after gooze's own flags, before the package")
}

func TestLocalTestRunnerAdapter_RunGoTest_UsesTheTestFlags(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte(`package p

import "testing"

func TestLong(t *testing.T) {
	if !testing.Short() {
		t.Fatal("runs only with -short")
	}
}
`), 0o600))

	runner := NewLocalTestRunnerAdapter()

	_, err := runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "p_test.go"), "")
	require.Error(t, err, "without -short")

	runner.SetTestFlags([]string{"-short"})

	out, err := runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "p_test.go"), "")
	require.NoError(t, err, out)
}

func memoryHungryModule(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/hungry\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hungry_test.go"), []byte(`package hungry

import (
	"testing"
	"time"
)

func TestHungry(t *testing.T) {
	var held [][]byte

	for range 6 {
		buf := make([]byte, 128<<20)
		for i := range buf {
			buf[i] = 1
		}

		held = append(held, buf)

		time.Sleep(50 * time.Millisecond)
	}

	t.Log("held", len(held))
}
`), 0o600))

	return dir
}

func TestLocalTestRunnerAdapter_RunGoTest_MemoryLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory limit is enforced on linux only")
	}

	dir := memoryHungryModule(t)
	runner := NewLocalTestRunnerAdapter()
	runner.SetMemoryLimit(384 << 20)

	out, err := runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "hungry_test.go"), "")

	require.ErrorIs(t, err, domain.ErrMemoryLimit, out)
	require.EqualError(t, err, "go test held more than 384 MiB: memory limit exceeded")
	require.Contains(t, out, "=== RUN   TestHungry", "the build stayed under the limit")
	require.NotContains(t, out, "--- PASS", "the test was killed before it finished")
}

func TestLocalTestRunnerAdapter_RunGoTest_UnderMemoryLimit(t *testing.T) {
	dir := memoryHungryModule(t)
	runner := NewLocalTestRunnerAdapter()

	out, err := runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "hungry_test.go"), "")
	require.NoError(t, err, "no limit: %s", out)

	runner.SetMemoryLimit(8 << 30)

	out, err = runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "hungry_test.go"), "")
	require.NoError(t, err, "under the limit: %s", out)
	require.Contains(t, out, "--- PASS")
}

func TestLocalTestRunnerAdapter_RunGoTest_KeepsTheStartAndTheEndOfLongOutput(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/loud\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "loud_test.go"), []byte(`package loud

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestLoud(t *testing.T) {
	line := strings.Repeat("x", 1023)
	for range 8 << 10 {
		fmt.Println(line)
		fmt.Fprintln(os.Stderr, line)
	}
}
`), 0o600))

	out, err := NewLocalTestRunnerAdapter().RunGoTest(context.Background(), dir, filepath.Join(dir, "loud_test.go"), "")
	require.NoError(t, err)

	require.Less(t, len(out), 2*outputKeep+1024)
	require.GreaterOrEqual(t, len(out), 2*outputKeep)
	require.True(t, strings.HasPrefix(out, "=== RUN   TestLoud\n"), out[:64])
	require.Contains(t, out, "bytes of output ...\n")
	require.Contains(t, out, "--- PASS: TestLoud")
	require.Contains(t, out, "\nok  \texample.com/loud")
}

func TestLocalTestRunnerAdapter_RunGoTest_KilledTestLeavesNoTempFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("TMPDIR names the temp directory on unix only")
	}

	sysTmp := t.TempDir()
	t.Setenv("TMPDIR", sysTmp)
	t.Setenv("GOTMPDIR", sysTmp)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/leaky\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "leaky_test.go"), []byte(`package leaky

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLeaky(t *testing.T) {
	kept := filepath.Join(t.TempDir(), "kept")
	if err := os.WriteFile(kept, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := os.CreateTemp("", "leak-*")
	if err != nil {
		t.Fatal(err)
	}

	fmt.Println("wrote", kept, file.Name())

	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}
`), 0o600))

	out, err := NewLocalTestRunnerAdapter().RunGoTest(context.Background(), dir, filepath.Join(dir, "leaky_test.go"), "")
	require.Error(t, err, out)
	require.Contains(t, out, " "+filepath.Join(sysTmp, "gz"), "the test's temp file is in the directory gooze gave it")

	left, err := os.ReadDir(sysTmp)
	require.NoError(t, err)
	require.Empty(t, left, "nothing stays behind")
}

func TestTestTempDir(t *testing.T) {
	sysTmp := t.TempDir()
	t.Setenv("TMPDIR", sysTmp)

	dir := testTempDir()
	require.DirExists(t, dir)
	assert.Equal(t, sysTmp, filepath.Dir(dir))
	assert.LessOrEqual(t, len(filepath.Base(dir)), 12, "short: paths of unix sockets under it have little room")

	t.Setenv("TMPDIR", filepath.Join(sysTmp, "missing"))
	assert.Empty(t, testTempDir())
}

func diskHungryModule(t *testing.T, tempDir string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/writer\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "writer_test.go"), []byte(`package writer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriter(t *testing.T) {
	file, err := os.Create(filepath.Join(`+tempDir+`, "big"))
	if err != nil {
		t.Fatal(err)
	}

	defer file.Close()

	chunk := make([]byte, 16<<20)

	for range 8 {
		if _, err := file.Write(chunk); err != nil {
			t.Fatal(err)
		}

		time.Sleep(50 * time.Millisecond)
	}
}
`), 0o600))

	return dir
}

func TestLocalTestRunnerAdapter_RunGoTest_DiskLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("TMPDIR names the temp directory on unix only")
	}

	for name, tempDir := range map[string]string{"the temp directory": "os.TempDir()", "the test's own": "t.TempDir()"} {
		t.Run(name, func(t *testing.T) {
			dir := diskHungryModule(t, tempDir)
			runner := NewLocalTestRunnerAdapter()

			out, err := runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "writer_test.go"), "")
			require.NoError(t, err, "no limit: %s", out)

			runner.SetDiskLimit(1 << 30)

			out, err = runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "writer_test.go"), "")
			require.NoError(t, err, "under the limit: %s", out)

			runner.SetDiskLimit(64 << 20)

			out, err = runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "writer_test.go"), "")
			require.ErrorIs(t, err, domain.ErrDiskLimit, out)
			require.EqualError(t, err, "go test wrote more than 64 MiB: disk limit exceeded")
			require.Contains(t, out, "=== RUN   TestWriter")
			require.NotContains(t, out, "--- PASS")
		})
	}
}

func TestLocalTestRunnerAdapter_RunGoTest_MemoryLimitComesFirst(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory limit is enforced on linux only")
	}

	dir := memoryHungryModule(t)
	runner := NewLocalTestRunnerAdapter()
	runner.SetMemoryLimit(384 << 20)
	runner.SetDiskLimit(1 << 30)

	_, err := runner.RunGoTest(context.Background(), dir, filepath.Join(dir, "hungry_test.go"), "")
	require.ErrorIs(t, err, domain.ErrMemoryLimit)
	require.NotErrorIs(t, err, domain.ErrDiskLimit)
}

func TestLocalTestRunnerAdapter_RunGoTest_LeavesNoProcessBehind(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("orphans are reaped on linux only")
	}

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	survivedFile := filepath.Join(dir, "survived")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/spawner\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "spawner_test.go"), []byte(`package spawner

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
)

func TestSpawner(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 3; touch "+`+strconv.Quote(strconv.Quote(survivedFile))+`)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(`+strconv.Quote(pidFile)+`, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
}
`), 0o600))

	out, err := NewLocalTestRunnerAdapter().RunGoTest(context.Background(), dir, filepath.Join(dir, "spawner_test.go"), "")
	require.NoError(t, err, out)

	pid, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join("/proc", string(pid), "stat"), "the process the test left is neither running nor a zombie")
	require.NoFileExists(t, survivedFile, "it was killed, not waited for")
}

func TestLocalTestRunnerAdapter_SkipFlags(t *testing.T) {
	a := NewLocalTestRunnerAdapter()
	a.SkipTests("./p", []string{"TestA", "TestB.x"})

	assert.Equal(t, []string{"-short", "-skip", `^(TestA|TestB\.x)$`}, a.skipFlags("/w", "/w/p/p_test.go", []string{"-short"}))
	assert.Equal(t, []string{"-short"}, a.skipFlags("/w", "/w/q/q_test.go", []string{"-short"}), "another package")
	assert.Equal(t, []string{"-short", "-run=X", "-skip", `TestSlow|^(TestA|TestB\.x)$`}, a.skipFlags("/w", "/w/p/p_test.go", []string{"-short", "-skip=TestSlow", "-run=X"}), "the project's -skip still holds")
	assert.Equal(t, []string{"-skip", `TestA/sub|^(TestA|TestB\.x)$`}, a.skipFlags("/w", "/w/p/p_test.go", []string{"-skip=TestA/sub"}), "its subtest skips too")

	a.SkipTests(".", []string{"TestRoot"})
	assert.Equal(t, []string{"-skip", `^(TestRoot)$`}, a.skipFlags("/w", "/w/p_test.go", nil), "the module's root package")
}

func TestParseCoverProfile(t *testing.T) {
	profile := "mode: set\n" +
		"example.com/p/a.go:3.20,5.2 1 1\n" +
		"example.com/p/a.go:7.10,7.30 1 0\n" +
		"example.com/p/sub/b.go:2.1,3.2 1 1\n" +
		"example.com/p/a.go:3.20,5.2 1 1 extra\n" +
		"example.com/p/a.go 1 1\n" +
		"example.com/p/a.go:3.20,5.2 1\n" +
		"example.com/p/a.go:3.20 1 1\n" +
		"example.com/p/a.go:x.20,5.2 1 1\n" +
		"example.com/p/a.go:3.x,5.2 1 1\n" +
		"example.com/p/a.go:3.20,y.2 1 1\n" +
		"example.com/p/a.go:3.20,5.y 1 1\n"

	assert.Equal(t, map[string][]domain.CoverBlock{
		"a.go": {{StartLine: 3, StartCol: 20, EndLine: 5, EndCol: 2, Run: true}, {StartLine: 7, StartCol: 10, EndLine: 7, EndCol: 30}},
		"b.go": {{StartLine: 2, StartCol: 1, EndLine: 3, EndCol: 2, Run: true}},
	}, parseCoverProfile(profile))
}

func TestAddProfile(t *testing.T) {
	coverage := domain.NewTestCoverage()
	addProfile(coverage, "TestA", "mode: set\nexample.com/p/a.go:3.20,5.2 1 1\nexample.com/p/a.go:7.1,8.2 1 0\n")

	tests, measured := coverage.At("a.go", 4, 5)
	assert.Equal(t, []string{"TestA"}, tests)
	assert.True(t, measured)

	tests, measured = coverage.At("a.go", 7, 3)
	assert.Empty(t, tests, "a block the test didn't run")
	assert.True(t, measured)
}

func TestParseTestList(t *testing.T) {
	out := "TestA\nTestB\nExampleC\nBenchmarkD\nFuzzE\nTestÜber\nok  \texample.com/p\t0.002s\n"

	assert.Equal(t, []string{"TestA", "TestB", "ExampleC", "FuzzE", "TestÜber"}, parseTestList(out))
}

func TestLocalTestRunnerAdapter_TestCoverage(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\nfunc Sub(a, b int) int {\n\treturn a - b\n}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal()\n\t}\n}\n\nfunc TestSub(t *testing.T) {\n\tif Sub(3, 2) != 1 {\n\t\tt.Fatal()\n\t}\n}\n"), 0o600))

	coverage, err := NewLocalTestRunnerAdapter().TestCoverage(context.Background(), dir, filepath.Join(dir, "p_test.go"), true)
	require.NoError(t, err)

	tests, measured := coverage.At("p.go", 4, 11)
	assert.Equal(t, []string{"TestAdd"}, tests)
	assert.True(t, measured)

	tests, _ = coverage.At("p.go", 8, 11)
	assert.Equal(t, []string{"TestSub"}, tests)

	_, measured = coverage.At("p.go", 1, 1)
	assert.False(t, measured, "the package clause")
}

func TestLocalTestRunnerAdapter_TestCoverageOfATestThatFailsAlone(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n\nvar m map[string]int\n\nfunc Init() { m = map[string]int{} }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { Init() }\n\nfunc TestB(t *testing.T) { m[\"a\"] = 1 }\n"), 0o600))

	_, err := NewLocalTestRunnerAdapter().TestCoverage(context.Background(), dir, filepath.Join(dir, "p_test.go"), true)
	require.ErrorContains(t, err, "TestB alone")
}

func TestLocalTestRunnerAdapter_SelectedAndMappedRunsSkipFlakyTests(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n\nfunc One() int {\n\treturn 1\n}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {\n\tif One() != 1 {\n\t\tt.Fatal()\n\t}\n}\n\nfunc TestFlaky(t *testing.T) { t.Fatal(\"flaky\") }\n"), 0o600))

	a := NewLocalTestRunnerAdapter()
	a.SkipTests(".", []string{"TestFlaky"})

	coverage, err := a.TestCoverage(context.Background(), dir, filepath.Join(dir, "p_test.go"), true)
	require.NoError(t, err, "TestFlaky is left out of the map")

	tests, _ := coverage.At("p.go", 4, 2)
	assert.Equal(t, []string{"TestOne"}, tests)

	out, err := a.RunSelectedTests(context.Background(), dir, filepath.Join(dir, "p_test.go"), "", []string{"TestOne", "TestFlaky"})
	require.NoError(t, err, out)
}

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
