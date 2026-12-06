package domain

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	m "gooze.dev/pkg/gooze/internal/model"
)

// TestCoverage tells which tests of a package run which blocks of its files,
// by file name, as coverage profiles count them.
type TestCoverage struct {
	byFile map[string][]testedBlock
}

// CoverBlock is a block of a coverage profile: from StartLine.StartCol to
// EndLine.EndCol, and whether a test's run counted it.
type CoverBlock struct {
	StartLine, StartCol, EndLine, EndCol int
	Run                                  bool
}

type testedBlock struct {
	test string
	CoverBlock
}

// contains reports whether the block holds line, at column when it is known
// (above 0).
func (b CoverBlock) contains(line, column int) bool {
	// Equivalent: a column is never negative, so <= 0 is == 0.
	if column <= 0 { //gooze:ignore comparison
		return b.StartLine <= line && line <= b.EndLine
	}

	// Equivalent: past the first test, == is >= and <= on the lines.
	after := line > b.StartLine || line == b.StartLine && column >= b.StartCol //gooze:ignore comparison
	before := line < b.EndLine || line == b.EndLine && column <= b.EndCol      //gooze:ignore comparison

	return after && before
}

// NewTestCoverage returns a TestCoverage that knows no test.
func NewTestCoverage() *TestCoverage {
	return &TestCoverage{byFile: map[string][]testedBlock{}}
}

// Add records block of file from the profile of test.
func (c *TestCoverage) Add(test, file string, block CoverBlock) {
	c.byFile[file] = append(c.byFile[file], testedBlock{test: test, CoverBlock: block})
}

// At returns the tests that ran a block holding line and column of file, in
// name order, and whether any profile counts a block there: code outside
// every block, such as a package-level initialiser, isn't measured.
func (c *TestCoverage) At(file string, line, column int) ([]string, bool) {
	var (
		tests    []string
		measured bool
	)

	for _, block := range c.byFile[file] {
		if !block.contains(line, column) {
			continue
		}

		measured = true

		if block.Run && !slices.Contains(tests, block.test) {
			tests = append(tests, block.test)
		}
	}

	slices.Sort(tests)

	return tests, measured
}

// TestCoverageMapper is a TestRunnerAdapter that can tell which tests of
// testFile's package cover which lines, by running each test on its own with
// a coverage profile, or, without perTest, which lines any test covers, by
// running them all once.
type TestCoverageMapper interface {
	TestCoverage(ctx context.Context, workDir, testFile string, perTest bool) (*TestCoverage, error)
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
	// per test or of them all, or nil when its test runner can't tell.
	TestCoverage(ctx context.Context, mutation m.Mutation, perTest bool) (*TestCoverage, error)
}

// TestCoverage maps the tests of mutation's package in the workspace's copy.
func (ws *workspace) TestCoverage(ctx context.Context, mutation m.Mutation, perTest bool) (*TestCoverage, error) {
	mapper, ok := ws.testAdapter.(TestCoverageMapper)
	if !ok {
		return nil, nil //nolint:nilnil // nil: the runner can't tell.
	}

	testPath, err := ws.copiedTestPath(ctx, mutation)
	if err != nil {
		return nil, err
	}

	return mapper.TestCoverage(ctx, string(ws.tmpDir), string(testPath), perTest)
}

// TestCoverage maps the tests of mutation's package in the project itself.
func (ws *overlayWorkspace) TestCoverage(ctx context.Context, mutation m.Mutation, perTest bool) (*TestCoverage, error) {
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

	return mapper.TestCoverage(ctx, string(root), string(sourcePath), perTest)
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
// run its position, when checks select them; false when none does. A package
// whose coverage the workspace can't map, a mutant without a line, or one
// outside the blocks profiles count runs every test.
func (c *testChecks) selectTests(ctx context.Context, ws Workspace, mutation m.Mutation) (context.Context, bool) {
	coverage := c.mapped(ctx, ws, mutation)
	if coverage == nil {
		return ctx, true
	}

	tests, measured := coverage.At(filepath.Base(mutation.Source.Origin.FullPath), mutation.Line, mutation.Column)

	switch {
	case !measured:
		// No profile counts its position, as for a package-level
		// initialiser or the expression of a case: run every test.
		return ctx, true
	case len(tests) > 0 && c.covering:
		return withSelectedTests(ctx, tests), true
	case len(tests) > 0:
		return ctx, true
	default:
		// No test runs it, unless one runs it in a binary it builds, which
		// profiles don't see.
		return ctx, !c.trustUncovered
	}
}

// mapped returns the coverage of mutation's package when checks select
// tests and the workspace can map them, or nil.
func (c *testChecks) mapped(ctx context.Context, ws Workspace, mutation m.Mutation) *TestCoverage {
	reader, ok := ws.(TestCoverageReader)
	// A mutant without a line (0) is in no block, so it runs every test.
	if !c.covering && !c.uncovered || !ok || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return nil
	}

	return c.coverageOf(filepath.Dir(mutation.Source.Origin.FullPath), func() *TestCoverage {
		coverage, err := reader.TestCoverage(ctx, mutation, c.covering)
		if err != nil {
			slog.Warn("Failed to map the tests of a package to what they run; running all its tests", "source", mutation.Source.Origin.ShortPath, "error", err)
			return nil
		}

		return coverage
	})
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

// mapsDiffCoverage reports whether a run maps which changed lines no test
// runs: a --diff run with run.diff_coverage.
func (args TestArgs) mapsDiffCoverage() bool {
	return args.Diff != "" && args.DiffCoverage
}
