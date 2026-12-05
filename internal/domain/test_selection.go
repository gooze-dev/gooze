package domain

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	m "gooze.dev/pkg/gooze/internal/model"
)

// TestCoverage tells which tests of a package cover which lines of its
// files, by file name.
type TestCoverage struct {
	byFile map[string][]coveredLines
}

type coveredLines struct {
	test       string
	start, end int
}

// NewTestCoverage returns a TestCoverage that knows no test.
func NewTestCoverage() *TestCoverage {
	return &TestCoverage{byFile: map[string][]coveredLines{}}
}

// Add records that test covers lines start to end of file.
func (c *TestCoverage) Add(test, file string, start, end int) {
	c.byFile[file] = append(c.byFile[file], coveredLines{test: test, start: start, end: end})
}

// TestsAt returns the tests that cover line of file, in name order.
func (c *TestCoverage) TestsAt(file string, line int) []string {
	var tests []string

	for _, covered := range c.byFile[file] {
		if covered.start <= line && line <= covered.end && !slices.Contains(tests, covered.test) {
			tests = append(tests, covered.test)
		}
	}

	slices.Sort(tests)

	return tests
}

// TestCoverageMapper is a TestRunnerAdapter that can tell which tests of
// testFile's package cover which lines, by running each test on its own with
// a coverage profile.
type TestCoverageMapper interface {
	TestCoverage(ctx context.Context, workDir, testFile string) (*TestCoverage, error)
}

// TestSelectingRunner is a MutantTestRunner that can run only some tests of
// a mutant's package.
type TestSelectingRunner interface {
	RunSelectedTests(ctx context.Context, workDir, testFile, overlay string, tests []string) (output string, err error)
}

type selectedTestsKey struct{}

// withSelectedTests has the mutant tests run under ctx run only tests.
func withSelectedTests(ctx context.Context, tests []string) context.Context {
	return context.WithValue(ctx, selectedTestsKey{}, tests)
}

// selectedTests returns the tests a mutant's run under ctx is limited to, or
// nil for all of them.
func selectedTests(ctx context.Context) []string {
	tests, _ := ctx.Value(selectedTestsKey{}).([]string)

	return tests
}

// TestCoverageReader is a Workspace that can tell which tests of a mutant's
// package cover which lines.
type TestCoverageReader interface {
	// TestCoverage returns the coverage of the tests of mutation's package,
	// or nil when its test runner can't tell.
	TestCoverage(ctx context.Context, mutation m.Mutation) (*TestCoverage, error)
}

// TestCoverage maps the tests of mutation's package in the workspace's copy.
func (ws *workspace) TestCoverage(ctx context.Context, mutation m.Mutation) (*TestCoverage, error) {
	mapper, ok := ws.testAdapter.(TestCoverageMapper)
	if !ok {
		return nil, nil //nolint:nilnil // nil: the runner can't tell.
	}

	if err := validateMutation(mutation); err != nil {
		return nil, err
	}

	if err := ws.ensurePrepared(ctx, m.Path(mutation.Source.Origin.FullPath)); err != nil {
		return nil, err
	}

	testPath, err := ws.tmpPath(ctx, m.Path(mutation.Source.Test.FullPath))
	if err != nil {
		return nil, err
	}

	return mapper.TestCoverage(ctx, string(ws.tmpDir), string(testPath))
}

// TestCoverage maps the tests of mutation's package in the project itself.
func (ws *overlayWorkspace) TestCoverage(ctx context.Context, mutation m.Mutation) (*TestCoverage, error) {
	mapper, ok := ws.testAdapter.(TestCoverageMapper)
	if !ok {
		return nil, nil //nolint:nilnil // nil: the runner can't tell.
	}

	if err := validateMutation(mutation); err != nil {
		return nil, err
	}

	sourcePath := m.Path(mutation.Source.Origin.FullPath)

	root, err := ws.fsAdapter.FindProjectRoot(ctx, sourcePath)
	if err != nil {
		return nil, fmt.Errorf("failed to find project root: %w", err)
	}

	return mapper.TestCoverage(ctx, string(root), string(sourcePath))
}

// TestSelection is which tests of its package run against a mutant
// (run.test_selection).
type TestSelection string

const (
	// TestSelectionPackage runs every test of the package.
	TestSelectionPackage TestSelection = "package"
	// TestSelectionCovering runs only the tests that cover the mutant's line;
	// a line no test covers makes the mutant not covered.
	TestSelectionCovering TestSelection = "covering"
)

// selectTests limits the tests run against mutation under ctx to those that
// cover its line, when checks select them; false when none covers it. A
// package whose coverage the workspace can't map, or a mutant without a line,
// runs every test.
func (c *testChecks) selectTests(ctx context.Context, ws Workspace, mutation m.Mutation) (context.Context, bool) {
	reader, ok := ws.(TestCoverageReader)
	if !c.covering || !ok || mutation.Line == 0 || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return ctx, true
	}

	coverage := c.coverageOf(filepath.Dir(mutation.Source.Origin.FullPath), func() *TestCoverage {
		coverage, err := reader.TestCoverage(ctx, mutation)
		if err != nil {
			slog.Warn("Failed to map the tests of a package to the lines they cover; running all its tests", "source", mutation.Source.Origin.ShortPath, "error", err)
			return nil
		}

		return coverage
	})
	if coverage == nil {
		return ctx, true
	}

	tests := coverage.TestsAt(filepath.Base(mutation.Source.Origin.FullPath), mutation.Line)
	if len(tests) == 0 {
		return ctx, false
	}

	return withSelectedTests(ctx, tests), true
}

// coverageOf returns the coverage of the package in dir, mapping it with read
// for the first mutant of it; the others wait for that call.
func (c *testChecks) coverageOf(dir string, read func() *TestCoverage) *TestCoverage {
	c.mu.Lock()

	entry, ok := c.coverage[dir]
	if !ok {
		entry = &packageCoverage{}
		c.coverage[dir] = entry
	}

	c.mu.Unlock()

	entry.once.Do(func() { entry.coverage = read() })

	return entry.coverage
}
