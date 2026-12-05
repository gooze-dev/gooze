package domain_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	domain "gooze.dev/pkg/gooze/internal/domain"
	domainmocks "gooze.dev/pkg/gooze/internal/domain/mocks"
	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// checkingWorkspace is a Workspace that is also a TestChecker, as gooze's own
// workspaces are. Its mocks panic on an unexpected call from a worker instead
// of failing the test from that goroutine, which would hang the run.
type checkingWorkspace struct {
	*domainmocks.MockWorkspace
	*domainmocks.MockTestChecker
}

func newCheckingWorkspace(t *testing.T) checkingWorkspace {
	t.Helper()

	ws := checkingWorkspace{new(domainmocks.MockWorkspace), new(domainmocks.MockTestChecker)}
	ws.MockWorkspace.EXPECT().Close(mock.Anything).Return().Maybe()

	t.Cleanup(func() {
		ws.MockWorkspace.AssertExpectations(t)
		ws.MockTestChecker.AssertExpectations(t)
	})

	return ws
}

func checkSource(dir, name string) rpt.Source {
	return rpt.Source{
		Origin: &rpt.File{FullPath: "/p/" + dir + "/" + name + ".go", ShortPath: dir + "/" + name + ".go", Hash: dir + name},
		Test:   &rpt.File{FullPath: "/p/" + dir + "/" + name + "_test.go", ShortPath: dir + "/" + name + "_test.go", Hash: dir + name + "t"},
	}
}

type baselineReporter struct {
	*domainmocks.MockReporter
	checks []domain.BaselineCheck
	score  domain.MutationScore
}

func (r *baselineReporter) DisplayMutationScore(_ context.Context, score domain.MutationScore) {
	r.score = score
}

func (r *baselineReporter) DisplayBaselineCheck(check domain.BaselineCheck) {
	r.checks = append(r.checks, check)
}

// runChecked runs a workflow over mutations with ws as every worker's
// workspace and returns its error, saved report paths and baseline events.
func runChecked(t *testing.T, ctx context.Context, ws domain.Workspace, mutations []m.Mutation, args domain.TestArgs, opts ...domain.WorkflowOption) (error, []string, []domain.BaselineCheck) {
	err, saved, reporter := runCheckedScored(t, ctx, ws, mutations, args, opts...)

	return err, saved, reporter.checks
}

