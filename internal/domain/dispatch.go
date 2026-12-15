package domain

import (
	"context"
	"fmt"
	"sync"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
)

// maxActivePackages caps how many packages are buffered concurrently during
// interleaved dispatch, bounding both open spill files and /tmp schemata
// binaries.
const maxActivePackages = 32

// pkgDispatchState tracks the dispatch lifecycle of one package during
// interleaved multi-package runs:
//
//	pkgUnseen ──(scout sent)──► pkgPreparing ──(setup done)──► pkgReady ──(drained)──► pkgDrained
type pkgDispatchState int

const (
	pkgUnseen    pkgDispatchState = iota // not yet seen; first mutant dispatches as scout
	pkgPreparing                         // scout running setup; later mutants buffer on disk
	pkgReady                             // setup complete; queued in ready channel to drain
	pkgDrained                           // drained; any later non-contiguous mutants dispatch directly
)

// packageStates synchronizes pkgDispatchState transitions between the
// dispatcher and worker goroutines.
type packageStates struct {
	mu     sync.Mutex
	states map[string]pkgDispatchState
	ready  chan string
}

func newPackageStates() *packageStates {
	return &packageStates{
		states: map[string]pkgDispatchState{},
		ready:  make(chan string, maxActivePackages),
	}
}

func (s *packageStates) state(dir string) pkgDispatchState {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.states[dir]
}

func (s *packageStates) transition(dir string, from, to pkgDispatchState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	ok := s.states[dir] == from
	if ok {
		s.states[dir] = to
	}

	return ok
}

// markReady transitions dir from pkgPreparing to pkgReady after its one-time
// package setup completes and notifies the dispatcher in completion order.
func (s *packageStates) markReady(dir string) {
	if s != nil && s.transition(dir, pkgPreparing, pkgReady) {
		s.ready <- dir
	}
}

type pkgDispatcher struct {
	watch     *failFastWatch
	queues    []chan m.Mutation
	states    *packageStates
	maxActive int
	active    int
	pending   map[string]pkg.FileSpill[m.Mutation]
}

func newPkgDispatcher(watch *failFastWatch, queues []chan m.Mutation, states *packageStates) *pkgDispatcher {
	return &pkgDispatcher{
		watch:     watch,
		queues:    queues,
		states:    states,
		maxActive: min(len(queues), maxActivePackages),
		pending:   map[string]pkg.FileSpill[m.Mutation]{},
	}
}

func (d *pkgDispatcher) push(ctx context.Context, mut m.Mutation) error {
	dir := packageDir(mut)

	switch d.states.state(dir) {
	case pkgDrained:
		return dispatch(ctx, d.queues, mut)
	case pkgPreparing, pkgReady:
		return d.buffer(dir, mut)
	case pkgUnseen:
		if d.active >= d.maxActive {
			if err := d.drainOne(ctx); err != nil {
				return err
			}
		}

		d.active++
		d.states.transition(dir, pkgUnseen, pkgPreparing)

		return dispatch(ctx, d.queues, mut)
	default:
		return nil
	}
}

func (d *pkgDispatcher) buffer(dir string, mut m.Mutation) error {
	spill := d.pending[dir]
	if spill == nil {
		var err error

		spill, err = pkg.NewFileSpill[m.Mutation]()
		if err != nil {
			return fmt.Errorf("create package mutations spill: %w", err)
		}

		d.pending[dir] = spill
	}

	return spill.Append(mut)
}

func (d *pkgDispatcher) drain(ctx context.Context) error {
	for d.active > 0 {
		if err := d.drainOne(ctx); err != nil {
			return err
		}
	}

	return nil
}

func (d *pkgDispatcher) drainOne(ctx context.Context) error {
	var dir string

	select {
	case dir = <-d.states.ready:
	case <-ctx.Done():
		return ctx.Err()
	}

	d.active--
	d.states.transition(dir, pkgReady, pkgDrained)

	spill := d.pending[dir]
	delete(d.pending, dir)

	if spill == nil {
		return nil
	}

	defer closeSpill("package mutations", spill)

	return spill.Range(func(_ uint64, mut m.Mutation) error {
		if d.watch.skips(mut.Source.Key()) {
			return nil
		}

		return dispatch(ctx, d.queues, mut)
	})
}

func (d *pkgDispatcher) closeActive() {
	for _, spill := range d.pending {
		closeSpill("package mutations", spill)
	}

	clear(d.pending)
}
