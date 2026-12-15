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
	"artifacts", "bench", "benchmem", "benchtime", "blockprofile", "blockprofilerate",
	"cpu", "cpuprofile", "failfast", "fullpath", "fuzz", "fuzzminimizetime", "fuzztime",
	"list", "memprofile", "memprofilerate", "mutexprofile", "mutexprofilefraction",
	"outputdir", "paniconexit0", "parallel", "run", "short", "shuffle", "skip",
	"timeout", "trace", "v",
}

const schemataFilePerm = 0o600

// compiledPackage owns a compiled schemata test binary and its temporary dir.
type compiledPackage struct {
	adapter *LocalTestRunnerAdapter
	workDir string
	pkgDir  string
	tmpDir  string
	binPath string
}

// CompilePackage writes files and the schemata env helper into a temporary
// overlay and compiles pkgDir's test binary once using `go test -c`.
func (a *LocalTestRunnerAdapter) CompilePackage(ctx context.Context, workDir, pkgDir, pkgName string, files map[string][]byte) (domain.CompiledPackage, string, error) {
	tmpDir, err := os.MkdirTemp("", "gooze-schemata-*")
	if err != nil {
		return nil, "", err
	}

	overlayPath, err := writeSchemataOverlay(tmpDir, pkgDir, pkgName, files)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, "", err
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
		return nil, output, err
	}

	return &compiledPackage{
		adapter: a,
		workDir: workDir,
		pkgDir:  pkgDir,
		tmpDir:  tmpDir,
		binPath: binPath,
	}, output, nil
}

// Run executes the precompiled test binary in pkgDir with SchemataEnvVar set
// to mutantID. An empty mutantID runs the unmutated baseline without -failfast.
func (p *compiledPackage) Run(ctx context.Context, mutantID string, selectedTests []string) (string, error) {
	args := []string{"-test.v"}
	if mutantID != "" {
		args = append(args, "-test.failfast")
	}

	if len(selectedTests) > 0 {
		args = append(args, "-test.run="+exactMatchPattern(selectedTests))
	}

	args = append(args, p.adapter.mergeSkipFlags(p.workDir, filepath.Join(p.pkgDir, "_.go"), "-test.skip", binaryTestFlags(p.adapter.flags))...)
	cmd := newCommand(ctx, p.pkgDir, p.binPath, args...)

	testTmp := testTempDir()
	defer os.RemoveAll(testTmp) //nolint:errcheck // best effort cleanup.

	cmd.Env = append(append(os.Environ(), p.adapter.env...), "TMPDIR="+testTmp, domain.SchemataEnvVar+"="+mutantID)

	return p.adapter.runCommand(cmd, []string{testTmp})
}

// Close removes the temporary directory holding the compiled binary and overlay.
func (p *compiledPackage) Close() error {
	return os.RemoveAll(p.tmpDir)
}

func writeSchemataOverlay(tmpDir, pkgDir, pkgName string, files map[string][]byte) (string, error) {
	replace := make(map[string]string, len(files)+1)

	for origPath, code := range files {
		dst := filepath.Join(tmpDir, domain.SchemataFilePrefix+filepath.Base(origPath))
		if err := os.WriteFile(dst, code, schemataFilePerm); err != nil {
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

	if err := errors.Join(os.WriteFile(helperPath, helperSrc, schemataFilePerm), os.WriteFile(overlayPath, overlayBytes, schemataFilePerm)); err != nil {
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
