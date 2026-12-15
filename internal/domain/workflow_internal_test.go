package domain

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

type failingCloseSpill struct {
	pkg.FileSpill[int]

	err error
}

func (s failingCloseSpill) Close() error { return s.err }

func TestCloseSpill_LogsOnlyAFailure(t *testing.T) {
	var logs bytes.Buffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	closeSpill[int]("ok", failingCloseSpill{})
	assert.Empty(t, logs.String())

	closeSpill[int]("broken", failingCloseSpill{err: errors.New("disk")})
	assert.Contains(t, logs.String(), "Failed to close spill")
	assert.Contains(t, logs.String(), "spill=broken")
}

func TestSourceFileExists(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.go")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	assert.False(t, sourceFileExists(rpt.Source{}), "no origin")
	assert.True(t, sourceFileExists(rpt.Source{Origin: &rpt.File{FullPath: file}}))
	assert.False(t, sourceFileExists(rpt.Source{Origin: &rpt.File{FullPath: file + ".missing"}}))
}

func TestShardSourcesInCheckout_OnlyProjectRelativeSourcesCount(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.go")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	reports, err := pkg.NewFileSpill[m.Report]()
	require.NoError(t, err)

	defer reports.Close()

	require.NoError(t, reports.Append(m.Report{Source: rpt.Source{Origin: &rpt.File{FullPath: file}}}))

	inCheckout, err := shardSourcesInCheckout(reports, func(rpt.Source) error { return nil })
	require.NoError(t, err)
	assert.False(t, inCheckout, "a source without a short path proves nothing about the checkout")

	t.Chdir(filepath.Dir(file))
	require.NoError(t, os.WriteFile("b", nil, 0o600))
	require.NoError(t, reports.Append(m.Report{Source: rpt.Source{Origin: &rpt.File{ShortPath: "b"}}}))

	inCheckout, err = shardSourcesInCheckout(reports, func(rpt.Source) error { return nil })
	require.NoError(t, err)
	assert.True(t, inCheckout)
}

func TestFileKey(t *testing.T) {
	key, path := fileKey(m.Mutation{})
	assert.Empty(t, key)
	assert.Empty(t, path)

	key, path = fileKey(m.Mutation{Source: rpt.Source{Origin: &rpt.File{ShortPath: "a.go", Hash: "h1"}}})
	assert.Equal(t, "h1", key)
	assert.Equal(t, "a.go", path)

	key, _ = fileKey(m.Mutation{Source: rpt.Source{Origin: &rpt.File{ShortPath: "a.go"}}})
	assert.Equal(t, "a.go", key, "without a hash the path is the key")
}

func TestEstimateTally_SortsByPathThenCount(t *testing.T) {
	tally := newEstimateTally(Selection{})
	source := func(path, hash string) m.Mutation {
		return m.Mutation{Source: rpt.Source{Origin: &rpt.File{ShortPath: path, Hash: hash}}}
	}

	tally.add(source("b.go", "h1"), false)
	tally.add(source("b.go", "h1"), false)
	tally.add(source("b.go", "h2"), false)
	tally.add(source("a.go", "h3"), false)

	var got []string
	for _, file := range tally.estimation().Files {
		got = append(got, file.Path+":"+string(rune('0'+file.Count)))
	}

	assert.Equal(t, []string{"a.go:1", "b.go:1", "b.go:2"}, got)
}

func TestGetMutationStatus(t *testing.T) {
	mutation := m.Mutation{ID: "a", Type: mgen.Arithmetic}

	assert.Equal(t, rpt.Error, getMutationStatus(nil, mutation))
	assert.Equal(t, rpt.Error, getMutationStatus(m.Result{mgen.Arithmetic: {{MutationID: "b", Status: rpt.Killed}}}, mutation))
	assert.Equal(t, rpt.Survived, getMutationStatus(m.Result{mgen.Arithmetic: {
		{MutationID: "z", Status: rpt.Killed},
		{MutationID: "a", Status: rpt.Survived},
	}}, mutation))
}

// waitingWorkspace kills a mutant after delay, unless its context ends first.
type waitingWorkspace struct{ delay time.Duration }

