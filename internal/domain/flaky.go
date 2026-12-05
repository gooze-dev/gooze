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
// nil when they all pass, the failure when they all fail the same way, any
// other error first, and a flaky *FailingTestsError, with the tests that
// failed, when some runs pass and others fail.
func baselineVerdict(pkg string, errs []error) (*FlakyTests, error) {
	failures, err := failingRuns(errs)
	if err != nil || len(failures) == 0 || len(failures) == len(errs) {
		return nil, errors.Join(err, firstOf(failures))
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
}

func (args TestArgs) baselinePolicy() baselinePolicy {
	return baselinePolicy{runs: max(args.BaselineRuns, 1), skip: args.Flaky == FlakySkip}
}
