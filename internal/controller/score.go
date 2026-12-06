package controller

import (
	"fmt"
	"strings"
	"time"

	"gooze.dev/pkg/gooze/internal/domain"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// formatMutationScore renders a score with the counts behind it, e.g.
// "87.50% (14 killed, 2 survived; 16 cached, 0 tested)". Statuses other than
// killed and survived appear only when present; the cached/tested split only
// for a run.
// A narrowed run's score names its selection, then what was left untested.
func formatMutationScore(score domain.MutationScore) string {
	breakdown := scoreBreakdown(score)
	if score.Selection != "" {
		breakdown += "; " + score.Selection
	}

	if score.TimeoutsKilled {
		breakdown += "; timeouts count as killed"
	}

	switch {
	case score.Interrupted:
		breakdown += fmt.Sprintf("; interrupted after %d of %d", score.Tested, score.Planned)
	case score.FailFast == domain.FailFastFile:
		breakdown += fmt.Sprintf("; fail-fast %s skipped %d of %d", score.FailFast, score.Planned-score.Tested, score.Planned)
	case score.FailFast != "":
		breakdown += fmt.Sprintf("; stopped early by fail-fast %s after %d of %d", score.FailFast, score.Tested, score.Planned)
	}

	// A shard holds part of the run: without mutations it has no score, and
	// 100% would read like a pass. Equivalent mutants: counts are never negative.
	if score.Total == 0 && score.Shard != "" { //gooze:ignore comparison
		return fmt.Sprintf("n/a (%s)", breakdown)
	}

	return fmt.Sprintf("%.2f%% (%s)", score.Score()*100, breakdown)
}

// equivalentCount names the equivalent mutants apart from the scored ones, or
// returns "" without any.
func equivalentCount(score domain.MutationScore) string {
	// Equivalent mutants: counts are never negative.
	if score.Equivalent == 0 { //gooze:ignore comparison
		return ""
	}

	return fmt.Sprintf("; %d equivalent, not scored", score.Equivalent)
}

// runReportsHint tells where a narrowed run wrote its reports and how to add
// them to the main reports, and that a shard left its thresholds to merge.
func runReportsHint(score domain.MutationScore) string {
	reports := ""
	if score.ReportsDir != "" {
		reports = fmt.Sprintf("Reports of this run are in %s; add them to the main reports with gooze report merge.", score.ReportsDir)
	}

	flaky := flakyHint(score.Flaky)

	thresholds := ""
	if score.ThresholdsSkipped {
		thresholds = "Thresholds are not checked on a shard; gooze report merge checks them on all the results."
	}

	reset := ""
	if score.CacheReset {
		reset = "Stored results of files in scope used the cache key of another gooze version, so they are tested again."
	}

	return joinLines(reset, sinceStoredHint(score.SinceStored), reports, flaky, thresholds)
}

// listedKills is how many places of killed survivors the end of a run names.
const listedKills = 10

// sinceStoredHint compares the run's results with the stored ones: the
// survivors it killed, by place, those still alive, the killed mutants that
// survive now, and the survivors of edited files it couldn't compare; "" when
// nothing is stored to compare.
func sinceStoredHint(since *domain.SinceStored) string {
	if since == nil {
		return ""
	}

	noun := "survivors"
	if len(since.Killed) == 1 {
		noun = "survivor"
	}

	edited := ""
	// Equivalent mutant: a count is never negative, so > 0 is != 0.
	if since.Edited > 0 { //gooze:ignore comparison
		edited = fmt.Sprintf("; %d in edited files not compared", since.Edited)
	}

	counts := fmt.Sprintf("Since the stored results: %d %s killed, %d still alive, %d newly surviving%s.", len(since.Killed), noun, since.StillAlive, since.NewlySurviving, edited)
	if len(since.Killed) == 0 {
		return counts
	}

	places := killedPlaces(since.Killed)
	listed := places[:min(listedKills, len(places))]

	more := ""
	// Equivalent mutant: the count is never negative, so > 0 is != 0.
	if hidden := len(places) - len(listed); hidden > 0 { //gooze:ignore comparison
		more = fmt.Sprintf(", and %d more places", hidden)
		// Equivalent mutant: hidden is above 0 here, so == 1 is <= 1.
		if hidden == 1 { //gooze:ignore comparison
			more = ", and 1 more place"
		}
	}

	return counts + "\nKilled: " + strings.Join(listed, ", ") + more + "."
}

// killedPlaces names each line and mutagen of killed once, in order, with how
// many of its mutants were killed when more than one.
func killedPlaces(killed []domain.Survivor) []string {
	var (
		places []string
		last   string
		count  int
	)

	flush := func() {
		switch count {
		case 0:
		case 1:
			places = append(places, last+")")
		default:
			places = append(places, fmt.Sprintf("%s ×%d)", last, count))
		}
	}

	for _, survivor := range killed {
		place := fmt.Sprintf("%s:%d (%s", survivor.Path, survivor.Line, survivor.Mutagen)
		if place != last {
			flush()

			last, count = place, 0
		}

		count++
	}

	flush()

	return places
}

func scoreBreakdown(score domain.MutationScore) string {
	// Equivalent mutants: counts and lengths are never negative.
	if score.Total == 0 { //gooze:ignore comparison
		return noMutations(score) + equivalentCount(score)
	}

	parts := []string{
		fmt.Sprintf("%d %s", score.Killed, rpt.Killed),
		fmt.Sprintf("%d %s", score.Survived, rpt.Survived),
	}

	optional := []struct {
		count  int
		status rpt.TestStatus
	}{
		{score.NotCovered, rpt.NotCovered},
		{score.Timeout, rpt.Timeout},
		{score.Skipped, rpt.Skipped},
		{score.Error, rpt.Error},
	}

	for _, entry := range optional {
		// Equivalent mutants: counts and lengths are never negative.
		if entry.count > 0 { //gooze:ignore comparison
			parts = append(parts, fmt.Sprintf("%d %s", entry.count, entry.status))
		}
	}

	text := strings.Join(parts, ", ") + equivalentCount(score)
	// Equivalent mutants: counts and lengths are never negative.
	if score.Cached > 0 || score.Tested > 0 { //gooze:ignore comparison
		text += fmt.Sprintf("; %d cached, %d tested", score.Cached, score.Tested)
	}

	return text
}

// cachedEstimateHint explains the cached files of an estimation, or returns ""
// when none are cached.
func cachedEstimateHint(estimation domain.Estimation) string {
	// Equivalent mutants: counts and lengths are never negative.
	if estimation.Cached == 0 { //gooze:ignore comparison
		return ""
	}

	return fmt.Sprintf(
		"%d of %d mutations are in cached files and will not be re-tested; use --no-cache to re-test everything.",
		estimation.Cached, estimation.Total,
	)
}

// shortCommitLen is how many characters of a commit hash diff mode shows.
const shortCommitLen = 7

// diffEstimateLine describes a diff-mode estimate, or returns "" outside diff
// mode.
func diffEstimateLine(estimation domain.Estimation) string {
	diff := estimation.Diff
	if diff == nil {
		return ""
	}

	base := diff.Base
	// Equivalent: a base of exactly shortCommitLen is unchanged by the cut.
	if len(base) > shortCommitLen { //gooze:ignore comparison
		base = base[:shortCommitLen]
	}

	// Equivalent mutant: file counts are never negative.
	if diff.Files == 0 { //gooze:ignore comparison
		return fmt.Sprintf("Diff mode: no changed files since %s (merge base %s).", diff.Ref, base)
	}

	files := "files"
	// Equivalent: zero files returned above, and counts are never negative.
	if diff.Files == 1 { //gooze:ignore comparison
		files = "file"
	}

	return fmt.Sprintf("Diff mode: %d %s changed since %s (merge base %s); counts cover changed lines only.",
		diff.Files, files, diff.Ref, base)
}

// selectionLine names the --run pattern and mutagen subset an estimate is
// limited to, or returns "" when there are none.
func selectionLine(estimation domain.Estimation) string {
	var parts []string

	if estimation.Run != "" {
		parts = append(parts, "functions matching "+estimation.Run)
	}

	if len(estimation.Mutagens) > 0 {
		parts = append(parts, "mutagens "+strings.Join(estimation.Mutagens, ", "))
	}

	if len(parts) == 0 {
		return ""
	}

	return "Only " + strings.Join(parts, ", ") + "."
}

// noMutations explains a score without mutations: a shard's slice, the
// changed test files of a --diff run, or no mutations at all.
func noMutations(score domain.MutationScore) string {
	switch {
	case score.Shard != "":
		return "no mutations in shard " + score.Shard
	case score.ChangedTests == 1:
		return "1 changed test file, no changed source lines to mutate"
	// Equivalent mutants: 1 is handled above, so > 1 is >= 1 and > 0.
	case score.ChangedTests > 1: //gooze:ignore comparison, numbers
		return fmt.Sprintf("%d changed test files, no changed source lines to mutate", score.ChangedTests)
	default:
		return "no mutations"
	}
}

// formatRunTiming tells where a run's time went, or returns "" when it tested
// no mutant.
func formatRunTiming(timing domain.RunTiming) string {
	// Equivalent: Tested is never negative.
	if timing.Tested == 0 { //gooze:ignore comparison
		return ""
	}

	text := fmt.Sprintf("Time: %s, testing mutants %s: %s of tests per mutant",
		roundDuration(timing.Elapsed), roundDuration(timing.Testing), roundDuration(timing.TestTime/time.Duration(timing.Tested)))

	// Equivalent: Timeouts is never negative, and 1 is the only count of
	// timeouts at or below 1 here.
	if timing.Timeouts > 0 { //gooze:ignore comparison
		noun := "timeouts"
		if timing.Timeouts == 1 { //gooze:ignore comparison
			noun = "timeout"
		}

		text += fmt.Sprintf(", %s in %d %s", roundDuration(timing.TimeoutTime), timing.Timeouts, noun)
	}

	text += fmt.Sprintf("; slowest package %s (%s of tests)", timing.SlowestPackage, roundDuration(timing.SlowestPackageTime))
	if timing.SlowestMutant != "" {
		text += fmt.Sprintf(", slowest mutant %s (%s)", timing.SlowestMutant, roundDuration(timing.SlowestMutantTime))
	}

	return text
}

// roundDuration rounds d to whole seconds from 10s on, else to two
// significant digits, and says <0.01s below that.
func roundDuration(d time.Duration) string {
	switch {
	// Equivalent: 10s reads "10s" either way.
	case d >= 10*time.Second: //gooze:ignore comparison
		return d.Round(time.Second).String()
	case d < 10*time.Millisecond:
		return "<0.01s"
	default:
		return fmt.Sprintf("%.2gs", d.Seconds())
	}
}

// flakyHint names the flaky tests a run skipped, or returns "".
func flakyHint(flaky []domain.FlakyTests) string {
	if len(flaky) == 0 {
		return ""
	}

	names := make([]string, 0, len(flaky))
	for _, f := range flaky {
		names = append(names, f.String())
	}

	return "Flaky tests skipped: " + strings.Join(names, "; ") + "."
}