func (ws waitingWorkspace) Run(ctx context.Context, mutation m.Mutation) (m.Result, error) {
	status := rpt.Killed

	select {
	case <-ctx.Done():
		status = rpt.Timeout
	case <-time.After(ws.delay):
	}

	return m.Result{mutation.Type: {{MutationID: mutation.ID, Status: status}}}, nil
}

func (waitingWorkspace) Close(context.Context) {}

func TestRunWithin(t *testing.T) {
	mutation := m.Mutation{ID: "a", Type: mgen.Arithmetic}
	ws := waitingWorkspace{delay: 50 * time.Millisecond}

	for timeout, want := range map[time.Duration]rpt.TestStatus{
		0:           rpt.Killed,
		-time.Hour:  rpt.Killed,
		1:           rpt.Timeout,
		time.Minute: rpt.Killed,
	} {
		result, expired, err := runWithin(context.Background(), ws, mutation, timeout)
		require.NoError(t, err)
		assert.Equal(t, want, getMutationStatus(result, mutation), "timeout %s", timeout)
		assert.Equal(t, want == rpt.Timeout, expired, "timeout %s", timeout)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	_, expired, _ := runWithin(canceled, ws, mutation, time.Minute)
	assert.False(t, expired, "the run ended, not the mutant's deadline")
}

func TestDispatch(t *testing.T) {
	mutation := m.Mutation{ID: "a"}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	require.ErrorIs(t, dispatch(canceled, nil, mutation), errNoWorkers)

	queue := make(chan m.Mutation, 1)
	require.NoError(t, dispatch(context.Background(), []chan m.Mutation{queue}, mutation))
	assert.Equal(t, mutation, <-queue)

	require.ErrorIs(t, dispatch(canceled, []chan m.Mutation{make(chan m.Mutation)}, mutation), context.Canceled)
}

func TestMerge_NeedsAReportsDir(t *testing.T) {
	err := NewWorkflow(nil, nil, nil, nil, nil).Merge(context.Background(), MergeArgs{})
	require.EqualError(t, err, "reports directory path is required")
}

func TestWorkflow_Untested_ExactRetestsForeignResults(t *testing.T) {
	w := &workflow{}
	types := []mgen.Type{mgen.Comparison, mgen.Arithmetic}

	for name, tc := range map[string]struct {
		exact  bool
		tested []string
		want   bool
	}{
		"exact, same mutagens":     {true, []string{"arithmetic", "comparison"}, false},
		"exact, a foreign mutagen": {true, []string{"comparison", "arithmetic", "unary"}, true},
		"exact, one sorting first": {true, []string{"boolean", "comparison"}, true},
		"union keeps foreign ones": {false, []string{"comparison", "arithmetic", "unary"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, w.untested(t.Context(), MutationOptions{}, types, tc.exact)(rpt.Source{}, tc.tested))
		})
	}
}

// timingOutWorkspace times out its first timeouts runs, waiting for the
// deadline, then kills; with err it also fails every run, and with limit it
// reports a timeout at once, as a memory or disk limit does.
type timingOutWorkspace struct {
	timeouts int
	runs     int
	err      error
	limit    bool
}

func (w *timingOutWorkspace) Run(ctx context.Context, mutation m.Mutation) (m.Result, error) {
	w.runs++

	status := rpt.Killed
	if w.runs <= w.timeouts {
		status = rpt.Timeout

		if !w.limit {
			<-ctx.Done()
		}
	}

	return m.Result{mutation.Type: {{MutationID: mutation.ID, Status: status}}}, w.err
}

func (w *timingOutWorkspace) Close(context.Context) {}

