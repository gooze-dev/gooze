package adapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"gooze.dev/pkg/gooze/internal/domain"
)

// LocalTestRunnerAdapter provides a concrete implementation using os/exec.
type LocalTestRunnerAdapter struct {
	env         []string
	flags       []string
	memoryLimit int64
	diskLimit   int64

	mu sync.Mutex
	// skips holds the tests to skip, by package as packageArg names it.
	skips map[string][]string
}

// NewLocalTestRunnerAdapter constructs a LocalTestRunnerAdapter.
func NewLocalTestRunnerAdapter() *LocalTestRunnerAdapter {
	return &LocalTestRunnerAdapter{}
}

// SetBuildEnv adds env to the environment of the go commands it runs.
func (a *LocalTestRunnerAdapter) SetBuildEnv(env []string) {
	a.env = env
}

// SetTestFlags adds flags to the go test commands it runs.
func (a *LocalTestRunnerAdapter) SetTestFlags(flags []string) {
	a.flags = flags
}

// SetMemoryLimit sets the memory, in bytes, one go test may hold. 0 sets no
// limit of its own, but a go test still stops at half of the machine's
// memory: only a runaway mutant gets there, and it would starve the host.
func (a *LocalTestRunnerAdapter) SetMemoryLimit(limit int64) {
	// Equivalent: run.mutation_memory is never negative.
	if limit == 0 { //gooze:ignore comparison
		limit = totalMemory() / 2
	}

	a.memoryLimit = limit
}

// SetDiskLimit sets the bytes one go test may write to its temp directories; 0 is no limit.
func (a *LocalTestRunnerAdapter) SetDiskLimit(limit int64) {
	a.diskLimit = limit
}

// RunGoTest runs 'go test -vet=off' for the package that contains testFile,
// with -overlay when overlay is set.
func (a *LocalTestRunnerAdapter) RunGoTest(ctx context.Context, workDir, testFile, overlay string) (string, error) {
	return a.runGoTest(ctx, workDir, testFile, overlay, a.skipFlags(workDir, testFile, a.flags))
}

// SkipTests leaves tests out of the runs of the package pkg (./dir, or . for
// the working directory).
func (a *LocalTestRunnerAdapter) SkipTests(pkg string, tests []string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.skips == nil {
		a.skips = map[string][]string{}
	}

	a.skips[filepath.Clean(pkg)] = tests
}

// skipFlags returns flags with a -skip of the tests to skip in the package of
// testFile, combined with the last -skip of flags.
func (a *LocalTestRunnerAdapter) skipFlags(workDir, testFile string, flags []string) []string {
	return a.mergeSkipFlags(workDir, testFile, "-skip", flags)
}

func (a *LocalTestRunnerAdapter) mergeSkipFlags(workDir, testFile, flagName string, flags []string) []string {
	a.mu.Lock()
	tests := a.skips[filepath.Clean(packageArg(workDir, testFile))]
	a.mu.Unlock()

	if len(tests) == 0 {
		return flags
	}

	pattern := exactMatchPattern(tests)
	prefix := flagName + "="

	// The project's flags give values after =, so its -skip is -skip=value.
	var kept []string

	for _, flag := range flags {
		// Unwrapped: go test splits a -skip on / and | outside parentheses,
		// so the project's subtest skips keep working.
		if value, ok := strings.CutPrefix(flag, prefix); ok {
			pattern = value + "|" + pattern
			continue
		}

		kept = append(kept, flag)
	}

	return append(kept, flagName, pattern)
}

func exactMatchPattern(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = regexp.QuoteMeta(name)
	}

	return "^(" + strings.Join(quoted, "|") + ")$"
}

// runGoTest runs go test with flags after gooze's own, under the adapter's
// limits and environment.
func (a *LocalTestRunnerAdapter) runGoTest(ctx context.Context, workDir, testFile, overlay string, flags []string) (string, error) {
	return a.runGoCmd(newGoTestCommand(ctx, workDir, testFile, overlay, flags))
}

