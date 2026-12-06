package domain

import (
	"cmp"
	"log/slog"
	"strings"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// SinceStored compares the mutants a run tested with their stored results.
type SinceStored struct {
	// Killed are the stored survivors the run killed, as they were stored,
	// sorted by place.
	Killed []Survivor
	// StillAlive counts the stored survivors that still count against the
	// score; New the mutants that do now and didn't before, or weren't
	// stored.
	StillAlive, New int
}

// againstScore reports whether status counts against the score.
func againstScore(status rpt.TestStatus) bool {
	switch status {
	case rpt.Survived, rpt.NotCovered, rpt.Timeout, rpt.Skipped:
		return true
	default:
		return false
	}
}

// compareWithStored compares the results of tested with those stored, by
// mutation ID. It returns nil when no tested mutant has a stored result.
func compareWithStored(stored, tested pkg.FileSpill[m.Report]) (*SinceStored, error) {
	now, err := testedStatuses(tested)
	if err != nil {
		return nil, err
	}

	since := &SinceStored{}

	before, err := since.addKilled(stored, now)
	if err != nil || len(before) == 0 {
		return nil, err
	}

	since.count(now, before)
	sortByLocation(since.Killed)

	return since, nil
}

// testedStatuses returns the status of each mutant tested, by mutation ID.
func testedStatuses(tested pkg.FileSpill[m.Report]) (map[string]rpt.TestStatus, error) {
	now := map[string]rpt.TestStatus{}

	err := tested.Range(func(_ uint64, report m.Report) error {
		for _, outcomes := range report.Result {
			for _, outcome := range outcomes {
				now[outcome.MutationID] = outcome.Status
			}
		}

		return nil
	})

	return now, err
}

// addKilled adds the stored survivors that now's statuses kill, as they were
// stored, and returns whether each stored result of a mutant in now counted
// against the score.
func (s *SinceStored) addKilled(stored pkg.FileSpill[m.Report], now map[string]rpt.TestStatus) (map[string]bool, error) {
	before := map[string]bool{}

	err := stored.Range(func(_ uint64, report m.Report) error {
		change := firstChange(report)

		for mutagen, outcomes := range report.Result {
			for _, outcome := range outcomes {
				status, ok := now[outcome.MutationID]
				if !ok {
					continue
				}

				before[outcome.MutationID] = againstScore(outcome.Status)
				// Equivalent mutant: Killed is the lowest status, so == is <=.
				if againstScore(outcome.Status) && status == rpt.Killed { //gooze:ignore comparison
					s.Killed = append(s.Killed, Survivor{
						Path: report.Source.Key(), Line: cmp.Or(report.Line, change.Line), Mutagen: mutagen.Name, Status: outcome.Status,
						Original: strings.TrimSpace(change.Original), Mutated: strings.TrimSpace(change.Mutated), MutationID: outcome.MutationID,
					})
				}
			}
		}

		return nil
	})

	return before, err
}

// count counts the mutants that count against the score now: still alive
// when their stored result did too, else new.
func (s *SinceStored) count(now map[string]rpt.TestStatus, before map[string]bool) {
	for id, status := range now {
		if !againstScore(status) {
			continue
		}

		if before[id] {
			s.StillAlive++
		} else {
			s.New++
		}
	}
}

// sinceStored compares the mutants run tested with their stored results, in
// a run that loaded them: a full, unsharded run with the cache on.
func sinceStored(run testedRun) *SinceStored {
	if run.stored == nil || run.reports == nil {
		return nil
	}

	since, err := compareWithStored(run.stored, run.reports)
	if err != nil {
		slog.Warn("Failed to compare the run with the stored results", "error", err)
		return nil
	}

	return since
}
