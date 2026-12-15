package adapter

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gooze.dev/pkg/gooze/internal/domain"
)

var _ domain.TestCoverageMapper = (*LocalTestRunnerAdapter)(nil)

var _ domain.TestSelectingRunner = (*LocalTestRunnerAdapter)(nil)

// testName matches the names go test -list prints for what -run selects.
var testName = regexp.MustCompile(`^(Test|Example|Fuzz)\S*$`)

// TestCoverage lists the tests of testFile's package and runs each on its own
// with a coverage profile, under the adapter's flags; without perTest it runs
// them all once, with one profile.
func (a *LocalTestRunnerAdapter) TestCoverage(ctx context.Context, workDir, testFile string, perTest bool) (*domain.TestCoverage, error) {
	dir, err := os.MkdirTemp("", "gooze-cover-")
	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(dir) //nolint:errcheck // best effort cleanup.

	if !perTest {
		return a.packageCoverage(ctx, workDir, testFile, filepath.Join(dir, "all.out"))
	}

	if binPath, _, err := a.compileTestBinary(ctx, workDir, testFile, dir, "-cover"); err == nil {
		return a.binaryPerTestCoverage(ctx, workDir, testFile, dir, binPath)
	}

	return a.goTestPerTestCoverage(ctx, workDir, testFile, dir)
}

func (a *LocalTestRunnerAdapter) binaryPerTestCoverage(ctx context.Context, workDir, testFile, dir, binPath string) (*domain.TestCoverage, error) {
	pkgDir := filepath.Dir(testFile)
	baseFlags := a.mergeSkipFlags(workDir, testFile, "-test.skip", binaryTestFlags(a.flags))

	out, err := a.runTestBinary(ctx, pkgDir, binPath, append(cloneFlags(baseFlags), "-test.list=."), nil)
	if err != nil {
		return nil, fmt.Errorf("list tests: %w: %s", err, out)
	}

	return collectPerTestCoverage(ctx, dir, out, func(test, profile string) (string, error) {
		args := append(cloneFlags(baseFlags), "-test.run=^"+regexp.QuoteMeta(test)+"$", "-test.coverprofile="+profile)
		return a.runTestBinary(ctx, pkgDir, binPath, args, nil)
	})
}

func (a *LocalTestRunnerAdapter) goTestPerTestCoverage(ctx context.Context, workDir, testFile, dir string) (*domain.TestCoverage, error) {
	out, err := a.runGoTest(ctx, workDir, testFile, "", a.skipFlags(workDir, testFile, append(cloneFlags(a.flags), "-list", ".")))
	if err != nil {
		return nil, fmt.Errorf("list tests: %w: %s", err, out)
	}

	return collectPerTestCoverage(ctx, dir, out, func(test, profile string) (string, error) {
		flags := append(cloneFlags(a.flags), "-run", "^"+regexp.QuoteMeta(test)+"$", "-coverprofile="+profile)
		return a.runGoTest(ctx, workDir, testFile, "", a.skipFlags(workDir, testFile, flags))
	})
}

func collectPerTestCoverage(ctx context.Context, dir, listOut string, runTest func(test, profile string) (string, error)) (*domain.TestCoverage, error) {
	coverage := domain.NewTestCoverage()

	for i, test := range parseTestList(listOut) {
		profile := filepath.Join(dir, strconv.Itoa(i)+".out")
		// A test that fails alone depends on another one: the map can't be
		// trusted, and the package runs every test.
		if out, err := runTest(test, profile); err != nil {
			return nil, fmt.Errorf("%s alone: %w: %s", test, err, out)
		}

		data, err := os.ReadFile(profile) //nolint:gosec // a profile in the run's own temp dir.
		if err != nil {
			return nil, err
		}

		addProfile(coverage, test, string(data))
	}

	return coverage, ctx.Err()
}

// packageCoverage runs every test of testFile's package once with a coverage
// profile at profile, and returns its blocks under one nameless test.
func (a *LocalTestRunnerAdapter) packageCoverage(ctx context.Context, workDir, testFile, profile string) (*domain.TestCoverage, error) {
	flags := append(cloneFlags(a.flags), "-coverprofile="+profile)
	if out, err := a.runGoTest(ctx, workDir, testFile, "", a.skipFlags(workDir, testFile, flags)); err != nil {
		return nil, fmt.Errorf("coverage run: %w: %s", err, out)
	}

	data, err := os.ReadFile(profile) //nolint:gosec // a profile in the run's own temp dir.
	if err != nil {
		return nil, err
	}

	coverage := domain.NewTestCoverage()
	addProfile(coverage, "", string(data))

	return coverage, nil
}

// RunSelectedTests is RunMutantTest that runs only tests.
func (a *LocalTestRunnerAdapter) RunSelectedTests(ctx context.Context, workDir, testFile, overlay string, tests []string) (string, error) {
	flags := append([]string{"-failfast", "-run", exactMatchPattern(tests)}, a.flags...)

	return a.runGoTest(ctx, workDir, testFile, overlay, a.skipFlags(workDir, testFile, flags))
}

// cloneFlags returns a copy of flags to append to.
func cloneFlags(flags []string) []string {
	return append([]string(nil), flags...)
}

// addProfile records in coverage the blocks of test's profile.
func addProfile(coverage *domain.TestCoverage, test, profile string) {
	for file, blocks := range parseCoverProfile(profile) {
		for _, block := range blocks {
			coverage.Add(test, file, block)
		}
	}
}

// parseTestList returns the names go test -list printed in out.
func parseTestList(out string) []string {
	var tests []string

	for line := range strings.Lines(out) {
		if name := strings.TrimSpace(line); testName.MatchString(name) {
			tests = append(tests, name)
		}
	}

	return tests
}

// parseCoverProfile returns the blocks of a coverage profile, by file name.
func parseCoverProfile(profile string) map[string][]domain.CoverBlock {
	blocks := map[string][]domain.CoverBlock{}

	for line := range strings.Lines(profile) {
		// file:startLine.startCol,endLine.endCol statements count
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}

		file, span, _ := strings.Cut(fields[0], ":")
		start, end, _ := strings.Cut(span, ",")

		block, ok := parseSpan(start, end)
		if !ok {
			continue
		}

		// Equivalent: a count is a non-negative number, so != "0" is > "0".
		block.Run = fields[2] != "0" //gooze:ignore comparison
		name := path.Base(filepath.ToSlash(file))
		blocks[name] = append(blocks[name], block)
	}

	return blocks
}

// parseSpan parses the line.column positions of a block; false when one
// doesn't parse.
func parseSpan(start, end string) (domain.CoverBlock, bool) {
	var numbers [4]int

	for i, part := range []string{start, end} {
		line, column, _ := strings.Cut(part, ".")

		var err1, err2 error

		numbers[2*i], err1 = strconv.Atoi(line)
		numbers[2*i+1], err2 = strconv.Atoi(column)

		if err1 != nil || err2 != nil {
			return domain.CoverBlock{}, false
		}
	}

	return domain.CoverBlock{StartLine: numbers[0], StartCol: numbers[1], EndLine: numbers[2], EndCol: numbers[3]}, true
}
