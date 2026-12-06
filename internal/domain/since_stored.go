package domain

import (
	"cmp"
	"log/slog"
	"strings"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// SinceStored compares the mutants a run tested with their stored results,
// in the files that didn't change since: a mutation's ID hashes its whole
// file, so after an edit no mutant of the file matches its stored result.
type SinceStored struct {
	// Killed are the stored survivors that no longer count against the
	// score, as they were stored, sorted by place.
	Killed []Survivor
	// StillAlive counts the stored survivors that still count against the
	// score; NewlySurviving the stored killed mutants that do now.
	StillAlive, NewlySurviving int
	// Edited counts the stored survivors of tested files that changed since,
	// which aren't compared.
	Edited int
}

// resultKey identifies a mutant's result: two mutagens can make the same
// code, so the same ID.
type resultKey struct {
	mutagen, id string
}

// survives reports whether status counts against the score.
func survives(status rpt.TestStatus, timeoutsKilled bool) bool {
	switch status {
	case rpt.Survived, rpt.NotCovered, rpt.Skipped:
		return true
	case rpt.Timeout:
		return !timeoutsKilled
	default:
		return false
	}
}

// killedAs reports whether status counts as killed.
func killedAs(status rpt.TestStatus, timeoutsKilled bool) bool {
	switch status {
	case rpt.Killed:
		return true
	case rpt.Timeout:
		return timeoutsKilled
	default:
		return false
	}
}

// comparison holds what compareWithStored reads of tested and stored.
type comparison struct {
	timeoutsKilled bool
	hashes         map[string]string            // stored source hash by source key
	now            map[resultKey]rpt.TestStatus // tested results of unchanged sources
	edited         map[string]bool              // tested sources that changed since
	stored         map[resultKey]bool           // whether a matched stored result survived
	since          SinceStored
}

// compareWithStored compares the results of tested with those stored, by
// mutagen and mutation ID, in the sources whose stored hash is still theirs.
// It returns nil when nothing is stored for the tested sources.
func compareWithStored(stored, tested pkg.FileSpill[m.Report], timeoutsKilled bool) (*SinceStored, error) {
	c := comparison{
		timeoutsKilled: timeoutsKilled, hashes: map[string]string{}, now: map[resultKey]rpt.TestStatus{},
		edited: map[string]bool{}, stored: map[resultKey]bool{},
	}

	err := stored.Range(func(_ uint64, report m.Report) error {
		if report.Source.Origin != nil {
			c.hashes[report.Source.Key()] = report.Source.Origin.Hash
		}

		return nil
	})
	if err == nil {
		err = tested.Range(func(_ uint64, report m.Report) error { c.addTested(report); return nil })
	}

	if err == nil {
		err = stored.Range(func(_ uint64, report m.Report) error { c.addStored(report); return nil })
	}

	// Equivalent mutant: a count is never negative, so == 0 is <= 0.
	if err != nil || len(c.stored) == 0 && c.since.Edited == 0 { //gooze:ignore comparison
		return nil, err
	}

	c.count()
	sortByLocation(c.since.Killed)

	return &c.since, nil
}

// addTested records the results of a tested report whose source has a stored
// hash: compared when it is the same, else its source counts as edited.
func (c *comparison) addTested(report m.Report) {
	hash, ok := c.hashes[report.Source.Key()]

	switch {
	// Equivalent mutant: without a stored hash, no stored report of the
	// source counts it as edited, so || is && here.
	case !ok || report.Source.Origin == nil: //gooze:ignore logical
	case hash != report.Source.Origin.Hash:
		c.edited[report.Source.Key()] = true
	default:
		for mutagen, outcomes := range report.Result {
			for _, outcome := range outcomes {
				c.now[resultKey{mutagen.Name, outcome.MutationID}] = outcome.Status
			}
		}
	}
}

// addStored compares a stored report with the tested results: a survivor
// the run killed is listed, and one of an edited source counted.
func (c *comparison) addStored(report m.Report) {
	change := firstChange(report)
	edited := c.edited[report.Source.Key()]

	for mutagen, outcomes := range report.Result {
		for _, outcome := range outcomes {
			survived := survives(outcome.Status, c.timeoutsKilled)
			if edited {
				c.since.Edited += btoi(survived)
				continue
			}

			key := resultKey{mutagen.Name, outcome.MutationID}

			status, ok := c.now[key]
			if !ok {
				continue
			}

			c.stored[key] = survived
			if survived && killedAs(status, c.timeoutsKilled) {
				c.since.Killed = append(c.since.Killed, Survivor{
					Path: report.Source.Key(), Line: cmp.Or(report.Line, change.Line), Mutagen: mutagen.Name, Status: outcome.Status,
					Original: strings.TrimSpace(change.Original), Mutated: strings.TrimSpace(change.Mutated), MutationID: outcome.MutationID,
				})
			}
		}
	}
}

// count counts the matched mutants that survive now: still alive when their
// stored result survived too, newly surviving when it was killed. A mutant
// without a stored result, such as one an interrupted run left untested, is
// left out.
func (c *comparison) count() {
	for key, survived := range c.stored {
		if !survives(c.now[key], c.timeoutsKilled) {
			continue
		}

		if survived {
			c.since.StillAlive++
		} else {
			c.since.NewlySurviving++
		}
	}
}

// btoi returns 1 for true, 0 for false.
func btoi(b bool) int {
	if b {
		return 1
	}

	return 0
}

// sinceStored compares the mutants run tested with their stored results, in
// a run that loaded them: a full, unsharded run with the cache on.
func sinceStored(run testedRun, timeoutsKilled bool) *SinceStored {
	if run.stored == nil || run.reports == nil {
		return nil
	}

	since, err := compareWithStored(run.stored, run.reports, timeoutsKilled)
	if err != nil {
		slog.Warn("Failed to compare the run with the stored results", "error", err)
		return nil
	}

	return since
}
