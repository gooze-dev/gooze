package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// FlakyTests are the tests of a package that failed in some runs of its
// baseline check and passed in others: Failed of Runs.
type FlakyTests struct {
	Package string
	Tests   []string
	Failed  int
	Runs    int
}

func (f FlakyTests) String() string {
	return fmt.Sprintf("%s: %s (failed in %d of %d runs)", f.Package, strings.Join(f.Tests, ", "), f.Failed, f.Runs)
}

// baselineVerdict judges the runs of a package's tests without any mutation:
// nil when they all pass; any error other than failing tests first; a run
// that outgrew the timeout or a limit, which no test skip fixes; the first
// failure when every run fails; and a flaky *FailingTestsError, with the
// tests that failed, when some runs pass and others fail.
func baselineVerdict(pkg string, errs []error) (*FlakyTests, error) {
	failures, err := failingRuns(errs)
	// Equivalent: there are never more failures than runs, so == is >=.
	if err != nil || len(failures) == 0 || len(failures) == len(errs) { //gooze:ignore comparison
		return nil, errors.Join(err, firstOf(failures))
	}

	if slow := slowRun(failures); slow != nil {
		return nil, slow
	}

	var tests []string

	for _, failing := range failures {
		for _, test := range failedTests(failing.Output) {
			if !slices.Contains(tests, test) {
				tests = append(tests, test)
			}
		}
	}

	flaky := &FlakyTests{Package: pkg, Tests: tests, Failed: len(failures), Runs: len(errs)}

	return flaky, &FailingTestsError{Package: pkg, Output: failures[0].Output, Flaky: true, FailedRuns: len(failures), Runs: len(errs)}
}

// slowRun returns the first failure that outgrew the timeout or a limit, or
// nil.
func slowRun(failures []*FailingTestsError) error {
	for _, failing := range failures {
		if failing.TimedOut || failing.OverMemory || failing.OverDisk {
			return failing
		}
	}

	return nil
}

// failingRuns returns the failures of errs, or the first error that isn't one.
func failingRuns(errs []error) ([]*FailingTestsError, error) {
	var failures []*FailingTestsError

	for _, err := range errs {
		var failing *FailingTestsError

		switch {
		case err == nil:
		case errors.As(err, &failing):
			failures = append(failures, failing)
		default:
			return nil, err
		}
	}

	return failures, nil
}

// firstOf returns the first of failures as an error, or nil.
func firstOf(failures []*FailingTestsError) error {
	if len(failures) == 0 {
		return nil
	}

	return failures[0]
}

// failedTests returns the top-level tests go test -v names as failing in
// output, in order.
func failedTests(output string) []string {
	var tests []string

	for line := range strings.Lines(output) {
		if name, ok := strings.CutPrefix(line, failPrefix); ok {
			name, _, _ = strings.Cut(strings.TrimSpace(name), " ")
			tests = append(tests, name)
		}
	}

	return tests
}

// FlakyPolicy is what a run does with a package whose tests fail in some of
// its baseline runs (run.flaky).
type FlakyPolicy string

const (
	// FlakyFail leaves the package's mutants untested, as for failing tests.
	FlakyFail FlakyPolicy = "fail"
	// FlakySkip tests the package's mutants without the flaky tests.
	FlakySkip FlakyPolicy = "skip"
)

// baselinePolicy is how a run checks each package's tests.
type baselinePolicy struct {
	runs int
	skip bool
	// timeoutFactor derives each package's mutant timeout from its baseline
	// time (run.timeout_factor); 0 keeps run.mutation_timeout.
	timeoutFactor int
	// parallel is how many workers test mutants side by side (run.parallel),
	// while each baseline ran alone.
	parallel int
}

func (args TestArgs) baselinePolicy() baselinePolicy {
	// Equivalent: run.flaky is fail or skip, so == skip is >= skip.
	return baselinePolicy{runs: max(args.BaselineRuns, 1), skip: args.Flaky == FlakySkip, timeoutFactor: args.TimeoutFactor, parallel: max(args.Threads, 1)} //gooze:ignore comparison
}
