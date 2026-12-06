package domain_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gooze.dev/pkg/gooze/internal/adapter"
	"gooze.dev/pkg/gooze/internal/domain"
	domainmocks "gooze.dev/pkg/gooze/internal/domain/mocks"
	m "gooze.dev/pkg/gooze/internal/model"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// mappingRunner is a test runner that maps coverage, recording its calls.
type mappingRunner struct {
	*domainmocks.MockTestRunnerAdapter
	coverage *domain.TestCoverage
	err      error
	calls    [][2]string
	perTest  []bool
}

func (r *mappingRunner) TestCoverage(_ context.Context, workDir, testFile string, perTest bool) (*domain.TestCoverage, error) {
	r.calls = append(r.calls, [2]string{workDir, testFile})
	r.perTest = append(r.perTest, perTest)
	return r.coverage, r.err
}

func TestWorkspace_TestCoverage_Overlay(t *testing.T) {
	ctx := context.Background()
	coverage := domain.NewTestCoverage()

	t.Run("maps in the project", func(t *testing.T) {
		fs := domainmocks.NewMockSourceFSAdapter(t)
		fs.EXPECT().FindProjectRoot(ctx, m.Path("/project/main.go")).Return(m.Path("/project"), nil)
		runner := &mappingRunner{MockTestRunnerAdapter: domainmocks.NewMockTestRunnerAdapter(t), coverage: coverage}

		ws := domain.NewOrchestrator(fs, runner).NewWorkspace(domain.WorkspaceOverlay)
		got, err := ws.(domain.TestCoverageReader).TestCoverage(ctx, makeTestMutation(), true)

		require.NoError(t, err)
		assert.Same(t, coverage, got)
		assert.Equal(t, [][2]string{{"/project", "/project/main.go"}}, runner.calls)

		_, err = ws.(domain.TestCoverageReader).TestCoverage(ctx, makeTestMutation(), false)
		require.NoError(t, err)
		assert.Equal(t, []bool{true, false}, runner.perTest)
	})

	t.Run("a runner that can't map", func(t *testing.T) {
		ws := domain.NewOrchestrator(domainmocks.NewMockSourceFSAdapter(t), domainmocks.NewMockTestRunnerAdapter(t)).NewWorkspace(domain.WorkspaceOverlay)
		got, err := ws.(domain.TestCoverageReader).TestCoverage(ctx, makeTestMutation(), true)

		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("errors", func(t *testing.T) {
		fs := domainmocks.NewMockSourceFSAdapter(t)
		fs.EXPECT().FindProjectRoot(ctx, m.Path("/project/main.go")).Return("", errors.New("no go.mod"))
		runner := &mappingRunner{MockTestRunnerAdapter: domainmocks.NewMockTestRunnerAdapter(t)}
		ws := domain.NewOrchestrator(fs, runner).NewWorkspace(domain.WorkspaceOverlay)

		_, err := ws.(domain.TestCoverageReader).TestCoverage(ctx, makeTestMutation(), true)
		require.ErrorContains(t, err, "no go.mod")

		_, err = ws.(domain.TestCoverageReader).TestCoverage(ctx, m.Mutation{}, true)
		require.Error(t, err, "a mutation without a source")
		assert.Empty(t, runner.calls)
	})
}

func TestWorkspace_TestCoverage_DeepCopy(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte("package p\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "p_test.go"), []byte("package p\n"), 0o600))

	source := rpt.Source{Origin: &rpt.File{FullPath: filepath.Join(dir, "p.go")}, Test: &rpt.File{FullPath: filepath.Join(dir, "p_test.go")}}
	coverage := domain.NewTestCoverage()

	t.Run("maps in the copy", func(t *testing.T) {
		runner := &mappingRunner{MockTestRunnerAdapter: domainmocks.NewMockTestRunnerAdapter(t), coverage: coverage}
		ws := domain.NewOrchestrator(adapter.NewLocalSourceFSAdapter(), runner).NewWorkspace(domain.WorkspaceDeepCopy)
		defer ws.Close(ctx)

		got, err := ws.(domain.TestCoverageReader).TestCoverage(ctx, m.Mutation{Source: source}, true)

		require.NoError(t, err)
		assert.Same(t, coverage, got)
		require.Len(t, runner.calls, 1)
		assert.NotEqual(t, dir, runner.calls[0][0], "a copy of the project")
		assert.Equal(t, "p_test.go", filepath.Base(runner.calls[0][1]))
		assert.Equal(t, runner.calls[0][0], filepath.Dir(runner.calls[0][1]))
	})

	t.Run("a runner that can't map", func(t *testing.T) {
		ws := domain.NewOrchestrator(adapter.NewLocalSourceFSAdapter(), domainmocks.NewMockTestRunnerAdapter(t)).NewWorkspace(domain.WorkspaceDeepCopy)
		defer ws.Close(ctx)

		got, err := ws.(domain.TestCoverageReader).TestCoverage(ctx, m.Mutation{Source: source}, true)
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("errors", func(t *testing.T) {
		runner := &mappingRunner{MockTestRunnerAdapter: domainmocks.NewMockTestRunnerAdapter(t)}
		ws := domain.NewOrchestrator(adapter.NewLocalSourceFSAdapter(), runner).NewWorkspace(domain.WorkspaceDeepCopy)
		defer ws.Close(ctx)

		_, err := ws.(domain.TestCoverageReader).TestCoverage(ctx, m.Mutation{}, true)
		require.Error(t, err, "a mutation without a source")

		missing := rpt.Source{Origin: &rpt.File{FullPath: filepath.Join(t.TempDir(), "q.go")}, Test: &rpt.File{FullPath: filepath.Join(t.TempDir(), "q_test.go")}}
		_, err = ws.(domain.TestCoverageReader).TestCoverage(ctx, m.Mutation{Source: missing}, true)
		require.Error(t, err, "no project around the source")
		assert.Empty(t, runner.calls)
	})
}
