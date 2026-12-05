package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	m "gooze.dev/pkg/gooze/internal/model"
)

// failingOutputLines is how many of the last lines of a failing package's
// go test output an error shows.
const failingOutputLines = 10

// TestChecker is a Workspace that can check a package's tests without any
// mutation. Both of gooze's workspaces are; a run checks each package once,
// before testing its mutants, with the workspace that tests them.
type TestChecker interface {
	// CheckTests runs the tests of mutation's package without any mutation,
	// in the same way Run tests a mutant. It returns a *FailingTestsError when
	// they fail, since a failing test can't tell a mutant from the original.
	CheckTests(ctx context.Context, mutation m.Mutation) error
}

// FailingTestsError reports a package whose tests fail without any mutation.
// Every mutant of it would count as killed, so none of them is tested.
type FailingTestsError struct {
	// Package is the package's directory, as go test names it.
	Package string
	// Output is what go test printed.
	Output string
	// TimedOut is set when the tests didn't finish within the mutation
	// timeout.
	TimedOut   bool
	OverMemory bool
	OverDisk   bool
	// Flaky is set when the tests failed in FailedRuns of Runs and passed
	// in the others.
	Flaky      bool
	FailedRuns int
	Runs       int
}

func (e *FailingTestsError) Error() string {
	if e.Flaky {
		return fmt.Sprintf("tests of %s fail in %d of %d runs without any mutation", e.Package, e.FailedRuns, e.Runs)
	}

	if e.OverMemory {
		return fmt.Sprintf("tests of %s use more memory than run.mutation_memory allows without any mutation", e.Package)
	}

	if e.OverDisk {
		return fmt.Sprintf("tests of %s write more temp files than run.mutation_disk allows without any mutation", e.Package)
	}

	if e.TimedOut {
		return fmt.Sprintf("tests of %s don't finish within the mutation timeout without any mutation", e.Package)
	}

	return fmt.Sprintf("tests of %s fail without any mutation", e.Package)
}

// testChecks shares each package's baseline result and overlay test lock
// between workers.
type testChecks struct {
	mu     sync.Mutex
	pkgs   map[string]*testCheck
	policy baselinePolicy
	// flaky are the packages whose flaky tests the run skips.
	flaky []FlakyTests
	// covering runs only the tests that cover a mutant's line, mapped once
	// per package in coverage.
	covering bool
	// uncovered maps, in a --diff run, which lines any test of a package
	// runs, with one coverage run of them all, and reports a mutant on
	// another line as not covered (run.diff_coverage).
	uncovered bool
	coverage  map[string]*packageCoverage
	// trustUncovered reports a mutant no mapped test runs as not covered; a
	// deep-copy workspace's tests may run it in a binary they build.
	trustUncovered bool
	// overlay serializes overlay tests within each package's directory.
	overlay bool
}

type packageCoverage struct {
	once     sync.Once
	coverage *TestCoverage
}

type testCheck struct {
	once sync.Once
	err  error
	// baseline is how long the package's tests took without a mutation, the
	// slowest of the baseline runs.
	baseline time.Duration
	overlay  sync.Mutex
}

func newTestChecks(policy baselinePolicy, selection TestSelection, workspace WorkspaceMode) *testChecks {
	overlay := workspace != WorkspaceDeepCopy

	return &testChecks{
		pkgs: map[string]*testCheck{}, policy: policy, coverage: map[string]*packageCoverage{},
		covering: selection == TestSelectionCovering, trustUncovered: overlay, overlay: overlay,
	}
}

// withDiffCoverage has checks report mutants on lines no test runs as not
// covered when on, unless they select covering tests, which do that anyway,
// or the workspace is a copy, whose tests may run a line in a binary they
// build.
func (c *testChecks) withDiffCoverage(on bool) *testChecks {
	c.uncovered = on && !c.covering && c.trustUncovered

	return c
}

// skipFlaky records flaky as skipped.
func (c *testChecks) skipFlaky(flaky FlakyTests) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.flaky = append(c.flaky, flaky)
}

// skipped returns the flaky tests the run skips, by package.
func (c *testChecks) skipped() []FlakyTests {
	c.mu.Lock()
	defer c.mu.Unlock()

	flaky := slices.Clone(c.flaky)
	slices.SortFunc(flaky, func(a, b FlakyTests) int { return strings.Compare(a.Package, b.Package) })

	return flaky
}

// check returns the error of run for the package in dir, calling run only for
// the first mutant of it; the others wait for that call. run also returns how
// long the tests took.
func (c *testChecks) check(dir string, run func() (time.Duration, error)) error {
	entry := c.entry(dir)
	entry.once.Do(func() { entry.baseline, entry.err = run() })

	return entry.err
}

// entry returns the check of the package in dir, a new one the first time.
func (c *testChecks) entry(dir string) *testCheck {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.pkgs[dir]
	if !ok {
		entry = &testCheck{}
		c.pkgs[dir] = entry
	}

	return entry
}

