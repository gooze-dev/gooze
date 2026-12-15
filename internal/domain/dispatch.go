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

// pkgDispatchState tracks one package's dispatch lifecycle:
//
//	pkgUnseen ──(scout sent)──► pkgPreparing ──(setup done)──► pkgReady ──(drained)──► pkgDrained
type pkgDispatchState int

const (
	pkgUnseen    pkgDispatchState = iota // first mutant dispatches as scout
	pkgPreparing                         // scout running setup; later mutants buffer on disk
	pkgReady                             // setup complete; queued in ready channel to drain
	pkgDrained                           // drained; later non-contiguous mutants dispatch directly
)

// pkgDispatcher interleaves packages across worker queues (up to
// min(len(queues), maxActivePackages) active at once) so workers compile and
// check distinct packages in parallel instead of stalling behind one package.
type pkgDispatcher struct {
	watch     *failFastWatch
	queues    []chan m.Mutation
	maxActive int
	active    int
	pending   map[string]pkg.FileSpill[m.Mutation]

	mu     sync.Mutex
	states map[string]pkgDispatchState
	ready  chan string
}

func newPkgDispatcher(watch *failFastWatch, queues []chan m.Mutation) *pkgDispatcher {
	return &pkgDispatcher{
		watch:     watch,
		queues:    queues,
		maxActive: min(len(queues), maxActivePackages),
		pending:   map[string]pkg.FileSpill[m.Mutation]{},
		states:    map[string]pkgDispatchState{},
		ready:     make(chan string, maxActivePackages),
	}
}

// markReady transitions dir from pkgPreparing to pkgReady after its one-time
// package setup completes and notifies the dispatcher in completion order.
func (d *pkgDispatcher) markReady(dir string) {
	if d == nil {
		return
	}

	d.mu.Lock()

	switch d.states[dir] {
	case pkgPreparing:
		d.states[dir] = pkgReady
		d.ready <- dir
	case pkgUnseen, pkgReady, pkgDrained:
	}

	d.mu.Unlock()
}

func (d *pkgDispatcher) state(dir string) pkgDispatchState {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.states[dir]
}

func (d *pkgDispatcher) push(ctx context.Context, mut m.Mutation) error {
	dir := packageDir(mut)

	switch d.state(dir) {
	case pkgDrained:
		return dispatch(ctx, d.queues, mut)
	case pkgPreparing, pkgReady:
		return d.buffer(dir, mut)
	case pkgUnseen:
		// Equivalent: active never exceeds maxActive, so == is >=.
		if d.active == d.maxActive { //gooze:ignore comparison
			if err := d.drainOne(ctx); err != nil {
				return err
			}
		}

		d.active++

		d.mu.Lock()
		d.states[dir] = pkgPreparing
		d.mu.Unlock()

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
	for range d.active {
		if err := d.drainOne(ctx); err != nil {
			return err
		}
	}

	return nil
}

func (d *pkgDispatcher) drainOne(ctx context.Context) error {
	var dir string

	select {
	case dir = <-d.ready:
	case <-ctx.Done():
		return ctx.Err()
	}

	d.active--

	d.mu.Lock()
	d.states[dir] = pkgDrained
	d.mu.Unlock()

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
