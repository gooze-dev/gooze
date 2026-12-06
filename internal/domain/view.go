package domain

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// ReportSummary is the outcome of a set of reports per source file, with the
// mutations that lower its score.
type ReportSummary struct {
	Score     MutationScore
	Files     []FileSummary // sorted by path
	Survivors []Survivor    // sorted by path, then line
	// SurvivorLines holds Survivors per line when the view asks for it, else nil.
	SurvivorLines []SurvivorLine
	// BuildErrors are the mutations that did not build; they don't count
	// against the score. Sorted like Survivors.
	BuildErrors []Survivor
	Hint        string // what to do when the reports hold nothing, or ""
	// Brief leaves the survivors and build errors out of the text summary:
	// the per-file table and the score only.
	Brief bool
	// HiddenFiles counts the files a top-N view leaves out of Files; the
	// score still counts them.
	HiddenFiles int
	// Sections wraps the long parts of the text summary in collapsible CI
	// log sections (GitLab's section_start / section_end).
	Sections bool
	// MaxPerFile is how many lines with survivors the text summary lists per
	// file; 0 lists them all.
	MaxPerFile int
	// Scope names the summary's scope when a merge shows two; zero otherwise.
	Scope ReportScope
	// Slowest are the mutants whose tests took the longest, slowest first,
	// when the view asks for them (--slowest).
	Slowest []SlowMutant
	// Stats are the statistics per package and function, when the view asks
	// for them (--stats); else nil.
	Stats *ReportStats
	// PseudoTested are the functions every body mutant of survived, sorted
	// by place: tests run them, yet none notices them gutted.
	PseudoTested []PseudoTested
}

// PseudoTested is a function every body mutant of survived. Function is its
// name, or "" when its source can't be read.
type PseudoTested struct {
	Path     string
	Line     int
	Function string
	Mutants  int
}

// SlowMutant is a mutant and how long its tests took.
type SlowMutant struct {
	Path       string
	Line       int
	Mutagen    string
	MutationID string
	Duration   time.Duration
}

// ReportScope names one of the scopes gooze report merge --scope diff,total
// shows: Name keeps their CI log sections apart, Title heads their table, and
// Selection, when set, names them in the score line.
type ReportScope struct {
	Name      string
	Title     string
	Selection string
}

// FileSummary counts the mutation results of one source file.
type FileSummary struct {
	Path string
	rpt.Summary
}

// Survivor is a mutation that counts against the score: it survived, was not
// covered by any test, timed out or was skipped.
type Survivor struct {
	Path     string
	Line     int // one-based; 0 when the report has no diff
	Mutagen  string
	Status   rpt.TestStatus
	Original string // the original line, trimmed
	Mutated  string // the mutated line, trimmed; "" when the line was removed
	// MutationID identifies the mutation across runs.
	MutationID string
}

func (w *workflow) View(ctx context.Context, args ViewArgs) error {
	if args.All {
		return w.viewAll(ctx, args)
	}

	return w.showReports(ctx, args)
}

// showReports loads the reports once, writes args.Writes, shows them in
// args.Format and checks them against the thresholds.
func (w *workflow) showReports(ctx context.Context, args ViewArgs) error {
	_, breach, err := w.showScope(ctx, args)

	return cmp.Or(err, breach)
}

// showScope is showReports for one scope: it returns the score of the
// reports, the threshold breach, if any, and any other error apart.
func (w *workflow) showScope(ctx context.Context, args ViewArgs) (MutationScore, error, error) {
	slog.Info("Summarizing mutation test reports", "path", args.Reports, "paths", args.Paths)

	reports, err := w.loadReports(ctx, args.Reports)
	if err != nil {
		return MutationScore{}, nil, err
	}

	defer closeSpill("reports", reports)

	selection, err := w.reports.LoadSelection(ctx, args.Reports)
	if err != nil {
		return MutationScore{}, nil, fmt.Errorf("load the run's selection: %w", err)
	}

	partial, err := w.reports.LoadPartial(ctx, args.Reports)
	if err != nil {
		return MutationScore{}, nil, fmt.Errorf("load the partial run: %w", err)
	}

	funcs := w.funcCache(ctx, args.Stats)

	summary, err := summarizeScope(reports, args, selection, funcs, cmp.Or(funcs, w.funcCache(ctx, namesShown(args))))
	if err != nil {
		return MutationScore{}, nil, err
	}

	summary.Score.stoppedEarly(partial)

	scope := viewScope{args: args, diff: selection.Diff != ""}

	if err := w.writeViews(ctx, scope, summary); err != nil {
		return MutationScore{}, nil, err
	}

	shapeSummary(&summary, args)

	if err := w.displayView(ctx, scope, summary); err != nil {
		return MutationScore{}, nil, err
	}

	return summary.Score, scope.thresholds().Err(summary.Score), nil
}

