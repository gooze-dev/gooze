package domain

import (
	"time"

	m "gooze.dev/pkg/gooze/internal/model"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// RunTiming tells where a run's time went.
type RunTiming struct {
	// Elapsed is the whole run, from the scan to the saved reports.
	Elapsed time.Duration
	// Testing is the wall time from the first tested mutant to the last.
	Testing time.Duration
	// TestTime sums the time each tested mutant took, over every worker.
	TestTime time.Duration
	// Tested counts the mutants TestTime covers.
	Tested int
	// TimeoutTime is the part of TestTime spent in Timeouts mutants that
	// timed out.
	TimeoutTime time.Duration
	Timeouts    int
	// SlowestPackage is the package whose mutants took the most TestTime,
	// SlowestPackageTime of it.
	SlowestPackage     string
	SlowestPackageTime time.Duration
	// SlowestMutant is the file:line of the mutant whose tests took the
	// longest, SlowestMutantTime.
	SlowestMutant     string
	SlowestMutantTime time.Duration
}

// timingTally adds up the time of each tested mutant; the run's collector
// owns it, so it needs no lock.
type timingTally struct {
	timing RunTiming
	byPkg  map[string]time.Duration
}

// add records a mutant of pkg whose tests took elapsed, retried of it in
// attempts that timed out and ran again, and whether it ended timed out.
func (t *timingTally) add(pkg string, elapsed, retried time.Duration, timedOut bool) {
	if t.byPkg == nil {
		t.byPkg = map[string]time.Duration{}
	}

	t.timing.TestTime += elapsed
	t.timing.Tested++

	if timedOut {
		t.timing.TimeoutTime += elapsed
		t.timing.Timeouts++
	} else {
		t.timing.TimeoutTime += retried
	}

	t.byPkg[pkg] += elapsed
	if t.timing.SlowestPackage == "" || t.byPkg[pkg] > t.timing.SlowestPackageTime {
		t.timing.SlowestPackage, t.timing.SlowestPackageTime = pkg, t.byPkg[pkg]
	}
}

// timedOut reports whether result holds a timed-out mutant.
func timedOut(result m.Result) bool {
	for _, outcomes := range result {
		for _, outcome := range outcomes {
			if outcome.Status == rpt.Timeout {
				return true
			}
		}
	}

	return false
}

// addMutant records that the mutant at place took elapsed.
func (t *timingTally) addMutant(place string, elapsed time.Duration) {
	if elapsed > t.timing.SlowestMutantTime {
		t.timing.SlowestMutant, t.timing.SlowestMutantTime = place, elapsed
	}
}

// withDuration returns result with elapsed as the duration of mutation's
// outcome.
func withDuration(result m.Result, mutation m.Mutation, elapsed time.Duration) m.Result {
	for i, outcome := range result[mutation.Type] {
		if outcome.MutationID == mutation.ID {
			result[mutation.Type][i].Duration = elapsed
		}
	}

	return result
}