// lockOverlay serializes overlay tests within mutation's package directory and
// returns the unlock function, or nil when no lock is needed.
func (c *testChecks) lockOverlay(mutation m.Mutation) func() {
	if c.overlay && mutation.Source.Origin != nil && mutation.Source.Test != nil {
		check := c.entry(packageDir(mutation))
		check.overlay.Lock()

		return check.overlay.Unlock
	}

	return nil
}

// mutantTimeout returns the timeout of a mutant of the package in dir:
// derived from its baseline time, or limit when the package has none.
func (c *testChecks) mutantTimeout(dir string, limit time.Duration) time.Duration {
	c.mu.Lock()
	entry, ok := c.pkgs[dir]
	c.mu.Unlock()

	if !ok {
		return limit
	}

	// Waits for a check another worker still runs, so baseline is set.
	entry.once.Do(func() {})

	return derivedTimeout(entry.baseline, c.timeoutFactor(), limit)
}

// timeoutFactor is how many times its baseline time a mutant may take: the
// factor run.timeout_factor sets, times the workers that share the machine
// the baseline had alone.
func (c *testChecks) timeoutFactor() int {
	return c.policy.timeoutFactor * max(c.policy.parallel, 1)
}

// minDerivedTimeout is the shortest timeout derived from a baseline time, for
// what a baseline doesn't time: a busier machine, a slower test run.
const minDerivedTimeout = 30 * time.Second

// derivedTimeout returns factor times baseline, at least minDerivedTimeout
// and at most limit, or limit when factor or baseline is 0.
func derivedTimeout(baseline time.Duration, factor int, limit time.Duration) time.Duration {
	// Equivalent mutant: neither is ever negative, so == 0 is <= 0.
	if factor == 0 || baseline == 0 { //gooze:ignore comparison
		return limit
	}

	// Past limit, or overflowing, factor times baseline is limit.
	// Equivalent mutant: at limit exactly, the clamp below gives limit too.
	if baseline > limit/time.Duration(factor) { //gooze:ignore comparison
		return limit
	}

	return min(max(baseline*time.Duration(factor), minDerivedTimeout), limit)
}

// checkTests checks that the tests of mutation's package pass without any
// mutation, under the same timeout as a mutant. A check cut short by the run
// ending passes, so the mutant reports the cancellation as before.
func (w *workflow) checkTests(ctx context.Context, checks *testChecks, ws Workspace, mutation m.Mutation, timeout time.Duration) error {
	checker, ok := ws.(TestChecker)
	if !ok || mutation.Source.Test == nil || mutation.Source.Origin == nil {
		return nil
	}

	dir := packageDir(mutation)

	return checks.check(dir, func() (time.Duration, error) {
		progress := BaselineCheck{
			Directory: dir,
			Package:   packageOf(mutation.Source.Origin.ShortPath),
			Started:   time.Now(),
			Timeout:   timeout,
		}

		reporter, reportsProgress := w.progress.(BaselineReporter)
		if reportsProgress {
			reporter.DisplayBaselineCheck(progress)
		}

		baseline, err := w.runBaseline(ctx, checks, checker, mutation, progress.Package, timeout)
		logMutantTimeout(progress.Package, baseline, err, checks.timeoutFactor(), timeout)

		if reportsProgress {
			progress.Done = true

			var failing *FailingTestsError

			progress.TimedOut = errors.As(err, &failing) && failing.timedOut()
			reporter.DisplayBaselineCheck(progress)
		}

		return baseline, err
	})
}

// runBaseline runs the tests of mutation's package without any mutation as
// many times as the policy of checks says, each under timeout, and judges
// them (see baselineVerdict). With run.flaky: skip, flaky tests are skipped
// for the rest of the run and the package passes. A check cut short by the
// run ending passes.
func (w *workflow) runBaseline(ctx context.Context, checks *testChecks, checker TestChecker, mutation m.Mutation, pkg string, timeout time.Duration) (time.Duration, error) {
	errs := make([]error, 0, checks.policy.runs)

	var slowest time.Duration

	for range checks.policy.runs {
		started := time.Now()

		errs = append(errs, checkWithin(ctx, checker, mutation, timeout))
		if ctx.Err() != nil {
			// Equivalent mutant: the run is ending, so no mutant uses the time.
			//gooze:ignore numbers
			return 0, nil //nolint:nilerr // a check the run ending cut short passes; the mutant reports the cancellation.
		}

		slowest = max(slowest, time.Since(started))
	}

	flaky, err := baselineVerdict(pkg, errs)
	if flaky == nil || !checks.policy.skip || w.testCommand == nil || len(flaky.Tests) == 0 {
		return slowest, err
	}

	w.testCommand.SkipTests(pkg, flaky.Tests)
	checks.skipFlaky(*flaky)

	return slowest, nil
}