// summarizeScope summarizes the reports of a scope: per file, with the
// changed lines named in the score of a --diff run's reports, survivors per
// line when asked for, and a hint when there are none.
func summarizeScope(reports pkg.FileSpill[m.Report], args ViewArgs, selection rpt.Selection, funcs, names *funcCache) (ReportSummary, error) {
	summary, err := summarizeView(reports, summaryOptions{paths: args.Paths, slowest: args.Slowest, funcs: funcs, names: names, timeoutsKilled: args.Thresholds.TimeoutsKilled})
	if err != nil {
		return ReportSummary{}, fmt.Errorf("summarize reports: %w", err)
	}

	if len(summary.Files) == 0 && len(args.Paths) > 0 {
		return ReportSummary{}, WithExitCode(m.ExitNoReports, fmt.Errorf("no reports in %s match %s", args.Reports, joinPaths(args.Paths)))
	}

	if len(summary.Files) == 0 {
		summary.Hint = unmergedReportsHint(args.Reports)
	}

	if selection.Diff != "" {
		summary.Score.Selection = "changed lines since " + selection.Diff
	}

	summary.Score.ChangedTests = selection.ChangedTests

	summary.Scope = args.Scope
	summary.Score = summary.Score.timeoutsKilled(args.Thresholds.TimeoutsKilled)
	summary.Files = summary.Score.Files
	summary.Score.Selection = cmp.Or(args.Scope.Selection, summary.Score.Selection)

	if args.ByLine {
		summary.SurvivorLines = groupByLine(summary.Survivors)
	}

	return summary, nil
}

// viewScope is a view of the reports of one scope: the changed lines of a
// --diff run (diff) or the whole project.
type viewScope struct {
	args ViewArgs
	diff bool
}

// thresholds returns the thresholds to check the scope against: the diff
// ones for the changed lines, the plain ones otherwise, and none when the
// gate leaves the scope out.
func (s viewScope) thresholds() Thresholds {
	switch {
	case !s.args.Gate.checks(s.diff):
		return Thresholds{}
	case s.diff:
		return s.args.DiffThresholds
	default:
		return s.args.Thresholds
	}
}

// unmergedReportsHint points at the reports in dir that report view doesn't
// read: those of shards and of a narrowed run, until gooze report merge. It
// returns "" when there are none.
func unmergedReportsHint(dir m.Path) string {
	shards, _ := findShardDirs(string(dir))
	if len(shards) > 0 {
		names := make([]string, len(shards))
		for i, shard := range shards {
			names[i] = filepath.Base(shard)
		}

		return fmt.Sprintf("found %s but no merged reports; run: gooze report merge -o %s", strings.Join(names, ", "), dir)
	}

	runDir := filepath.Join(string(dir), RunDirName)
	if _, err := os.Stat(runDir); err != nil {
		return ""
	}

	return "the last --diff or --run reports are not merged; see them with: gooze report view -o " + runDir
}

// viewThresholds returns the thresholds to check the viewed reports against
// (see viewScope.thresholds).
func (w *workflow) viewThresholds(ctx context.Context, args ViewArgs) (Thresholds, error) {
	selection, err := w.reports.LoadSelection(ctx, args.Reports)
	if err != nil {
		return Thresholds{}, fmt.Errorf("load the run's selection: %w", err)
	}

	return viewScope{args: args, diff: selection.Diff != ""}.thresholds(), nil
}

// viewAll replays every mutation with its status, as a run displays them.
func (w *workflow) viewAll(ctx context.Context, args ViewArgs) error {
	return w.withTestUI(ctx, func() error {
		slog.Info("Loading mutation test reports", "path", args.Reports)

		reports, err := w.loadReports(ctx, args.Reports)
		if err != nil {
			return err
		}

		defer closeSpill("reports", reports)

		include := func(source rpt.Source) bool { return matchesPaths(source, args.Paths) }
		total := 0

		if err := rangeViewItems(reports, include, func(m.Mutation, m.Result) { total++ }); err != nil {
			return fmt.Errorf("count view items: %w", err)
		}

		score, err := scoreReports(reports, include)
		if err != nil {
			return fmt.Errorf("calculate mutation score: %w", err)
		}

		score = score.timeoutsKilled(args.Thresholds.TimeoutsKilled)

		slog.Info("Calculated mutation score", "score", score.Score(), "reportsCount", reports.Len(), "mutationsCount", total)
		w.progress.DisplayUpcomingTestsInfo(ctx, total)

		if err := rangeViewItems(reports, include, func(mutation m.Mutation, result m.Result) {
			w.progress.DisplayStartingTestInfo(ctx, mutation, 0)
			w.progress.DisplayCompletedTestInfo(ctx, mutation, result)
		}); err != nil {
			return fmt.Errorf("display view items: %w", err)
		}

		w.progress.DisplayMutationScore(ctx, score)

		thresholds, err := w.viewThresholds(ctx, args)
		if err != nil {
			return err
		}

		return thresholds.Err(score)
	})
}

