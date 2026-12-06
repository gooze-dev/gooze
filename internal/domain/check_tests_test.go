package domain_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	domain "gooze.dev/pkg/gooze/internal/domain"
	domainmocks "gooze.dev/pkg/gooze/internal/domain/mocks"
	m "gooze.dev/pkg/gooze/internal/model"
)

func TestOrchestrator_Overlay_CheckTestsRebuildsLikeAMutant(t *testing.T) {
	fsAdapter := domainmocks.NewMockSourceFSAdapter(t)
	trAdapter := domainmocks.NewMockTestRunnerAdapter(t)
	ctx := context.Background()
	mutation := makeTestMutation()
	mutation.Source.Origin.ShortPath = "internal/max/main.go"
	tmpDir := m.Path("/tmp/ovl")

	fsAdapter.EXPECT().FindProjectRoot(ctx, m.Path("/project/main.go")).Return(m.Path("/project"), nil).Twice()
	fsAdapter.EXPECT().ReadFile(ctx, m.Path("/project/main.go")).Return([]byte("package main\n"), nil).Twice()
	fsAdapter.EXPECT().CreateTempDir(ctx, "gooze-overlay-*").Return(tmpDir, nil).Once()
	fsAdapter.EXPECT().JoinPath(ctx, string(tmpDir), "mutant.go").Return(m.Path("/tmp/ovl/mutant.go"))
	fsAdapter.EXPECT().JoinPath(ctx, string(tmpDir), "overlay.json").Return(m.Path("/tmp/ovl/overlay.json"))
	// The source with a function more, named anew each run: its package,
	// and every package built on it, rebuild as a mutant's do instead of
	// coming from the build cache.
	fsAdapter.EXPECT().WriteFile(ctx, m.Path("/tmp/ovl/mutant.go"), mock.MatchedBy(isBaselineSource), os.FileMode(0o600)).Return(nil)
	fsAdapter.EXPECT().WriteFile(ctx, m.Path("/tmp/ovl/overlay.json"),
		[]byte(`{"Replace":{"/project/main.go":"/tmp/ovl/mutant.go"}}`), os.FileMode(0o600)).Return(nil)
	trAdapter.EXPECT().RunGoTest(ctx, "/project", "/project/main.go", "/tmp/ovl/overlay.json").Return("ok", nil).Once()
	trAdapter.EXPECT().RunGoTest(ctx, "/project", "/project/main.go", "/tmp/ovl/overlay.json").Return("--- FAIL: TestMax\nFAIL\n", errors.New("exit status 1")).Once()
	fsAdapter.EXPECT().RemoveAll(mock.Anything, tmpDir).Return(nil)

	ws := domain.NewOrchestrator(fsAdapter, trAdapter).NewWorkspace(domain.WorkspaceOverlay)
	defer ws.Close(ctx)

	require.NoError(t, ws.(domain.TestChecker).CheckTests(ctx, mutation))

	err := ws.(domain.TestChecker).CheckTests(ctx, mutation)

	var failing *domain.FailingTestsError
	require.ErrorAs(t, err, &failing)
	require.Equal(t, "./internal/max", failing.Package)
	require.Equal(t, "--- FAIL: TestMax\nFAIL\n", failing.Output)
	require.False(t, failing.TimedOut)
	require.EqualError(t, err, "tests of ./internal/max fail without any mutation")
}

func TestOrchestrator_DeepCopy_CheckTestsRunsInTheCopy(t *testing.T) {
	fsAdapter := domainmocks.NewMockSourceFSAdapter(t)
	trAdapter := domainmocks.NewMockTestRunnerAdapter(t)
	ctx, cancel := context.WithCancel(context.Background())
	mutation := makeTestMutation()
	mutation.Source.Origin.ShortPath = "main.go"
	projectRoot := m.Path("/project")
	tmpDir := m.Path("/tmp/mut")

	fsAdapter.EXPECT().FindProjectRoot(ctx, m.Path("/project/main.go")).Return(projectRoot, nil)
	fsAdapter.EXPECT().CreateTempDir(ctx, "gooze-mutation-*").Return(tmpDir, nil)
	fsAdapter.EXPECT().CopyDir(ctx, projectRoot, tmpDir).Return(nil)
	fsAdapter.EXPECT().RelPath(ctx, projectRoot, m.Path(mutation.Source.Test.FullPath)).Return(m.Path("main_test.go"), nil)
	fsAdapter.EXPECT().JoinPath(ctx, string(tmpDir), "main_test.go").Return(m.Path("/tmp/mut/main_test.go"))
	// The copy's source gets the baseline function for the check, then its
	// own content back.
	fsAdapter.EXPECT().RelPath(ctx, projectRoot, m.Path("/project/main.go")).Return(m.Path("main.go"), nil)
	fsAdapter.EXPECT().JoinPath(ctx, string(tmpDir), "main.go").Return(m.Path("/tmp/mut/main.go"))
	fsAdapter.EXPECT().ReadFile(ctx, m.Path("/tmp/mut/main.go")).Return([]byte("package main\n"), nil)
	fsAdapter.EXPECT().WriteFile(ctx, m.Path("/tmp/mut/main.go"), mock.MatchedBy(isBaselineSource), os.FileMode(0o600)).Return(nil).Once()
	fsAdapter.EXPECT().WriteFile(mock.Anything, m.Path("/tmp/mut/main.go"), []byte("package main\n"), os.FileMode(0o600)).Return(nil).Once()
	// The tests hang until the timeout cancels them.
	trAdapter.EXPECT().RunGoTest(ctx, "/tmp/mut", "/tmp/mut/main_test.go", "").
		RunAndReturn(func(context.Context, string, string, string) (string, error) {
			cancel()
			return "", context.Canceled
		})
	fsAdapter.EXPECT().RemoveAll(mock.Anything, tmpDir).Return(nil)

	ws := domain.NewOrchestrator(fsAdapter, trAdapter).NewWorkspace(domain.WorkspaceDeepCopy)
	defer ws.Close(ctx)

	err := ws.(domain.TestChecker).CheckTests(ctx, mutation)

	var failing *domain.FailingTestsError
	require.ErrorAs(t, err, &failing)
	require.Equal(t, ".", failing.Package)
	require.True(t, failing.TimedOut)
	require.EqualError(t, err, "tests of . don't finish within the mutation timeout without any mutation")
}

