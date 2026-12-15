package domain

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
)

func TestPackageStates(t *testing.T) {
	var nilStates *packageStates
	nilStates.markReady("/repo/a")

	s := newPackageStates()
	assert.Equal(t, pkgUnseen, s.state("/repo/a"))
	s.markReady("/repo/a")
	assert.False(t, s.transition("/repo/a", pkgReady, pkgDrained))

	assert.True(t, s.transition("/repo/a", pkgUnseen, pkgPreparing))
	s.markReady("/repo/a")
	s.markReady("/repo/a") // idempotent
	assert.False(t, s.transition("/repo/a", pkgUnseen, pkgPreparing))
	assert.Equal(t, pkgReady, s.state("/repo/a"))
	assert.Equal(t, "/repo/a", <-s.ready)

	assert.True(t, s.transition("/repo/a", pkgReady, pkgDrained))
	s.markReady("/repo/a")
	assert.Equal(t, pkgDrained, s.state("/repo/a"))
}

func dispatchMut(pkgName, file, id string) m.Mutation {
	return testMut(filepath.Join("/repo", pkgName), pkgName, id, file, "code-"+id)
}

func runDispatcher(t *testing.T, workers int, muts []m.Mutation, watch *failFastWatch, onMut func(context.Context, *packageStates, m.Mutation)) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	queues, states := makeQueues(workers), newPackageStates()
	d := newPkgDispatcher(watch, queues, states)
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
					onMut(ctx, states, mut)
				}
				states.markReady(packageDir(mut))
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

func TestPkgDispatcher_FastSwarmWindowedAndCancel(t *testing.T) {
	// slow blocks in setup until all 4 mutants of fast finish across idle workers.
	slowDir := filepath.Join("/repo", "slow")
	var fastDone atomic.Int32
	fastAllDone := make(chan struct{})
	seen := runDispatcher(t, 4, []m.Mutation{
		dispatchMut("slow", "s.go", "s1"), dispatchMut("slow", "s.go", "s2"),
		dispatchMut("fast", "f.go", "f1"), dispatchMut("fast", "f.go", "f2"),
		dispatchMut("fast", "f.go", "f3"), dispatchMut("fast", "f.go", "f4"),
	}, nil, func(ctx context.Context, states *packageStates, mut m.Mutation) {
		dir := packageDir(mut)
		if dir == slowDir && states.state(dir) == pkgPreparing {
			select {
			case <-fastAllDone:
			case <-ctx.Done():
			}
		} else if dir != slowDir {
			states.markReady(dir)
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
	d := newPkgDispatcher(nil, queues, newPackageStates())
	defer d.closeActive()

	go func() { <-queues[0] }()
	require.NoError(t, d.push(ctx, dispatchMut("a", "a.go", "a1")))
	require.NoError(t, d.push(ctx, dispatchMut("a", "a.go", "a2")))
	cancel()
	assert.ErrorIs(t, d.drain(ctx), context.Canceled)
	closeQueues(queues)
}

func TestWorkflow_ParallelPackagesCompileOnceAndConcurrently(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	orig := func(p string) []byte { return []byte("package " + p + "\n\nfunc F(a, b int) int { return a + b }\n") }
	fs := newStubFS("/repo", map[string][]byte{"a/a.go": orig("a"), "b/b.go": orig("b"), "c/c.go": orig("c")})

	var (
		muts    []m.Mutation
		arrived atomic.Int32
		allIn   = make(chan struct{})
	)
	runner := &fakeSchemataRunner{
		runResults: map[string]fakeRun{},
		onCompile: func(ctx context.Context) {
			if arrived.Add(1) == 3 {
				close(allIn)
			}
			select {
			case <-allIn:
			case <-ctx.Done():
			}
		},
	}
	for _, p := range []string{"a", "b", "c"} {
		dir, src := filepath.Join("/repo", p), orig(p)
		muts = append(muts,
			testMut(dir, p, p+"1", p+".go", subPlus(src, "-")),
			testMut(dir, p, p+"2", p+".go", subPlus(src, "*")),
		)
		runner.runResults[p+"1"] = fakeRun{out: "--- FAIL: TestF (0.00s)\n", err: errors.New("exit 1")}
		runner.runResults[p+"2"] = fakeRun{out: "PASS\n"}
	}

	spill, err := pkg.FromSlice(muts)
	require.NoError(t, err)
	defer spill.Close()

	orch := NewOrchestrator(fs, runner)
	schemata := newSchemataCache(ctx, WorkspaceOverlay, fs, orch, spill, nil)
	require.NotNil(t, schemata)
	defer schemata.Close()

	checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay)
	wf := &workflow{orchestrator: orch, progress: startReporter{}}
	reports, _, err := wf.testReports(ctx, spill, nil, Selection{}, 3, mutantLimits{timeout: 5 * time.Second}, WorkspaceOverlay, nil, checks, schemata)
	require.NoError(t, err)
	defer reports.Close()

	assert.Equal(t, 3, runner.compileCalls, "each package compiles once")
	assert.Equal(t, 3, runner.closeCalls, "every compiled binary is evicted")
	assert.Equal(t, uint64(6), reports.Len())
}