// loadReports loads the reports in dir, explaining a missing directory.
func (w *workflow) loadReports(ctx context.Context, dir m.Path) (pkg.FileSpill[m.Report], error) {
	reports, err := w.reports.LoadSpillReports(ctx, dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, noReportsError(dir)
	}

	if err != nil {
		slog.Error("Failed to load reports", "error", err, "path", dir)
		return nil, fmt.Errorf("load reports: %w", err)
	}

	return reports, nil
}

func joinPaths(paths []m.Path) string {
	parts := make([]string, 0, len(paths))
	for _, p := range paths {
		parts = append(parts, string(p))
	}

	return strings.Join(parts, " ")
}

func noReportsError(dir m.Path) error {
	return WithExitCode(m.ExitNoReports, fmt.Errorf("no reports directory at %s; run `gooze run` first, or pass -o with the reports directory", dir))
}

// summaryOptions shape what summarizeView collects.
type summaryOptions struct {
	paths   []m.Path   // the reports to count, all when empty
	slowest int        // how many slowest mutants to list
	funcs   *funcCache // names functions for --stats; nil without
	names   *funcCache // names pseudo-tested functions; nil leaves them unnamed
	// timeoutsKilled counts timed-out mutations as killed in the statistics,
	// as threshold.timeouts: killed does in the score.
	timeoutsKilled bool
}

// summarizeView counts the results of the reports matching opts.paths per
// file and collects their survivors, the slowest mutants and the statistics.
func summarizeView(reports pkg.FileSpill[m.Report], opts summaryOptions) (ReportSummary, error) {
	view := viewTally{files: map[string]*FileSummary{}, slowest: opts.slowest, funcs: opts.funcs, timeoutsKilled: opts.timeoutsKilled, bodies: map[bodyKey]*bodyTally{}}

	err := reports.Range(func(_ uint64, report m.Report) error {
		if matchesPaths(report.Source, opts.paths) {
			view.add(report)
		}

		return nil
	})
	if err != nil {
		return ReportSummary{}, err
	}

	summary := view.summary

	for _, key := range slices.Sorted(maps.Keys(view.files)) {
		summary.Files = append(summary.Files, *view.files[key])
	}

	summary.Score.Files = summary.Files

	sortByLocation(summary.Survivors)
	sortByLocation(summary.BuildErrors)

	summary.PseudoTested = view.pseudoTested(opts.names)

	if opts.funcs != nil {
		summary.Stats = view.stats.stats(weakestFunctions)
	}

	return summary, nil
}

// viewTally collects a view's summary report by report.
type viewTally struct {
	summary ReportSummary
	files   map[string]*FileSummary
	stats   statsTally
	slowest int
	funcs   *funcCache // nil: no --stats
	// timeoutsKilled counts timed-out mutations as killed in the statistics.
	timeoutsKilled bool
	// bodies counts the body mutants of each function, by its place.
	bodies map[bodyKey]*bodyTally
}

// bodyKey places a function's body mutants: their file and line.
type bodyKey struct {
	path string
	line int
}

// bodyTally counts a function's body mutants and those that survived.
type bodyTally struct {
	source          rpt.Source
	total, survived int
}

// add counts report in its file, the score, the failures, the slowest
// mutants and, with --stats, its package and function.
func (v *viewTally) add(report m.Report) {
	key := report.Source.Key()

	file, ok := v.files[key]
	if !ok {
		file = &FileSummary{Path: key}
		v.files[key] = file
	}

	counts := summarizeReport(report)
	file.Merge(counts)
	v.summary.Score.Merge(counts)

	change := firstChange(report)
	survivors, buildErrors := reportFailures(report, change)
	v.summary.Survivors = append(v.summary.Survivors, survivors...)
	v.summary.BuildErrors = append(v.summary.BuildErrors, buildErrors...)

	// A killed mutant's report holds no diff; older reports no line.
	line := cmp.Or(report.Line, change.Line)
	for _, mutant := range timedMutants(report, line) {
		v.summary.Slowest = keepSlowest(v.summary.Slowest, mutant, v.slowest)
	}

	if v.funcs != nil {
		counts.TimeoutsKilled = v.timeoutsKilled
		v.stats.add(key, v.funcs.name(report.Source, line), counts)
	}

	v.addBodies(report, key, line)
}