func TestOrchestrator_Overlay_CheckTestsOverMemoryLimit(t *testing.T) {
	fsAdapter := domainmocks.NewMockSourceFSAdapter(t)
	trAdapter := domainmocks.NewMockTestRunnerAdapter(t)
	ctx := context.Background()
	mutation := makeTestMutation()
	mutation.Source.Origin.ShortPath = "internal/max/main.go"

	fsAdapter.EXPECT().FindProjectRoot(ctx, m.Path("/project/main.go")).Return(m.Path("/project"), nil)
	expectBaselineOverlay(ctx, fsAdapter)
	trAdapter.EXPECT().RunGoTest(ctx, "/project", "/project/main.go", "/tmp/ovl/overlay.json").
		Return("=== RUN   TestMax\n", fmt.Errorf("go test held more than 4096 MiB: %w", domain.ErrMemoryLimit)).Once()

	ws := domain.NewOrchestrator(fsAdapter, trAdapter).NewWorkspace(domain.WorkspaceOverlay)
	defer ws.Close(ctx)

	err := ws.(domain.TestChecker).CheckTests(ctx, mutation)

	var failing *domain.FailingTestsError
	require.ErrorAs(t, err, &failing)
	require.Equal(t, "./internal/max", failing.Package)
	require.True(t, failing.OverMemory)
	require.False(t, failing.OverDisk)
	require.False(t, failing.TimedOut)
	require.EqualError(t, err, "tests of ./internal/max use more memory than run.mutation_memory allows without any mutation")
}

func TestOrchestrator_Overlay_CheckTestsOverDiskLimit(t *testing.T) {
	fsAdapter := domainmocks.NewMockSourceFSAdapter(t)
	trAdapter := domainmocks.NewMockTestRunnerAdapter(t)
	ctx := context.Background()
	mutation := makeTestMutation()
	mutation.Source.Origin.ShortPath = "internal/max/main.go"

	fsAdapter.EXPECT().FindProjectRoot(ctx, m.Path("/project/main.go")).Return(m.Path("/project"), nil)
	expectBaselineOverlay(ctx, fsAdapter)
	trAdapter.EXPECT().RunGoTest(ctx, "/project", "/project/main.go", "/tmp/ovl/overlay.json").
		Return("=== RUN   TestMax\n", fmt.Errorf("go test wrote more than 1024 MiB: %w", domain.ErrDiskLimit)).Once()

	ws := domain.NewOrchestrator(fsAdapter, trAdapter).NewWorkspace(domain.WorkspaceOverlay)
	defer ws.Close(ctx)

	err := ws.(domain.TestChecker).CheckTests(ctx, mutation)

	var failing *domain.FailingTestsError
	require.ErrorAs(t, err, &failing)
	require.True(t, failing.OverDisk)
	require.False(t, failing.OverMemory)
	require.False(t, failing.TimedOut)
	require.EqualError(t, err, "tests of ./internal/max write more temp files than run.mutation_disk allows without any mutation")
}

// expectBaselineOverlay expects the overlay of a baseline check of
// /project/main.go, written to /tmp/ovl.
func expectBaselineOverlay(ctx context.Context, fsAdapter *domainmocks.MockSourceFSAdapter) {
	fsAdapter.EXPECT().ReadFile(ctx, m.Path("/project/main.go")).Return([]byte("package main\n"), nil)
	fsAdapter.EXPECT().CreateTempDir(ctx, "gooze-overlay-*").Return(m.Path("/tmp/ovl"), nil)
	fsAdapter.EXPECT().JoinPath(ctx, "/tmp/ovl", "mutant.go").Return(m.Path("/tmp/ovl/mutant.go"))
	fsAdapter.EXPECT().JoinPath(ctx, "/tmp/ovl", "overlay.json").Return(m.Path("/tmp/ovl/overlay.json"))
	fsAdapter.EXPECT().WriteFile(ctx, mock.Anything, mock.Anything, os.FileMode(0o600)).Return(nil)
	fsAdapter.EXPECT().RemoveAll(mock.Anything, m.Path("/tmp/ovl")).Return(nil)
}

// isBaselineSource reports whether content is "package main\n" with a
// baseline function added.
func isBaselineSource(content []byte) bool {
	return regexp.MustCompile(`^package main\n\nfunc goozeBaseline[0-9a-z]+\(\) \{\}\n$`).Match(content)
}
