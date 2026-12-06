package domain

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	m "gooze.dev/pkg/gooze/internal/model"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// coverageWorkspace maps its packages with coverage, counting the calls.
type coverageWorkspace struct {
	coverage *TestCoverage
	err      error
	calls    int
	perTest  []bool
}

func (w *coverageWorkspace) Run(context.Context, m.Mutation) (m.Result, error) { return nil, nil }
func (w *coverageWorkspace) Close(context.Context)                             {}
func (w *coverageWorkspace) TestCoverage(_ context.Context, _ m.Mutation, perTest bool) (*TestCoverage, error) {
	w.calls++
	w.perTest = append(w.perTest, perTest)
	return w.coverage, w.err
}

func TestTestChecks_SelectTests(t *testing.T) {
	block := func(sl, sc, el, ec int, run bool) CoverBlock {
		return CoverBlock{StartLine: sl, StartCol: sc, EndLine: el, EndCol: ec, Run: run}
	}

	coverage := NewTestCoverage()
	coverage.Add("TestB", "a.go", block(3, 10, 5, 2, true))
	coverage.Add("TestA", "a.go", block(4, 1, 4, 30, true))
	coverage.Add("TestA", "a.go", block(4, 1, 6, 2, true))
	coverage.Add("TestA", "a.go", block(8, 13, 9, 2, false))
	coverage.Add("TestB", "a.go", block(8, 13, 9, 2, false))

	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go", ShortPath: "a.go"}, Test: &rpt.File{FullPath: "/p/a_test.go"}}
	at := func(line, column int) m.Mutation { return m.Mutation{Source: source, Line: line, Column: column} }

	ws := &coverageWorkspace{coverage: coverage}
	checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionCovering, WorkspaceOverlay)

	ctx, covered := checks.selectTests(context.Background(), ws, at(4, 5))
	assert.True(t, covered)
	assert.Equal(t, []string{"TestA", "TestB"}, selectedTests(ctx))

	ctx, covered = checks.selectTests(context.Background(), ws, at(6, 1))
	assert.True(t, covered)
	assert.Equal(t, []string{"TestA"}, selectedTests(ctx))

	_, covered = checks.selectTests(context.Background(), ws, at(9, 1))
	assert.False(t, covered, "no test runs it")
	assert.Equal(t, 1, ws.calls, "one map per package")

	ctx, covered = checks.selectTests(context.Background(), ws, at(8, 7))
	assert.True(t, covered, "the expression of a case, before its body's block, runs every test")
	assert.Nil(t, selectedTests(ctx))

	ctx, covered = checks.selectTests(context.Background(), ws, at(12, 3))
	assert.True(t, covered, "a package-level initialiser runs every test")
	assert.Nil(t, selectedTests(ctx))

	ctx, covered = checks.selectTests(context.Background(), ws, at(0, 0))
	assert.True(t, covered, "a mutant without a line runs every test")
	assert.Nil(t, selectedTests(ctx))

	_, covered = newTestChecks(baselinePolicy{runs: 1}, TestSelectionCovering, WorkspaceDeepCopy).selectTests(context.Background(), ws, at(9, 1))
	assert.True(t, covered, "in a copy, a test may run it in a binary it builds")
}

func TestCoverBlock_Contains(t *testing.T) {
	b := CoverBlock{StartLine: 3, StartCol: 10, EndLine: 5, EndCol: 2}

	for _, tc := range []struct {
		line, column int
		want         bool
	}{
		{3, 9, false}, {3, 10, true}, {4, 1, true}, {5, 2, true}, {5, 3, false},
		{2, 50, false}, {6, 1, false}, {3, 1, false}, {3, 0, true}, {5, 0, true}, {2, 0, false}, {6, 0, false},
	} {
		assert.Equal(t, tc.want, b.contains(tc.line, tc.column), "%d.%d", tc.line, tc.column)
	}
}

// plainWorkspace can't map coverage.
type plainWorkspace struct{}

func (plainWorkspace) Run(context.Context, m.Mutation) (m.Result, error) { return nil, nil }
func (plainWorkspace) Close(context.Context)                             {}

func TestTestChecks_SelectTestsRunsEveryTestWhenItCantMap(t *testing.T) {
	mappedA := NewTestCoverage()
	mappedA.Add("TestA", "a.go", CoverBlock{StartLine: 1, StartCol: 1, EndLine: 9, EndCol: 1, Run: true})

	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go"}, Test: &rpt.File{FullPath: "/p/a_test.go"}}
	mutation := m.Mutation{Source: source, Line: 4}

	for name, tc := range map[string]struct {
		selection TestSelection
		ws        Workspace
	}{
		"package selection": {TestSelectionPackage, &coverageWorkspace{coverage: mappedA}},
		"no map":            {TestSelectionCovering, plainWorkspace{}},
		"no coverage":       {TestSelectionCovering, &coverageWorkspace{}},
		"an error":          {TestSelectionCovering, &coverageWorkspace{err: errors.New("boom")}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, covered := newTestChecks(baselinePolicy{runs: 1}, tc.selection, WorkspaceOverlay).selectTests(context.Background(), tc.ws, mutation)
			assert.True(t, covered)
			assert.Nil(t, selectedTests(ctx))
		})
	}
}

