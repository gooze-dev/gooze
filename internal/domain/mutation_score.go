package domain

import (
	"maps"
	"slices"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// MutationScore is a mutation score with the counts it is computed from. For a
// run, Cached and Tested split Summary.Total into results reused from stored
// reports and results of mutations the run tested; both are zero for the score
// of a reports directory (view, merge).
type MutationScore struct {
	rpt.Summary
	Cached int
	Tested int
	// Selection describes a narrowed run's selection (see Selection.Describe);
	// its score then covers only that selection.
	Selection string
	// ReportsDir is where a narrowed run wrote its reports.
	ReportsDir m.Path
	// Files counts the results of each source file, for the thresholds on
	// file scores.
	Files []FileSummary
	// ThresholdsSkipped is set on a shard's score when thresholds are set:
	// a shard holds only part of the results, so report merge checks them.
	ThresholdsSkipped bool
	// CacheReset is set when the stored results used another cache key, so
	// the run tested every mutant in scope again.
	CacheReset bool
	// Flaky are the flaky tests a run skipped (run.flaky: skip).
	Flaky []FlakyTests
	// SinceStored compares the mutants the run tested with their stored
	// results; nil when none was stored.
	SinceStored *SinceStored
	// Timing tells where a run's time went; zero for reports directories.
	Timing RunTiming
	// Interrupted is set when the run was stopped before it tested every
	// mutation; Planned is then how many it was to test.
	Interrupted bool
	Planned     int
	// FailFast is the policy that left mutants untested, if any.
	FailFast FailFast
	// Shard is a shard's -s value, e.g. "1/3", and "" for an unsharded run.
	Shard string
	// ChangedTests counts the test files a --diff run found changed.
	ChangedTests int
}

// scoreReports counts the results of the reports whose source include
// accepts, or of every report when include is nil, in total and per file
// (sorted by path).
func scoreReports(reports pkg.FileSpill[m.Report], include func(rpt.Source) bool) (MutationScore, error) {
	files := map[string]*FileSummary{}

	var score MutationScore

	err := reports.Range(func(_ uint64, report m.Report) error {
		if include != nil && !include(report.Source) {
			return nil
		}

		key := report.Source.Key()

		file, ok := files[key]
		if !ok {
			file = &FileSummary{Path: key}
			files[key] = file
		}

		counts := summarizeReport(report)
		file.Merge(counts)
		score.Merge(counts)

		return nil
	})
	if err != nil {
		return MutationScore{}, err
	}

	for _, key := range slices.Sorted(maps.Keys(files)) {
		score.Files = append(score.Files, *files[key])
	}

	return score, nil
}

func summarizeReport(report m.Report) rpt.Summary {
	var summary rpt.Summary

	for _, entries := range report.Result {
		for _, entry := range entries {
			summary.Add(entry.Status)
		}
	}

	return summary
}

// timeoutsKilled returns score with its timed-out mutations counted as killed,
// in total and per file, when killed is set (threshold.timeouts: killed), and
// score itself otherwise. It leaves score's files as they are.
func (s MutationScore) timeoutsKilled(killed bool) MutationScore {
	if !killed {
		return s
	}

	s.TimeoutsKilled = true
	s.Files = slices.Clone(s.Files)

	for i := range s.Files {
		s.Files[i].TimeoutsKilled = true
	}

	return s
}

// partial returns what a run that stopped early records about itself, or the
// zero value for a complete run.
func (s MutationScore) partial() rpt.Partial {
	return rpt.Partial{FailFast: string(s.FailFast), Interrupted: s.Interrupted, Cached: s.Cached, Tested: s.Tested, Planned: s.Planned}
}

// stoppedEarly sets what partial records on s, for a view of the reports of a
// run that stopped before it tested every mutant.
func (s *MutationScore) stoppedEarly(partial rpt.Partial) {
	s.FailFast, s.Interrupted = FailFast(partial.FailFast), partial.Interrupted
	s.Cached, s.Tested, s.Planned = partial.Cached, partial.Tested, partial.Planned
}