// addBodies counts the body mutants of report, placed at line of key.
func (v *viewTally) addBodies(report m.Report, key string, line int) {
	outcomes := report.Result[mgen.Body]
	if len(outcomes) == 0 {
		return
	}

	tally, ok := v.bodies[bodyKey{key, line}]
	if !ok {
		tally = &bodyTally{source: report.Source}
		v.bodies[bodyKey{key, line}] = tally
	}

	for _, outcome := range outcomes {
		tally.total++

		if outcome.Status == rpt.Survived {
			tally.survived++
		}
	}
}

// pseudoTested returns the functions every body mutant of survived, named
// by names when it isn't nil, sorted by place.
func (v *viewTally) pseudoTested(names *funcCache) []PseudoTested {
	var functions []PseudoTested

	for key, tally := range v.bodies {
		// Equivalent mutant: survivors are among the mutants, so < is !=.
		if tally.survived < tally.total { //gooze:ignore comparison
			continue
		}

		function := PseudoTested{Path: key.path, Line: key.line, Mutants: tally.total}
		if names != nil {
			function.Function = names.name(tally.source, key.line)
		}

		functions = append(functions, function)
	}

	slices.SortFunc(functions, func(a, b PseudoTested) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line))
	})

	return functions
}

// writeViews writes summary to each of args.Writes.
func (w *workflow) writeViews(ctx context.Context, scope viewScope, summary ReportSummary) error {
	for _, write := range scope.args.Writes {
		if err := w.writeView(ctx, scope, write, summary); err != nil {
			return err
		}
	}

	return nil
}

// shapeSummary applies the view's output settings to summary: a brief
// summary, the top files, the lines listed per file and collapsible sections.
func shapeSummary(summary *ReportSummary, args ViewArgs) {
	summary.Brief, summary.Sections, summary.MaxPerFile = args.Summary, args.Sections, args.MaxPerFile
	if args.Top > 0 && args.Top < len(summary.Files) {
		summary.HiddenFiles = len(summary.Files) - args.Top
		summary.Files = topFiles(summary.Files, args.Top)
	}
}

// topFiles returns the n files of files with the most mutations that count
// against the score (survived, not covered, timed out or skipped), ties by
// path. files keeps its order.
func topFiles(files []FileSummary, n int) []FileSummary {
	against := func(file FileSummary) int {
		return file.Survived + file.NotCovered + file.Timeout + file.Skipped
	}

	ranked := slices.SortedStableFunc(slices.Values(files), func(a, b FileSummary) int {
		return cmp.Or(cmp.Compare(against(b), against(a)), cmp.Compare(a.Path, b.Path))
	})

	return ranked[:n]
}

func sortByLocation(survivors []Survivor) {
	slices.SortStableFunc(survivors, func(a, b Survivor) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Mutagen, b.Mutagen))
	})
}

// reportFailures returns the not killed mutations of a report, located by the
// first change in its diff: the scored ones, and those that did not build.
func reportFailures(report m.Report, change rpt.Change) (survivors, buildErrors []Survivor) {
	for _, mutationType := range sortedResultTypes(report.Result) {
		for _, entry := range report.Result[mutationType] {
			// A switch, not ==, which would add equivalent mutants: Killed is
			// the lowest status and Equivalent the highest.
			switch entry.Status { //nolint:exhaustive // the others are failures
			case rpt.Killed, rpt.Equivalent:
				// Equivalent: no test could kill it, so it is no survivor.
				continue
			}

			failure := Survivor{
				Path:       report.Source.Key(),
				Line:       change.Line,
				Mutagen:    mutationType.Name,
				Status:     entry.Status,
				Original:   strings.TrimSpace(change.Original),
				Mutated:    strings.TrimSpace(change.Mutated),
				MutationID: entry.MutationID,
			}

			if entry.Status == rpt.Error {
				buildErrors = append(buildErrors, failure)
			} else {
				survivors = append(survivors, failure)
			}
		}
	}

	return survivors, buildErrors
}