// runCheckedScored is runChecked that returns the reporter, with the score.
func runCheckedScored(t *testing.T, ctx context.Context, ws domain.Workspace, mutations []m.Mutation, args domain.TestArgs, opts ...domain.WorkflowOption) (error, []string, *baselineReporter) {
	t.Helper()

	mockFSAdapter := domainmocks.NewMockSourceFSAdapter(t)
	mockReportStore := domainmocks.NewMockReportStore(t)
	mockReporter := new(domainmocks.MockReporter)
	mockOrchestrator := domainmocks.NewMockOrchestrator(t)
	mockMutagen := domainmocks.NewMockMutagen(t)

	var sources []rpt.Source

	for _, mutation := range mutations {
		if len(sources) == 0 || sources[len(sources)-1].Origin.FullPath != mutation.Source.Origin.FullPath {
			sources = append(sources, mutation.Source)
		}
	}

	mockReporter.EXPECT().StartTest(ctx).Return(nil)
	mockReporter.EXPECT().Wait(ctx).Return().Maybe()
	mockReporter.EXPECT().Close(ctx).Return()
	mockReporter.EXPECT().DisplayConcurrencyInfo(ctx, mock.Anything, mock.Anything, mock.Anything).Return()
	mockReporter.EXPECT().DisplayUpcomingTestsInfo(ctx, mock.Anything).Return()
	mockReporter.EXPECT().DisplayStartingTestInfo(ctx, mock.Anything, mock.Anything).Return().Maybe()
	mockReporter.EXPECT().DisplayCompletedTestInfo(ctx, mock.Anything, mock.Anything).Return().Maybe()
	mockFSAdapter.EXPECT().Stream(ctx, mock.Anything).Return(streamSources(sources))
	mockMutagen.EXPECT().
		StreamMutations(ctx, mock.Anything, mock.Anything, typeArgs(domain.DefaultMutations)...).
		RunAndReturn(func(_ context.Context, source rpt.Source, fn func(m.Mutation) error, _ ...mgen.Type) error {
			for _, mutation := range mutations {
				if mutation.Source.Origin.FullPath == source.Origin.FullPath {
					if err := fn(mutation); err != nil {
						return err
					}
				}
			}

			return nil
		})
	mockOrchestrator.EXPECT().NewWorkspace(mock.Anything).Return(ws)

	var saved []string

	// An interrupted run saves and scores on a context without the
	// cancellation, so these take any context.
	mockReportStore.EXPECT().CleanReports(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	mockReportStore.EXPECT().SaveReports(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _ m.Path, reports pkg.FileSpill[m.Report]) error {
			return reports.Range(func(_ uint64, report m.Report) error {
				saved = append(saved, report.Source.Origin.ShortPath)
				return nil
			})
		}).Maybe()
	mockReportStore.EXPECT().RegenerateIndex(mock.Anything, mock.Anything).Return(nil).Maybe()
	mockReportStore.EXPECT().SavePartial(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	reporter := &baselineReporter{MockReporter: mockReporter}
	wf := domain.NewWorkflow(mockFSAdapter, mockReportStore, reporter, mockOrchestrator, mockMutagen, opts...)

	args.Paths = []m.Path{"./..."}
	args.Reports = "reports"
	if args.Threads == 0 {
		args.Threads = 1
	}
	args.TotalShardCount = 1

	err := wf.Test(ctx, args)

	return err, saved, reporter
}

func killedResult(mutation m.Mutation) m.Result {
	return m.Result{mutation.Type: {{MutationID: mutation.ID, Status: rpt.Killed}}}
}

func TestWorkflow_TestIsolatesOverlayTestsByPackage(t *testing.T) {
	for _, tt := range []struct {
		name        string
		mode        domain.WorkspaceMode
		secondDir   string
		wantRunning int
		cancel      bool
	}{
		{"default overlay in the same package", "", "a", 1, false},
		{"overlay in the same package", domain.WorkspaceOverlay, "a", 1, false},
		{"overlay in different packages", domain.WorkspaceOverlay, "b", 2, false},
		{"deep copy in the same package", domain.WorkspaceDeepCopy, "a", 2, false},
		{"canceled while waiting for the same package", domain.WorkspaceOverlay, "a", 1, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mutations := []m.Mutation{
				{ID: "first", Source: checkSource("a", "first"), Type: mgen.Comparison},
				{ID: "second", Source: checkSource(tt.secondDir, "second"), Type: mgen.Comparison},
			}
			started := make(chan struct{}, len(mutations))
			release := make(chan struct{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			wantRuns := len(mutations)
			if tt.cancel {
				wantRuns = tt.wantRunning
			}

			ws := new(domainmocks.MockWorkspace)
			ws.EXPECT().Close(mock.Anything).Return()
			ws.EXPECT().Run(mock.Anything, mock.Anything).
				RunAndReturn(func(_ context.Context, mutation m.Mutation) (m.Result, error) {
					started <- struct{}{}
					<-release

					return killedResult(mutation), nil
				}).Times(wantRuns)

			done := make(chan error, 1)
			go func() {
				err, _, _ := runChecked(t, ctx, ws, mutations, domain.TestArgs{
					Threads: 2, Workspace: tt.mode,
				})
				done <- err
			}()

			assert.Eventually(t, func() bool { return len(started) >= tt.wantRunning }, 2*time.Second, time.Millisecond)
			if tt.wantRunning == 1 {
				assert.Never(t, func() bool { return len(started) > 1 }, 100*time.Millisecond, time.Millisecond)
			}

			if tt.cancel {
				cancel()
			}

			close(release)
			if tt.cancel {
				require.ErrorIs(t, <-done, context.Canceled)
			} else {
				require.NoError(t, <-done)
			}

			ws.AssertExpectations(t)
		})
	}
}

// A package whose tests fail without any mutation would score every mutant as
// killed. Its mutants are not tested or saved, the other packages still are,
// and the run ends with ExitTestsFail. Each package is checked once.
func TestWorkflow_Test_SkipsPackagesWhoseTestsFail(t *testing.T) {
	ctx := context.Background()
	broken, flaky, healthy := checkSource("broken", "max"), checkSource("flaky", "net"), checkSource("ok", "min")
	mutations := []m.Mutation{
		{ID: "b-1", Source: broken, Type: mgen.Comparison},
		{ID: "b-2", Source: broken, Type: mgen.Comparison},
		{ID: "f-1", Source: flaky, Type: mgen.Comparison},
		{ID: "o-1", Source: healthy, Type: mgen.Comparison},
	}

	ws := newCheckingWorkspace(t)
	ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutations[0]).Return(&domain.FailingTestsError{
		Package: "./broken",
		Output:  "=== RUN   TestMax\n    max_test.go:5: this test always fails\n--- FAIL: TestMax (0.00s)\nFAIL\n",
	}).Once()
	ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutations[2]).
		Return(&domain.FailingTestsError{
			Package: "./flaky", TimedOut: true, Output: "=== RUN   TestNet\n=== RUN   TestNet/connect\n",
		}).Once()
	ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutations[3]).Return(nil).Once()
	ws.MockWorkspace.EXPECT().Run(mock.Anything, mutations[3]).Return(killedResult(mutations[3]), nil).Once()

	err, saved, checks := runChecked(t, ctx, ws, mutations, domain.TestArgs{MutationTimeout: 2 * time.Minute})

	var coded *m.CodedError
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, m.ExitTestsFail, coded.Code)
	assert.Equal(t, `tests fail without any mutation in 2 packages, so 3 mutants were not tested:

tests of ./broken fail without any mutation (2 mutants)
    === RUN   TestMax
        max_test.go:5: this test always fails
    --- FAIL: TestMax (0.00s)
    FAIL

tests of ./flaky don't finish within the mutation timeout without any mutation (1 mutant)
    === RUN   TestNet
    === RUN   TestNet/connect

Raise run.mutation_timeout, or speed these tests up, then run gooze again.
Fix these tests (go test should pass), then run gooze again.`, err.Error())
	assert.Equal(t, []string{"ok/min.go"}, saved)
	require.Len(t, checks, 6, "each package should report one start and one finish")
	assert.True(t, checks[1].Done)
	assert.False(t, checks[1].TimedOut, "a failing test did not time out")
	start := checks[2]
	assert.Equal(t, "./flaky", start.Package)
	assert.False(t, start.Started.IsZero())
	assert.Equal(t, 2*time.Minute, start.Timeout)
	assert.False(t, start.Done)
	start.Done, start.TimedOut = true, true
	assert.Equal(t, start, checks[3])
}