func TestRunRetrying(t *testing.T) {
	mutation := m.Mutation{ID: "a", Type: mgen.Arithmetic}
	status := func(result m.Result) rpt.TestStatus { return result[mgen.Arithmetic][0].Status }

	for name, tc := range map[string]struct {
		timeouts, retries int
		want              rpt.TestStatus
		runs              int
	}{
		"no retries":           {timeouts: 1, retries: 0, want: rpt.Timeout, runs: 1},
		"a slow first run":     {timeouts: 1, retries: 1, want: rpt.Killed, runs: 2},
		"times out every time": {timeouts: 9, retries: 2, want: rpt.Timeout, runs: 3},
		"no timeout, no retry": {timeouts: 0, retries: 2, want: rpt.Killed, runs: 1},
	} {
		t.Run(name, func(t *testing.T) {
			ws := &timingOutWorkspace{timeouts: tc.timeouts}

			result, retried, err := runRetrying(context.Background(), ws, mutation, mutantLimits{timeout: 10 * time.Millisecond, retries: tc.retries})
			require.NoError(t, err)
			assert.Equal(t, tc.want, status(result))
			assert.Equal(t, tc.runs, ws.runs)

			if tc.runs > 1 {
				assert.GreaterOrEqual(t, retried, time.Duration(tc.runs-1)*10*time.Millisecond, "the timed-out attempts run again")
			} else {
				assert.Zero(t, retried)
			}
		})
	}
}

func TestRunRetrying_NoRetryAfterAnErrorALimitOrTheEnd(t *testing.T) {
	mutation := m.Mutation{ID: "a", Type: mgen.Arithmetic}
	limits := mutantLimits{timeout: 10 * time.Millisecond, retries: 3}

	failing := &timingOutWorkspace{timeouts: 9, err: errors.New("boom")}
	_, _, err := runRetrying(context.Background(), failing, mutation, limits)
	require.Error(t, err)
	assert.Equal(t, 1, failing.runs, "an error")

	limited := &timingOutWorkspace{timeouts: 9, limit: true}
	_, _, _ = runRetrying(context.Background(), limited, mutation, limits)
	assert.Equal(t, 1, limited.runs, "a memory or disk limit, which a retry hits again")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ended := &timingOutWorkspace{timeouts: 9}
	_, _, _ = runRetrying(ctx, ended, mutation, limits)
	assert.Equal(t, 1, ended.runs, "the run ended")
}

// deadlineWorkspace checks tests instantly and records the deadline of each
// mutant's run.
type deadlineWorkspace struct {
	deadline time.Time
}

func (w *deadlineWorkspace) Run(ctx context.Context, mutation m.Mutation) (m.Result, error) {
	w.deadline, _ = ctx.Deadline()

	return resultForStatus(mutation, rpt.Killed), nil
}

func (w *deadlineWorkspace) Close(context.Context) {}

// CheckTests takes a millisecond, which a coarse clock still measures.
func (w *deadlineWorkspace) CheckTests(context.Context, m.Mutation) error {
	time.Sleep(time.Millisecond)

	return nil
}

// startReporter shows nothing; the rest of Reporter is left nil.
type startReporter struct{ Reporter }

func (startReporter) DisplayStartingTestInfo(context.Context, m.Mutation, int) {}
func (startReporter) DisplayCompletedTestInfo(context.Context, m.Mutation, m.Result) {
}

func TestRunMutation_TimeoutDerivedFromThePackagesBaseline(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{FullPath: "/p/a.go", ShortPath: "a.go"}, Test: &rpt.File{FullPath: "/p/a_test.go"}}
	mutation := m.Mutation{ID: "a", Type: mgen.Arithmetic, Source: source}
	w := &workflow{progress: startReporter{}}

	for name, tc := range map[string]struct {
		factor int
		want   time.Duration
	}{
		"derived": {factor: 5, want: minDerivedTimeout},
		"off":     {factor: 0, want: time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			ws := &deadlineWorkspace{}
			checks := newTestChecks(baselinePolicy{runs: 1, timeoutFactor: tc.factor}, TestSelectionPackage, WorkspaceOverlay)

			started := time.Now()
			outcome := w.runMutation(context.Background(), (*schemataCache)(nil).wrap(ws), checks, nil, mutation, 0, mutantLimits{timeout: time.Hour})
			require.NoError(t, outcome.err)

			assert.WithinDuration(t, started.Add(tc.want), ws.deadline, 5*time.Second)
		})
	}
}
