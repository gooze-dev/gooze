package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

// CompileTestBinary writes files and the schemata env helper into a temporary
// overlay and builds pkgDir's test binary once using `go test -c`. On success
// the caller owns removing filepath.Dir(binPath).
func (a *LocalTestRunnerAdapter) CompileTestBinary(ctx context.Context, workDir, pkgDir, pkgName string, files map[string][]byte) (string, string, error) {
	tmpDir, err := os.MkdirTemp("", "gooze-schemata-*")
	if err != nil {
		return "", "", err
	}

	overlayPath, err := writeSchemataOverlay(tmpDir, pkgDir, pkgName, files)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", err
	}

	binPath := filepath.Join(tmpDir, schemataBinaryName(runtime.GOOS))
	args := append(
		append([]string{"test", "-c", "-vet=off", "-o", binPath, "-overlay", overlayPath}, a.flags...),
		packageArg(workDir, filepath.Join(pkgDir, "_.go")),
	)

	output, compileErr := a.runGoCmd(newCommand(ctx, workDir, "go", args...))
	_, statErr := os.Stat(binPath)

	if err := errors.Join(compileErr, statErr); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", output, err
	}

	return binPath, output, nil
}

func writeSchemataOverlay(tmpDir, pkgDir, pkgName string, files map[string][]byte) (string, error) {
	replace := make(map[string]string, len(files)+1)

	for origPath, code := range files {
		dst := filepath.Join(tmpDir, filepath.Base(origPath))
		if err := os.WriteFile(dst, code, 0o600); err != nil {
			return "", err
		}

		replace[origPath] = dst
	}

	// Leading underscores are ignored by the go build tool, so use a plain name.
	const helperFile = "gooze_schemata_active.go"

	helperPath := filepath.Join(tmpDir, helperFile)
	helperSrc := fmt.Appendf(nil, "package %s\n\nimport __gooze_os \"os\"\n\nvar %s = __gooze_os.Getenv(%q)\n", pkgName, domain.SchemataIdent, domain.SchemataEnvVar)
	replace[filepath.Join(pkgDir, helperFile)] = helperPath

	overlayBytes, _ := json.Marshal(struct{ Replace map[string]string }{Replace: replace})
	overlayPath := filepath.Join(tmpDir, "overlay.json")

	if err := errors.Join(os.WriteFile(helperPath, helperSrc, 0o600), os.WriteFile(overlayPath, overlayBytes, 0o600)); err != nil {
		return "", err
	}

	return overlayPath, nil
}

func schemataBinaryName(goos string) string {
	if goos == "windows" {
		return "pkg.test.exe"
	}

	return "pkg.test"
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
