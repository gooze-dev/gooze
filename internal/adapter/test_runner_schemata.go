package adapter

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gooze.dev/pkg/gooze/internal/domain"
)

var _ domain.SchemataTestRunner = (*LocalTestRunnerAdapter)(nil)

// schemataTestFlags are standard go test binary flags forwarded as -test.<name>.
var schemataTestFlags = map[string]bool{
	"bench": true, "benchmem": true, "benchtime": true, "cpu": true,
	"failfast": true, "fullpath": true, "fuzz": true, "fuzzminimizetime": true,
	"fuzztime": true, "list": true, "paniconexit0": true, "parallel": true,
	"run": true, "short": true, "shuffle": true, "skip": true,
	"timeout": true, "v": true,
}

// CompileTestBinary builds a package's test binary once using `go test -c` and
// the given overlay, writing the executable to outPath.
func (a *LocalTestRunnerAdapter) CompileTestBinary(ctx context.Context, workDir, testFile, overlay, outPath string) (string, error) {
	args := []string{"test", "-c", "-vet=off", "-o", outPath}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}

	args = append(append(args, a.flags...), packageArg(workDir, testFile))

	cmd := exec.CommandContext(ctx, "go", args...) //nolint:gosec // args are constructed from validated flags and package paths.
	cmd.Dir = workDir
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)

	buildTmp := buildTempDir()
	defer os.RemoveAll(buildTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(append(os.Environ(), "GOTMPDIR="+buildTmp), a.env...)

	return a.runCommand(cmd, []string{buildTmp})
}

// RunTestBinary executes a precompiled test binary in pkgDir with
// SchemataEnvVar set to mutantID, applying failfast, selected tests, skips and
// memory/disk/timeout limits.
func (a *LocalTestRunnerAdapter) RunTestBinary(ctx context.Context, workDir, pkgDir, binaryPath, mutantID string, selectedTests []string) (string, error) {
	args := []string{"-test.v", "-test.failfast"}
	if len(selectedTests) > 0 {
		args = append(args, "-test.run="+exactMatchPattern(selectedTests))
	}

	args = append(args, a.mergeSkipFlags(workDir, filepath.Join(pkgDir, "_.go"), "-test.skip", binaryTestFlags(a.flags))...)

	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Dir = pkgDir
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)

	testTmp := testTempDir()
	defer os.RemoveAll(testTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(os.Environ(), "TMPDIR="+testTmp, domain.SchemataEnvVar+"="+mutantID)

	return a.runCommand(cmd, []string{testTmp})
}

// binaryTestFlags keeps standard go test flags normalized to -test.<name> for
// direct test binary execution, dropping build-only flags such as -tags or -race.
func binaryTestFlags(flags []string) []string {
	var kept []string

	for _, flag := range flags {
		trimmed := strings.TrimLeft(flag, "-")
		name, value, hasVal := strings.Cut(trimmed, "=")

		switch {
		case strings.HasPrefix(name, "test."):
			kept = append(kept, "-"+trimmed)
		case schemataTestFlags[name] && hasVal:
			kept = append(kept, "-test."+name+"="+value)
		case schemataTestFlags[name]:
			kept = append(kept, "-test."+name)
		}
	}

	return kept
}