// The check runs under the mutation timeout, when one is set.
func TestWorkflow_Test_ChecksTestsUnderTheMutationTimeout(t *testing.T) {
	for name, tc := range map[string]struct {
		timeout  time.Duration
		deadline bool
	}{
		"1ns":      {timeout: 1, deadline: true},
		"none":     {timeout: 0},
		"negative": {timeout: -1},
	} {
		t.Run(name, func(t *testing.T) {
			mutation := m.Mutation{ID: "o-1", Source: checkSource("ok", "min"), Type: mgen.Comparison}

			ws := newCheckingWorkspace(t)
			ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).
				RunAndReturn(func(ctx context.Context, _ m.Mutation) error {
					_, ok := ctx.Deadline()
					assert.Equal(t, tc.deadline, ok)

					return nil
				}).Once()
			ws.MockWorkspace.EXPECT().Run(mock.Anything, mutation).Return(killedResult(mutation), nil).Once()

			err, _, _ := runChecked(t, context.Background(), ws, []m.Mutation{mutation}, domain.TestArgs{MutationTimeout: tc.timeout})
			require.NoError(t, err)
		})
	}
}

// A source without tests, or a workspace that can't check tests, goes
// straight to Run.
func TestWorkflow_Test_ChecksOnlySourcesWithTests(t *testing.T) {
	untested := checkSource("ok", "min")
	untested.Test = nil
	mutation := m.Mutation{ID: "o-1", Source: untested, Type: mgen.Comparison}

	ws := newCheckingWorkspace(t)
	ws.MockWorkspace.EXPECT().Run(mock.Anything, mutation).Return(killedResult(mutation), nil).Once()

	err, _, _ := runChecked(t, context.Background(), ws, []m.Mutation{mutation}, domain.TestArgs{})
	require.NoError(t, err)

	plain := new(domainmocks.MockWorkspace)
	plain.EXPECT().Close(mock.Anything).Return().Maybe()
	defer plain.AssertExpectations(t)
	tested := m.Mutation{ID: "o-2", Source: checkSource("ok", "min"), Type: mgen.Comparison}
	plain.EXPECT().Run(mock.Anything, tested).Return(killedResult(tested), nil).Once()

	err, _, checks := runChecked(t, context.Background(), plain, []m.Mutation{tested}, domain.TestArgs{})
	require.NoError(t, err)
	assert.Empty(t, checks)
}

