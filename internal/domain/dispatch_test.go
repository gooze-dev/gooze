package domain

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func dispatchMut(pkgName, file, id string) m.Mutation {
	return testMut(filepath.Join("/repo", pkgName), pkgName, id, file, "code-"+id)
}

func runDispatcher(t *testing.T, workers int, muts []m.Mutation, watch *failFastWatch, onMut func(context.Context, *pkgDispatcher, m.Mutation)) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	queues := makeQueues(workers)
	d := newPkgDispatcher(watch, queues)
	defer d.closeActive()

	var (
		mu   sync.Mutex
		seen []string
		wg   sync.WaitGroup
	)
	for _, q := range queues {
		wg.Add(1)
		go func(q <-chan m.Mutation) {
			defer wg.Done()
			for mut := range q {
				if onMut != nil {
					onMut(ctx, d, mut)
				}
				d.markReady(packageDir(mut))
				mu.Lock()
				seen = append(seen, mut.ID)
				mu.Unlock()
			}
		}(q)
	}

	for _, mut := range muts {
		require.NoError(t, d.push(ctx, mut))
	}
	require.NoError(t, d.drain(ctx))
	closeQueues(queues)
	wg.Wait()

	return seen
}

func TestPkgDispatcher(t *testing.T) {
	// Nil-safe markReady and idempotence on unseen/ready/drained states.
	var nilDisp *pkgDispatcher
	nilDisp.markReady("/repo/a")

	// slow blocks in setup until all 4 mutants of fast finish across idle workers.
	slowDir := filepath.Join("/repo", "slow")
	var fastDone atomic.Int32
	fastAllDone := make(chan struct{})
	seen := runDispatcher(t, 4, []m.Mutation{
		dispatchMut("slow", "s.go", "s1"), dispatchMut("slow", "s.go", "s2"),
		dispatchMut("fast", "f.go", "f1"), dispatchMut("fast", "f.go", "f2"),
		dispatchMut("fast", "f.go", "f3"), dispatchMut("fast", "f.go", "f4"),
	}, nil, func(ctx context.Context, d *pkgDispatcher, mut m.Mutation) {
		dir := packageDir(mut)
		if dir == slowDir && d.state(dir) == pkgPreparing {
			select {
			case <-fastAllDone:
			case <-ctx.Done():
			}
		} else if dir != slowDir {
			d.markReady(dir)
			if fastDone.Add(1) == 4 {
				close(fastAllDone)
			}
		}
	})
	assert.ElementsMatch(t, []string{"s1", "s2", "f1", "f2", "f3", "f4"}, seen)

	// Window cap (2), single-mutant pkg (p2), fail-fast skip in drain, and late pkgDrained mutant.
	skipMut := dispatchMut("p1", "skip.go", "skip1")
	watch := newFailFastWatch(FailFastFile, Thresholds{File: 90}, false, func(error) {})
	watch.skipped[skipMut.Source.Key()] = true

	seen = runDispatcher(t, 2, []m.Mutation{
		dispatchMut("p1", "a.go", "p1-1"), skipMut, dispatchMut("p1", "a.go", "p1-2"),
		dispatchMut("p2", "b.go", "p2-1"), dispatchMut("p1", "z.go", "p1-3"),
		dispatchMut("p3", "c.go", "p3-1"), dispatchMut("p3", "c.go", "p3-2"),
		dispatchMut("p4", "d.go", "p4-1"), dispatchMut("p1", "late.go", "p1-4"),
	}, watch, nil)
	assert.ElementsMatch(t, []string{"p1-1", "p1-2", "p1-3", "p1-4", "p2-1", "p3-1", "p3-2", "p4-1"}, seen)

	// Cancel while waiting for ready cleans up buffered spills.
	ctx, cancel := context.WithCancel(context.Background())
	queues := makeQueues(2)
	d := newPkgDispatcher(nil, queues)
	defer d.closeActive()

	d.markReady("/repo/unseen")
	assert.Equal(t, pkgUnseen, d.state("/repo/unseen"))
	go func() { <-queues[0] }()
	require.NoError(t, d.push(ctx, dispatchMut("a", "a.go", "a1")))
	require.NoError(t, d.push(ctx, dispatchMut("a", "a.go", "a2")))
	cancel()
	assert.ErrorIs(t, d.drain(ctx), context.Canceled)
	closeQueues(queues)
}

type barrierOrchestrator struct {
	Orchestrator
	arrived atomic.Int32
	allIn   chan struct{}
}

func (o *barrierOrchestrator) NewWorkspace(WorkspaceMode) Workspace { return o }
func (*barrierOrchestrator) Close(context.Context)                  {}
func (*barrierOrchestrator) Run(_ context.Context, mut m.Mutation) (m.Result, error) {
	return resultForStatus(mut, rpt.Killed), nil
}

func (o *barrierOrchestrator) CheckTests(ctx context.Context, _ m.Mutation) error {
	if o.arrived.Add(1) == 3 {
		close(o.allIn)
	}
	select {
	case <-o.allIn:
	case <-ctx.Done():
	}
	return nil
}

func TestWorkflow_ParallelPackagesCheckConcurrently(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	spill, err := pkg.FromSlice([]m.Mutation{
		dispatchMut("a", "a.go", "a1"), dispatchMut("a", "a.go", "a2"),
		dispatchMut("b", "b.go", "b1"), dispatchMut("b", "b.go", "b2"),
		dispatchMut("c", "c.go", "c1"), dispatchMut("c", "c.go", "c2"),
	})
	require.NoError(t, err)
	defer spill.Close()

	orch := &barrierOrchestrator{allIn: make(chan struct{})}
	checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay)
	wf := &workflow{orchestrator: orch, progress: startReporter{}}
	reports, _, err := wf.testReports(ctx, spill, nil, Selection{}, 3, mutantLimits{timeout: 5 * time.Second}, WorkspaceOverlay, nil, checks, nil)
	require.NoError(t, err)
	defer reports.Close()

	assert.Equal(t, int32(3), orch.arrived.Load())
	assert.Equal(t, uint64(6), reports.Len())
}

func TestConsumeMutations_SkippedScoutMarksReady(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	m1, m2 := dispatchMut("p", "a.go", "m1"), dispatchMut("p", "b.go", "m2")
	watch := newFailFastWatch(FailFastFile, Thresholds{File: 90}, false, func(error) {})
	q := make(chan m.Mutation, 1)
	d := newPkgDispatcher(watch, []chan m.Mutation{q})
	defer d.closeActive()

	require.NoError(t, d.push(ctx, m1))
	require.NoError(t, d.push(ctx, m2))
	watch.skipped[m1.Source.Key()] = true

	results := make(chan mutationOutcome, 2)
	orch := &barrierOrchestrator{allIn: make(chan struct{})}
	close(orch.allIn)
	wf := &workflow{orchestrator: orch, progress: startReporter{}}
	checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay)

	done := make(chan error, 1)
	go func() {
		done <- wf.consumeMutations(ctx, q, 0, mutantLimits{timeout: 5 * time.Second}, WorkspaceOverlay, checks, nil, d, watch, results)()
	}()

	require.NoError(t, d.drain(ctx))
	close(q)
	require.NoError(t, <-done)

	out := <-results
	assert.Equal(t, "m2", out.mutation.ID)
	assert.Empty(t, results)
}
