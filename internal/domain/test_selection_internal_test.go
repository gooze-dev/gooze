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
}

func (w *coverageWorkspace) Run(context.Context, m.Mutation) (m.Result, error) { return nil, nil }
func (w *coverageWorkspace) Close(context.Context)                             {}
func (w *coverageWorkspace) TestCoverage(context.Context, m.Mutation) (*TestCoverage, error) {
	w.calls++
	return w.coverage, w.err
}

func TestTestChecks_SelectTests(t *testing.T) {
	coverage := NewTestCoverage()
	coverage.Measure("a.go", 1, 9)
	coverage.Add("TestB", "a.go", 3, 5)
	coverage.Add("TestA", "a.go", 4, 4)
	coverage.Add("TestA", "a.go", 4, 6)
	coverage.Add("TestC", "b.go", 4, 4)

	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go", ShortPath: "a.go"}, Test: &rpt.File{FullPath: "/p/a_test.go"}}
	at := func(line int) m.Mutation { return m.Mutation{Source: source, Line: line} }

	ws := &coverageWorkspace{coverage: coverage}
	checks := newTestChecks(TestSelectionCovering)

	ctx, covered := checks.selectTests(context.Background(), ws, at(4))
	assert.True(t, covered)
	assert.Equal(t, []string{"TestA", "TestB"}, selectedTests(ctx))

	ctx, covered = checks.selectTests(context.Background(), ws, at(6))
	assert.True(t, covered)
	assert.Equal(t, []string{"TestA"}, selectedTests(ctx))

	_, covered = checks.selectTests(context.Background(), ws, at(9))
	assert.False(t, covered, "no test covers line 9")

	ctx, covered = checks.selectTests(context.Background(), ws, at(12))
	assert.True(t, covered, "a line no profile counts, such as a package-level initialiser, runs every test")
	assert.Nil(t, selectedTests(ctx))
	assert.Equal(t, 1, ws.calls, "one map per package")

	ctx, covered = checks.selectTests(context.Background(), ws, at(0))
	assert.True(t, covered, "a mutant without a line runs every test")
	assert.Nil(t, selectedTests(ctx))
}

func TestTestChecks_SelectTestsRunsEveryTestWhenItCantMap(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go"}, Test: &rpt.File{FullPath: "/p/a_test.go"}}
	mutation := m.Mutation{Source: source, Line: 4}

	for name, tc := range map[string]struct {
		selection TestSelection
		ws        Workspace
	}{
		"package selection": {TestSelectionPackage, &coverageWorkspace{coverage: NewTestCoverage()}},
		"no coverage":       {TestSelectionCovering, &coverageWorkspace{}},
		"an error":          {TestSelectionCovering, &coverageWorkspace{err: errors.New("boom")}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, covered := newTestChecks(tc.selection).selectTests(context.Background(), tc.ws, mutation)
			assert.True(t, covered)
			assert.Nil(t, selectedTests(ctx))
		})
	}
}

func TestNewTestChecks_CoveringOnlyWhenAsked(t *testing.T) {
	assert.True(t, newTestChecks(TestSelectionCovering).covering)
	assert.False(t, newTestChecks(TestSelectionPackage).covering)
	assert.False(t, newTestChecks("").covering, "unset")
}

func TestTestChecks_SelectTestsNeedsATestFile(t *testing.T) {
	coverage := NewTestCoverage()
	coverage.Measure("a.go", 4, 4)
	coverage.Add("TestA", "a.go", 4, 4)
	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go"}}

	ctx, covered := newTestChecks(TestSelectionCovering).selectTests(context.Background(), &coverageWorkspace{coverage: coverage}, m.Mutation{Source: source, Line: 4})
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