// A check cut short by the run ending isn't a failing package: the mutant
// goes on to Run, which reports the cancellation.
func TestWorkflow_Test_CanceledCheckIsNotAFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mutation := m.Mutation{ID: "o-1", Source: checkSource("ok", "min"), Type: mgen.Comparison}

	ws := newCheckingWorkspace(t)
	ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).
		RunAndReturn(func(context.Context, m.Mutation) error {
			cancel()
			return &domain.FailingTestsError{Package: "./ok", TimedOut: true}
		}).Once()
	ws.MockWorkspace.EXPECT().Run(mock.Anything, mutation).
		Return(m.Result{mutation.Type: {{MutationID: mutation.ID, Status: rpt.Timeout}}}, nil).Once()

	err, _, checks := runChecked(t, ctx, ws, []m.Mutation{mutation}, domain.TestArgs{})

	var failing *domain.FailingTestsError
	assert.NotErrorAs(t, err, &failing)
	assert.ErrorIs(t, err, context.Canceled, "the run ends as an interrupted one")
	require.Len(t, checks, 2)
	assert.True(t, checks[1].Done)
	assert.False(t, checks[1].TimedOut)
}

// Failing tests outrank a breached threshold: the score leaves out the
// packages whose mutants weren't tested.
func TestWorkflow_Test_FailingTestsOutrankAThreshold(t *testing.T) {
	broken, healthy := checkSource("broken", "max"), checkSource("ok", "min")
	mutations := []m.Mutation{
		{ID: "b-1", Source: broken, Type: mgen.Comparison},
		{ID: "o-1", Source: healthy, Type: mgen.Comparison},
	}

	ws := newCheckingWorkspace(t)
	ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutations[0]).
		Return(&domain.FailingTestsError{Package: "./broken"}).Once()
	ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutations[1]).Return(nil).Once()
	ws.MockWorkspace.EXPECT().Run(mock.Anything, mutations[1]).
		Return(m.Result{mutations[1].Type: {{MutationID: mutations[1].ID, Status: rpt.Survived}}}, nil).Once()

	err, _, _ := runChecked(t, context.Background(), ws, mutations, domain.TestArgs{Thresholds: domain.Thresholds{Total: 100}})

	var coded *m.CodedError
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, m.ExitTestsFail, coded.Code)
}

// skipRecorder is a domain.TestCommand that records the tests it is told to
// skip.
type skipRecorder struct{ skipped map[string][]string }

func (r *skipRecorder) SetTestFlags([]string) {}
func (r *skipRecorder) SetMemoryLimit(int64)  {}
func (r *skipRecorder) SetDiskLimit(int64)    {}
func (r *skipRecorder) SkipTests(pkg string, tests []string) {
	r.skipped[pkg] = tests
}