func (a *LocalTestRunnerAdapter) runGoCmd(cmd *exec.Cmd) (string, error) {
	// A killed go test can't remove its work directory, so it goes in one
	// removed here, timed out or not. Removing "" does nothing.
	buildTmp := buildTempDir()
	defer os.RemoveAll(buildTmp) //nolint:errcheck // best effort cleanup.

	testTmp := testTempDir()
	defer os.RemoveAll(testTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(append(os.Environ(), "GOTMPDIR="+buildTmp, "TMPDIR="+testTmp), a.env...)

	return a.runCommand(cmd, []string{buildTmp, testTmp})
}

// compileTestBinary compiles the test binary for testFile's package into dir
// using `go test -c` with extraFlags and the adapter's configured flags.
func (a *LocalTestRunnerAdapter) compileTestBinary(ctx context.Context, workDir, testFile, dir string, extraFlags ...string) (string, string, error) {
	binPath := filepath.Join(dir, schemataBinaryName(runtime.GOOS))
	args := append(append([]string{"test", "-c", "-vet=off", "-o", binPath}, extraFlags...), a.flags...)
	args = append(args, packageArg(workDir, testFile))

	output, compileErr := a.runGoCmd(newCommand(ctx, workDir, "go", args...))
	_, statErr := os.Stat(binPath)

	if err := errors.Join(compileErr, statErr); err != nil {
		return "", output, err
	}

	return binPath, output, nil
}

// runTestBinary executes a precompiled test binary in pkgDir with an isolated
// TMPDIR and optional extra environment variables.
func (a *LocalTestRunnerAdapter) runTestBinary(ctx context.Context, pkgDir, binPath string, args, extraEnv []string) (string, error) {
	cmd := newCommand(ctx, pkgDir, binPath, args...)

	testTmp := testTempDir()
	defer os.RemoveAll(testTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(append(os.Environ(), "TMPDIR="+testTmp), extraEnv...)

	return a.runCommand(cmd, []string{testTmp})
}

// runCommand starts cmd, watches memory and disk limits, reaps orphans and
// returns combined output and any limit or exit error.
func (a *LocalTestRunnerAdapter) runCommand(cmd *exec.Cmd, diskDirs []string) (string, error) {
	var stdout, stderr outputBuffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	adoptOrphans()

	if err := cmd.Start(); err != nil {
		return "", err
	}

	overMemory := watchMemory(cmd, a.memoryLimit)
	overDisk := watchDisk(func() { _ = killGroup(cmd) }, diskDirs, a.diskLimit)
	err := cmd.Wait()

	reapOrphans(cmd)

	output := stdout.String() + stderr.String()
	memory, disk := overMemory(), overDisk()

	switch {
	case memory:
		return output, fmt.Errorf("go test held more than %d MiB: %w", a.memoryLimit>>20, domain.ErrMemoryLimit)
	case disk:
		return output, fmt.Errorf("go test wrote more than %d MiB: %w", a.diskLimit>>20, domain.ErrDiskLimit)
	}

	return output, err
}

// newGoTestCommand returns the go test command for the package of testFile,
// with the user's flags after gooze's, which a canceled ctx kills along with
// its children.
func newGoTestCommand(ctx context.Context, workDir, testFile, overlay string, flags []string) *exec.Cmd {
	// Vet would reject common mutants (x == a && x == b) before the tests run.
	args := []string{"test", "-count=1", "-vet=off", "-v"}
	// Equivalent: go test treats -overlay "" as no overlay.
	if overlay != "" { //gooze:ignore comparison
		args = append(args, "-overlay", overlay)
	}

	args = append(append(args, flags...), packageArg(workDir, testFile))

	return newCommand(ctx, workDir, "go", args...)
}

func newCommand(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // callers pass "go" or a compiled test binary in gooze's temp dir.
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)

	return cmd
}

// packageArg returns go test's argument for the package of testFile: relative
// to workDir, when it can be.
func packageArg(workDir, testFile string) string {
	pkgDir := filepath.Dir(testFile)
	if rel, err := filepath.Rel(workDir, pkgDir); err == nil && !filepath.IsAbs(rel) {
		return "." + string(filepath.Separator) + rel
	}

	return pkgDir
}

// buildTempDir creates the directory for one go test's work directory, where
// go itself would put it. When it can't be created it returns "", which leaves
// the choice to go.
func buildTempDir() string {
	dir, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "gooze-gotest-")
	if err != nil {
		return ""
	}

	return dir
}

func testTempDir() string {
	dir, err := os.MkdirTemp("", "gz")
	if err != nil {
		return ""
	}

	return dir
}
