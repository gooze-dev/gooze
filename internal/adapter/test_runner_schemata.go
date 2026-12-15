package adapter

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gooze.dev/pkg/gooze/internal/domain"
)

var _ domain.SchemataTestRunner = (*LocalTestRunnerAdapter)(nil)

// schemataBuildFlags are standard go build flags accepted by `go test -c`.
var schemataBuildFlags = map[string]bool{
	"a": true, "asan": true, "asmflags": true, "buildvcs": true,
	"compiler": true, "gccgoflags": true, "gcflags": true, "ldflags": true,
	"mod": true, "modfile": true, "modreadonly": true, "msan": true,
	"p": true, "pkgdir": true, "race": true, "tags": true,
	"trimpath": true, "work": true, "x": true,
}

// schemataTestFlags are standard go test binary flags translated to -test.<name>.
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
	buildFlags, _, ok := splitSchemataFlags(a.flags)
	if !ok {
		return "", fmt.Errorf("unsupported test flags for schemata")
	}

	args := []string{"test", "-c", "-vet=off", "-o", outPath}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}

	args = append(append(args, buildFlags...), packageArg(workDir, testFile))

	cmd := exec.CommandContext(ctx, "go", args...) //nolint:gosec // args are constructed from validated flags and package paths.
	cmd.Dir = workDir
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)

	buildTmp := buildTempDir()
	defer os.RemoveAll(buildTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(append(os.Environ(), "GOTMPDIR="+buildTmp), a.env...)

	var stdout, stderr outputBuffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return "", err
	}

	err := cmd.Wait()

	return stdout.String() + stderr.String(), err
}

// RunTestBinary executes a precompiled test binary in pkgDir with
// SchemataEnvVar set to mutantID, applying failfast, selected tests, skips and
// memory/disk/timeout limits.
func (a *LocalTestRunnerAdapter) RunTestBinary(ctx context.Context, workDir, pkgDir, binaryPath, mutantID string, selectedTests []string) (string, error) {
	_, testFlags, _ := splitSchemataFlags(a.flags)

	args := []string{"-test.v", "-test.failfast"}

	if len(selectedTests) > 0 {
		quoted := make([]string, len(selectedTests))
		for i, test := range selectedTests {
			quoted[i] = regexp.QuoteMeta(test)
		}

		args = append(args, "-test.run=^("+strings.Join(quoted, "|")+")$")
	}

	args = append(args, a.binarySkipFlags(workDir, pkgDir, testFlags)...)

	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Dir = pkgDir
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)

	testTmp := testTempDir()
	defer os.RemoveAll(testTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(os.Environ(), "TMPDIR="+testTmp, domain.SchemataEnvVar+"="+mutantID)

	return a.runCommand(cmd, []string{testTmp})
}

// binarySkipFlags merges flaky skips for pkgDir with any -test.skip= in flags.
func (a *LocalTestRunnerAdapter) binarySkipFlags(workDir, pkgDir string, flags []string) []string {
	a.mu.Lock()
	tests := a.skips[filepath.Clean(packageArg(workDir, filepath.Join(pkgDir, "_.go")))]
	a.mu.Unlock()

	if len(tests) == 0 {
		return flags
	}

	quoted := make([]string, len(tests))
	for i, test := range tests {
		quoted[i] = regexp.QuoteMeta(test)
	}

	pattern := "^(" + strings.Join(quoted, "|") + ")$"

	var kept []string

	for _, flag := range flags {
		if value, ok := strings.CutPrefix(flag, "-test.skip="); ok {
			pattern = value + "|" + pattern
			continue
		}

		kept = append(kept, flag)
	}

	return append(kept, "-test.skip="+pattern)
}

// splitSchemataFlags partitions go test flags into build flags (for go test -c)
// and test binary flags (normalized to -test.<name>). Unknown flags return
// ok=false so the package falls back to per-mutant go test.
func splitSchemataFlags(flags []string) (buildFlags, testFlags []string, ok bool) {
	for _, flag := range flags {
		trimmed := strings.TrimLeft(flag, "-")
		name, value, hasVal := strings.Cut(trimmed, "=")

		if strings.HasPrefix(name, "test.") {
			testFlags = append(testFlags, "-"+trimmed)
			continue
		}

		if schemataBuildFlags[name] {
			buildFlags = append(buildFlags, flag)
			continue
		}

		if schemataTestFlags[name] {
			normalized := "-test." + name
			if hasVal {
				normalized += "=" + value
			}

			testFlags = append(testFlags, normalized)

			continue
		}

		return nil, nil, false
	}

	return buildFlags, testFlags, true
}