// matchesPaths reports whether source matches any of the patterns, which read
// like `gooze run` arguments: "./..." matches every file, "dir/..." files under
// dir, "dir" files directly in dir and "dir/file.go" that file. Relative
// patterns match the module-relative path stored in reports, absolute ones the
// absolute path. No patterns match every source.
func matchesPaths(source rpt.Source, patterns []m.Path) bool {
	if len(patterns) == 0 {
		return true
	}

	if source.Origin == nil {
		return false
	}

	return slices.ContainsFunc(patterns, func(pattern m.Path) bool {
		return matchesPattern(*source.Origin, string(pattern))
	})
}

func matchesPattern(origin rpt.File, pattern string) bool {
	target := origin.ShortPath
	if filepath.IsAbs(pattern) {
		target = origin.FullPath
	}

	if target == "" {
		return false
	}

	pattern = filepath.ToSlash(pattern)
	target = path.Clean(filepath.ToSlash(target))

	dir, recursive := strings.CutSuffix(pattern, "/...")
	if pattern == "..." {
		dir, recursive = ".", true
	}

	dir = path.Clean(dir)

	switch {
	case recursive:
		return dir == "." || target == dir || strings.HasPrefix(target, dir+"/")
	default:
		return target == dir || path.Dir(target) == dir
	}
}

// rangeViewItems calls fn with one mutation and its result for every entry in
// the reports include accepts, in a deterministic order, without collecting
// them.
func rangeViewItems(reports pkg.FileSpill[m.Report], include func(rpt.Source) bool, fn func(m.Mutation, m.Result)) error {
	return reports.Range(func(_ uint64, report m.Report) error {
		if !include(report.Source) {
			return nil
		}

		for _, mutationType := range sortedResultTypes(report.Result) {
			for _, entry := range report.Result[mutationType] {
				mutation := m.Mutation{ID: entry.MutationID, Source: report.Source, Type: mutationType}
				// Equivalent mutants: Killed is the lowest status.
				if entry.Status != rpt.Killed && report.Diff != nil { //gooze:ignore comparison
					mutation.DiffCode = *report.Diff
				}

				fn(mutation, m.Result{mutationType: {entry}})
			}
		}

		return nil
	})
}

// sortedResultTypes returns the mutation types in a result, ordered by name then
// version, so view output is deterministic.
func sortedResultTypes(result m.Result) []mgen.Type {
	return slices.SortedFunc(maps.Keys(result), func(a, b mgen.Type) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Version, b.Version))
	})
}

// timedMutants returns the mutants of report, placed at line, whose tests
// ran, with their time.
func timedMutants(report m.Report, line int) []SlowMutant {
	var timed []SlowMutant

	for _, mutagen := range sortedResultTypes(report.Result) {
		for _, outcome := range report.Result[mutagen] {
			// Equivalent mutant: a duration is never negative, so > 0 is != 0.
			if outcome.Duration > 0 { //gooze:ignore comparison
				timed = append(timed, SlowMutant{Path: report.Source.Key(), Line: line, Mutagen: mutagen.Name, MutationID: outcome.MutationID, Duration: outcome.Duration})
			}
		}
	}

	return timed
}

// keepSlowest adds mutant to slowest, the n slowest mutants so far, slowest
// first, ties by place, mutagen and mutation ID, and keeps n of them.
func keepSlowest(slowest []SlowMutant, mutant SlowMutant, n int) []SlowMutant {
	at, _ := slices.BinarySearchFunc(slowest, mutant, compareSlow)

	return slices.Insert(slowest, at, mutant)[:min(n, len(slowest)+1)]
}

// compareSlow orders the slower mutant first, then by place, mutagen and
// mutation ID.
func compareSlow(a, b SlowMutant) int {
	return cmp.Or(cmp.Compare(b.Duration, a.Duration), strings.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line),
		strings.Compare(a.Mutagen, b.Mutagen), strings.Compare(a.MutationID, b.MutationID))
}

// firstChange returns the first change of report's diff, which places its
// mutant, or a zero change without one.
func firstChange(report m.Report) rpt.Change {
	if report.Diff != nil {
		if changes := rpt.DiffChanges(*report.Diff); len(changes) > 0 {
			return changes[0]
		}
	}

	return rpt.Change{}
}

// namesShown reports whether a view of args shows the names of pseudo-tested
// functions: a full text summary on Output, or a text file written besides.
func namesShown(args ViewArgs) bool {
	if !args.Summary && slices.Contains([]ViewFormat{"", FormatText, FormatGitHub}, args.Format) {
		return true
	}

	// Equivalent mutant: text sorts last of the formats, so == is >=.
	return slices.ContainsFunc(args.Writes, func(write ReportWrite) bool { return write.Format == FormatText }) //gooze:ignore comparison
}