func TestNewTestChecks_CoveringOnlyWhenAsked(t *testing.T) {
	assert.True(t, newTestChecks(baselinePolicy{runs: 1}, TestSelectionCovering, WorkspaceOverlay).covering)
	assert.False(t, newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay).covering)
	assert.False(t, newTestChecks(baselinePolicy{runs: 1}, "", WorkspaceOverlay).covering, "unset")
	assert.True(t, newTestChecks(baselinePolicy{runs: 1}, TestSelectionCovering, "").trustUncovered)
	assert.False(t, newTestChecks(baselinePolicy{runs: 1}, TestSelectionCovering, WorkspaceDeepCopy).trustUncovered)
}

func TestTestChecks_SelectTestsNeedsATestFile(t *testing.T) {
	coverage := NewTestCoverage()
	coverage.Add("TestA", "a.go", CoverBlock{StartLine: 4, StartCol: 1, EndLine: 4, EndCol: 9, Run: true})
	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go"}}

	ctx, covered := newTestChecks(baselinePolicy{runs: 1}, TestSelectionCovering, WorkspaceOverlay).selectTests(context.Background(), &coverageWorkspace{coverage: coverage}, m.Mutation{Source: source, Line: 4})
	assert.True(t, covered)
	assert.Nil(t, selectedTests(ctx))
}

// selectingRunner records which way a mutant's tests were run.
type selectingRunner struct{ ran string }

func (r *selectingRunner) RunGoTest(context.Context, string, string, string) (string, error) {
	r.ran = "all"
	return "", nil
}

func (r *selectingRunner) RunSelectedTests(_ context.Context, _, _, _ string, tests []string) (string, error) {
	r.ran = strings.Join(tests, ",")
	return "", nil
}

func TestRunMutantTests_SelectedTests(t *testing.T) {
	runner := &selectingRunner{}

	_, _ = runMutantTests(withSelectedTests(context.Background(), []string{"TestA"}), runner, "/w", "/w/a_test.go", "")
	assert.Equal(t, "TestA", runner.ran)

	_, _ = runMutantTests(context.Background(), runner, "/w", "/w/a_test.go", "")
	assert.Equal(t, "all", runner.ran, "no selection")

	_, _ = runMutantTests(withSelectedTests(context.Background(), []string{}), runner, "/w", "/w/a_test.go", "")
	assert.Equal(t, "all", runner.ran, "an empty selection")
}

func TestColumnForOffset(t *testing.T) {
	content := []byte("ab\ncde\n")

	assert.Equal(t, 1, columnForOffset(content, 0))
	assert.Equal(t, 2, columnForOffset(content, 1))
	assert.Equal(t, 1, columnForOffset(content, 3), "first byte of the second line")
	assert.Equal(t, 3, columnForOffset(content, 5))
	assert.Equal(t, 1, columnForOffset(content, 7), "the end, after the last newline")
	assert.Equal(t, 4, columnForOffset(content, 6))
	assert.Equal(t, 0, columnForOffset(content, -1), "no difference")
	assert.Equal(t, 0, columnForOffset(content, 9), "past the end")
}

func TestTestChecks_SelectTestsInADiffRunMarksUncoveredLines(t *testing.T) {
	coverage := NewTestCoverage()
	coverage.Add("", "a.go", CoverBlock{StartLine: 3, StartCol: 1, EndLine: 5, EndCol: 2, Run: true})
	coverage.Add("", "a.go", CoverBlock{StartLine: 7, StartCol: 1, EndLine: 9, EndCol: 2, Run: false})

	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go", ShortPath: "a.go"}, Test: &rpt.File{FullPath: "/p/a_test.go"}}
	at := func(line int) m.Mutation { return m.Mutation{Source: source, Line: line} }

	t.Run("a covered line runs every test", func(t *testing.T) {
		ws := &coverageWorkspace{coverage: coverage}
		checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay).withDiffCoverage(true)

		ctx, covered := checks.selectTests(context.Background(), ws, at(4))
		assert.True(t, covered)
		assert.Nil(t, selectedTests(ctx))
		assert.Equal(t, []bool{false}, ws.perTest, "one run of the whole package")
	})

	t.Run("a line no test runs is not covered", func(t *testing.T) {
		ws := &coverageWorkspace{coverage: coverage}
		checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay).withDiffCoverage(true)

		_, covered := checks.selectTests(context.Background(), ws, at(8))
		assert.False(t, covered)
	})

	for name, checks := range map[string]*testChecks{
		"off":       newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay).withDiffCoverage(false),
		"deep copy": newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceDeepCopy).withDiffCoverage(true),
	} {
		t.Run(name+" maps nothing", func(t *testing.T) {
			ws := &coverageWorkspace{coverage: coverage}

			_, covered := checks.selectTests(context.Background(), ws, at(8))
			assert.True(t, covered)
			assert.Zero(t, ws.calls)
		})
	}

	t.Run("covering selection maps per test", func(t *testing.T) {
		ws := &coverageWorkspace{coverage: coverage}
		checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionCovering, WorkspaceOverlay).withDiffCoverage(true)

		checks.selectTests(context.Background(), ws, at(4))
		assert.Equal(t, []bool{true}, ws.perTest)
	})
}

func TestTestArgs_MapsDiffCoverage(t *testing.T) {
	diff := func(diff string, on bool) TestArgs {
		return TestArgs{EstimateArgs: EstimateArgs{Diff: diff}, DiffCoverage: on}
	}

	assert.True(t, diff("origin/main", true).mapsDiffCoverage())
	assert.False(t, diff("", true).mapsDiffCoverage(), "a full run")
	assert.False(t, diff("origin/main", false).mapsDiffCoverage(), "turned off")
	assert.False(t, diff("", false).mapsDiffCoverage())
}
