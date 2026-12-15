package adapter

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gooze.dev/pkg/gooze/internal/domain"
)

var _ domain.SchemataTestRunner = (*LocalTestRunnerAdapter)(nil)

// schemataTestFlags are standard go test binary flags forwarded as -test.<name>.
var schemataTestFlags = []string{
	"bench", "benchmem", "benchtime", "cpu", "failfast", "fullpath",
	"fuzz", "fuzzminimizetime", "fuzztime", "list", "paniconexit0", "parallel",
	"run", "short", "shuffle", "skip", "timeout", "v",
}

// CompileTestBinary builds a package's test binary once using `go test -c` and
// the given overlay, writing the executable to outPath.
func (a *LocalTestRunnerAdapter) CompileTestBinary(ctx context.Context, workDir, testFile, overlay, outPath string) (string, error) {
	args := []string{"test", "-c", "-vet=off", "-o", outPath}
	if overlay != "" { //gooze:ignore comparison
		args = append(args, "-overlay", overlay)
	}

	args = append(append(args, a.flags...), packageArg(workDir, testFile))
	cmd := newCommand(ctx, workDir, "go", args...)

	buildTmp := buildTempDir()
	defer os.RemoveAll(buildTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(append(os.Environ(), "GOTMPDIR="+buildTmp), a.env...)

	return a.runCommand(cmd, []string{buildTmp})
}

// RunTestBinary executes a precompiled test binary in pkgDir with
// SchemataEnvVar set to mutantID.
func (a *LocalTestRunnerAdapter) RunTestBinary(ctx context.Context, workDir, pkgDir, binaryPath, mutantID string, selectedTests []string) (string, error) {
	args := []string{"-test.v", "-test.failfast"}
	if len(selectedTests) > 0 { //gooze:ignore comparison
		args = append(args, "-test.run="+exactMatchPattern(selectedTests))
	}

	args = append(args, a.mergeSkipFlags(workDir, filepath.Join(pkgDir, "_.go"), "-test.skip", binaryTestFlags(a.flags))...)
	cmd := newCommand(ctx, pkgDir, binaryPath, args...)

	testTmp := testTempDir()
	defer os.RemoveAll(testTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(os.Environ(), "TMPDIR="+testTmp, domain.SchemataEnvVar+"="+mutantID)

	return a.runCommand(cmd, []string{testTmp})
}

// binaryTestFlags keeps standard go test flags normalized to -test.<name>,
// dropping build-only flags such as -tags or -race.
func binaryTestFlags(flags []string) []string {
	var kept []string

	for _, flag := range flags {
		trimmed := strings.TrimLeft(flag, "-")
		name, _, _ := strings.Cut(trimmed, "=")

		switch {
		case strings.HasPrefix(name, "test."):
			kept = append(kept, "-"+trimmed)
		case slices.Contains(schemataTestFlags, name):
			kept = append(kept, "-test."+trimmed)
		}
	}

	return kept
}