// packageDir returns the directory of mutation's package.
func packageDir(mutation m.Mutation) string {
	if mutation.Source.Origin == nil {
		return ""
	}

	return filepath.Dir(mutation.Source.Origin.FullPath)
}

// checkWithin runs checker's check of mutation's package, within timeout
// when it is positive.
func checkWithin(ctx context.Context, checker TestChecker, mutation m.Mutation, timeout time.Duration) error {
	if timeout <= 0 {
		return checker.CheckTests(ctx, mutation)
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return checker.CheckTests(ctx, mutation)
}

// adviceOrder lists every advice in the order a run prints them.
var adviceOrder = []string{adviceMemory, adviceDisk, adviceTimeout, adviceFlaky, adviceFailing}

const (
	adviceMemory  = "Raise run.mutation_memory, then run gooze again."
	adviceDisk    = "Raise run.mutation_disk (0 is no limit), then run gooze again."
	adviceTimeout = "Raise run.mutation_timeout, or speed these tests up, then run gooze again."
	adviceFailing = "Fix these tests (go test should pass), then run gooze again."
	adviceFlaky   = "Fix the flaky tests, or set run.flaky to skip to test the mutants without them, then run gooze again."
)

// advice tells what to change so the package's mutants are tested: the
// limit the tests outgrew, or the tests themselves.
func (e *FailingTestsError) advice() string {
	switch {
	case e.Flaky:
		return adviceFlaky
	case e.OverMemory:
		return adviceMemory
	case e.OverDisk:
		return adviceDisk
	case e.TimedOut:
		return adviceTimeout
	default:
		return adviceFailing
	}
}

func (e *FailingTestsError) timedOut() bool {
	return e.TimedOut && !e.OverMemory && !e.OverDisk
}

// untestedPackage is a package whose tests fail without any mutation, and how
// many of its mutants were not tested because of that.
type untestedPackage struct {
	err     *FailingTestsError
	mutants int
}

// untestedPackages collects the packages whose tests fail, in the order they
// are first seen.
type untestedPackages struct {
	order []string
	byPkg map[string]*untestedPackage
}

func (u *untestedPackages) add(err *FailingTestsError) {
	if u.byPkg == nil {
		u.byPkg = map[string]*untestedPackage{}
	}

	pkg, ok := u.byPkg[err.Package]
	if !ok {
		pkg = &untestedPackage{err: err}
		u.byPkg[err.Package] = pkg
		u.order = append(u.order, err.Package)
	}

	pkg.mutants++
}

// err returns the error that ends a run with packages whose tests fail, or
// nil when there are none.
func (u *untestedPackages) err() error {
	if len(u.order) == 0 {
		return nil
	}

	mutants := 0
	for _, pkg := range u.byPkg {
		mutants += pkg.mutants
	}

	var b strings.Builder

	fmt.Fprintf(&b, "tests fail without any mutation in %s, so %s were not tested:",
		plural(len(u.order), "package", "packages"), plural(mutants, "mutant", "mutants"))

	var advice []string

	for _, name := range u.order {
		pkg := u.byPkg[name]
		fmt.Fprintf(&b, "\n\n%s (%s)", pkg.err.Error(), plural(pkg.mutants, "mutant", "mutants"))

		for _, line := range lastLines(pkg.err.Output, failingOutputLines) {
			b.WriteString("\n    " + line)
		}

		if !slices.Contains(advice, pkg.err.advice()) {
			advice = append(advice, pkg.err.advice())
		}
	}

	// In the order of advice's cases, whichever package a worker saw first.
	slices.SortFunc(advice, func(a, b string) int { return slices.Index(adviceOrder, a) - slices.Index(adviceOrder, b) })

	b.WriteString("\n\n" + strings.Join(advice, "\n"))

	return WithExitCode(m.ExitTestsFail, fmt.Errorf("%s", b.String()))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}

	return fmt.Sprintf("%d %s", n, many)
}

// lastLines returns the last n non-blank lines of output.
func lastLines(output string, n int) []string {
	var kept []string

	for line := range strings.SplitSeq(output, "\n") {
		if strings.TrimSpace(line) != "" {
			kept = append(kept, line)
		}
	}

	return kept[max(len(kept)-n, 0):]
}

// logMutantTimeout logs, in verbose mode, the timeout derived for the mutants
// of pkg from the baseline time of its passing tests.
func logMutantTimeout(pkg string, baseline time.Duration, err error, factor int, limit time.Duration) {
	// Equivalent mutant: a baseline time is never negative, so == 0 is <= 0.
	if err != nil || baseline == 0 { //gooze:ignore comparison
		return
	}

	slog.Info("Derived the mutation timeout", "package", pkg, "baseline", baseline, "timeout", derivedTimeout(baseline, factor, limit))
}