func TestWorkflow_Test_FlakyBaseline(t *testing.T) {
	ctx := context.Background()
	mutation := m.Mutation{ID: "f-1", Source: checkSource("flaky", "max"), Type: mgen.Comparison}
	flaky := &domain.FailingTestsError{Package: "./flaky", Output: "--- FAIL: TestNet (0.00s)\nFAIL\n"}

	t.Run("fail", func(t *testing.T) {
		ws := newCheckingWorkspace(t)
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(nil).Once()
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(flaky).Once()
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(nil).Once()

		err, saved, _ := runChecked(t, ctx, ws, []m.Mutation{mutation}, domain.TestArgs{BaselineRuns: 3})

		var coded *m.CodedError
		require.ErrorAs(t, err, &coded)
		assert.Equal(t, m.ExitTestsFail, coded.Code)
		assert.Contains(t, err.Error(), "tests of ./flaky fail in 1 of 3 runs without any mutation (1 mutant)")
		assert.Empty(t, saved)
	})

	t.Run("skip", func(t *testing.T) {
		ws := newCheckingWorkspace(t)
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(flaky).Once()
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(nil).Twice()
		ws.MockWorkspace.EXPECT().Run(mock.Anything, mutation).Return(killedResult(mutation), nil).Once()

		skips := &skipRecorder{skipped: map[string][]string{}}
		err, saved, reporter := runCheckedScored(t, ctx, ws, []m.Mutation{mutation},
			domain.TestArgs{BaselineRuns: 3, Flaky: domain.FlakySkip}, domain.WithTestFlags(skips))

		require.NoError(t, err)
		assert.Equal(t, []string{"flaky/max.go"}, saved)
		assert.Equal(t, map[string][]string{"./flaky": {"TestNet"}}, skips.skipped)
		assert.Equal(t, []domain.FlakyTests{{Package: "./flaky", Tests: []string{"TestNet"}, Failed: 1, Runs: 3}}, reporter.score.Flaky)
	})

	t.Run("fail keeps the tests, with a test command too", func(t *testing.T) {
		ws := newCheckingWorkspace(t)
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(flaky).Once()
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(nil).Once()

		skips := &skipRecorder{skipped: map[string][]string{}}
		err, _, _ := runChecked(t, ctx, ws, []m.Mutation{mutation}, domain.TestArgs{BaselineRuns: 2, Flaky: domain.FlakyFail}, domain.WithTestFlags(skips))

		require.Error(t, err)
		assert.Empty(t, skips.skipped)
	})

	t.Run("skip without a test name fails", func(t *testing.T) {
		panicking := &domain.FailingTestsError{Package: "./flaky", Output: "panic: boom\nFAIL\n"}
		ws := newCheckingWorkspace(t)
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(panicking).Once()
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(nil).Once()

		skips := &skipRecorder{skipped: map[string][]string{}}
		err, _, _ := runChecked(t, ctx, ws, []m.Mutation{mutation}, domain.TestArgs{BaselineRuns: 2, Flaky: domain.FlakySkip}, domain.WithTestFlags(skips))

		require.ErrorContains(t, err, "fail in 1 of 2 runs")
		assert.Empty(t, skips.skipped)
	})

	t.Run("skip with a steady baseline skips nothing", func(t *testing.T) {
		ws := newCheckingWorkspace(t)
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(nil).Twice()
		ws.MockWorkspace.EXPECT().Run(mock.Anything, mutation).Return(killedResult(mutation), nil).Once()

		skips := &skipRecorder{skipped: map[string][]string{}}
		err, _, _ := runChecked(t, ctx, ws, []m.Mutation{mutation}, domain.TestArgs{BaselineRuns: 2, Flaky: domain.FlakySkip}, domain.WithTestFlags(skips))

		require.NoError(t, err)
		assert.Empty(t, skips.skipped)
	})

	t.Run("one run by default", func(t *testing.T) {
		ws := newCheckingWorkspace(t)
		ws.MockTestChecker.EXPECT().CheckTests(mock.Anything, mutation).Return(nil).Once()
		ws.MockWorkspace.EXPECT().Run(mock.Anything, mutation).Return(killedResult(mutation), nil).Once()

		err, _, _ := runChecked(t, ctx, ws, []m.Mutation{mutation}, domain.TestArgs{})
		require.NoError(t, err)
	})
}
