package domain

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// DefaultMutations defines the default set of mutation types to generate.
var DefaultMutations = mgen.Defaults()

// ShardDirPrefix is the directory name prefix used when storing sharded reports.
const ShardDirPrefix = "shard_"

// EstimateArgs contains the arguments for estimating mutations.
type EstimateArgs struct {
	Paths    []m.Path
	Exclude  []string
	UseCache bool
	Reports  m.Path
	// Diff is a git ref; when set, only lines changed since its merge base
	// with HEAD are mutated. Empty mutates everything in scope.
	Diff string
	// DiffTests is what a changed test file does to the diff scope of the
	// source it tests; empty is DiffTestsFile.
	DiffTests DiffTests
	// Run is a regular expression, as for go test -run; when set, only
	// functions whose name or Type.Name matches are mutated.
	Run string
	// Mutagens narrows the run to these mutagens (--mutagens; items may be
	// comma-separated), so it writes its reports apart from the main ones.
	Mutagens []string
	// ProjectMutagens are the mutagens of the project's full run (run.mutagens);
	// empty means DefaultMutations. They don't narrow the run.
	ProjectMutagens []string
	// AllReplacements generates the comparison replacements that others
	// subsume too (mutagen.comparison.subsumption: false).
	AllReplacements bool
	// EnumBounds skips the comparison mutants that are equivalent when an
	// enum's lowest and highest constants bound its type (mutagen.comparison.enum_bounds).
	EnumBounds bool
	// Arid selects the arid code that isn't mutated (arid.enabled,
	// arid.rules, arid.calls).
	Arid AridOptions
	// GoCache is where the go command caches its builds: the mutants', and
	// those generating mutants needs (the type checks of their packages).
	GoCache GoCache
	// BuildTags are the build tags of the -tags in run.test_flags (see
	// TestFlagTags): the files they select are the ones mutated. Nil leaves
	// the selection to GOFLAGS.
	BuildTags []string
}

// mutationOptions returns the options of the mutations args generates.
func (a EstimateArgs) mutationOptions() MutationOptions {
	return MutationOptions{EnumBounds: a.EnumBounds, Arid: a.Arid, AllReplacements: a.AllReplacements}
}

// TestArgs contains the arguments for running mutation tests.
type TestArgs struct {
	EstimateArgs
	Reports         m.Path
	Threads         int
	ShardIndex      int
	TotalShardCount int
	MutationTimeout time.Duration
	CoverageProfile m.Path
	// CoverageConditions reports the mutants of a condition as not covered
	// when the profile shows the code it guards never ran.
	CoverageConditions bool
	// Workspace selects how mutants are built: through -overlay in the project
	// (the default) or in a per-worker deep copy of it.
	Workspace WorkspaceMode
	// Thresholds are the minimum scores the run must reach. A shard doesn't
	// check them: report merge does, on all the results.
	Thresholds Thresholds
	// FailFast is when the run stops early; empty is FailFastOff.
	FailFast FailFast
	// TestFlags are extra go test flags (see ParseTestFlags), for the tests
	// of every mutant and the build cache prewarm.
	TestFlags      []string
	MutationMemory int64
	MutationDisk   int64
	// BaselineRuns is how many times each package's tests run without any
	// mutation before its mutants; below 1 is 1.
	BaselineRuns int
	// Flaky is what a run does with tests that fail in some baseline runs.
	Flaky FlakyPolicy
	// TestSelection is which tests run against a mutant.
	TestSelection TestSelection
	// TimeoutRetries is how many times a mutant that timed out is tested
	// again before it counts as a timeout.
	TimeoutRetries int
	// TimeoutFactor derives each package's mutant timeout from how long its
	// tests take without a mutation, rebuilt as a mutant's are: this many
	// times as long, times the workers (Threads), at least 30s and at most
	// MutationTimeout (run.timeout_factor). 0 keeps MutationTimeout.
	TimeoutFactor int
	// DiffCoverage reports, in a --diff run, mutants on changed lines no
	// test runs as not covered without testing them, after one coverage run
	// of each package's tests (run.diff_coverage).
	DiffCoverage bool
}

// ViewArgs contains the arguments for viewing mutation test reports.
type ViewArgs struct {
	Reports m.Path
	// Paths limits the view to matching sources, see matchesPaths. Empty means
	// every source.
	Paths []m.Path
	// All lists every mutation with its status instead of a per-file summary.
	All bool
	// ByLine has the text summary list the survivors per line of a file.
	ByLine bool
	// Summary leaves the survivors and build errors out of the text summary.
	Summary bool
	// Top limits the text summary's table to the files with the most
	// mutations against the score; 0 lists every file.
	Top int
	// Slowest lists the n mutants whose tests took the longest; 0 none.
	Slowest int
	// Stats adds statistics per package and function to the text summary.
	Stats bool
	// Sections wraps the text summary's long parts in collapsible CI log
	// sections.
	Sections bool
	// MaxPerFile is how many lines with survivors the text summary and the
	// GitHub annotations list per file; 0 lists them all. The other formats
	// and the gates take every survivor.
	MaxPerFile int
	// Thresholds are the minimum scores of the viewed reports.
	Thresholds Thresholds
	// DiffThresholds replace Thresholds when the reports are a --diff run's,
	// as they do for gooze run --diff.
	DiffThresholds Thresholds
	// Format selects how survivors are written to Output: as text in the
	// summary (the default), as GitHub annotations before it, or as SARIF
	// instead of it.
	Format ViewFormat
	Output io.Writer
	// PathPrefix is prepended to report paths in GitHub and SARIF output to
	// make them relative to the repository root.
	PathPrefix string
	// ToolVersion is gooze's version, recorded in SARIF output.
	ToolVersion string
	// Scope names the scope when a merge shows two.
	Scope ReportScope
	// Gate picks the scope whose thresholds decide the exit code; the
	// zero value is GateAuto.
	Gate Gate
	// DiffScore, when set, is the changed lines' score that a metrics report
	// of the whole project adds as gooze_diff_*, for a merge of both scopes.
	DiffScore *rpt.Summary
	// Writes are the report files written besides Output, each in its
	// format, from the same load of the reports. A text file holds the whole
	// summary: Summary, Top, MaxPerFile and Sections shape only Output.
	Writes []ReportWrite
}

// Gate is the scope whose thresholds decide exit code 3: the changed lines
// of a --diff run, or the whole project.
type Gate string

const (
	// GateAuto gates every scope shown, each on its own thresholds: the
	// scope of the reports, or both with --scope diff,total.
	GateAuto Gate = "auto"
	// GateDiff gates only on the changed lines.
	GateDiff Gate = "diff"
	// GateTotal gates only on the whole project.
	GateTotal Gate = "total"
	// GateNone reports every scope, and none fails.
	GateNone Gate = "none"
)

// checks reports whether g gates on the changed lines (diff) or the whole
// project.
func (g Gate) checks(diff bool) bool {
	switch g {
	case GateDiff:
		return diff
	case GateTotal:
		return !diff
	case GateNone:
		return false
	default:
		return true
	}
}

// ReportWrite is a report file a view or merge writes in Format.
type ReportWrite struct {
	Format ViewFormat
	Output io.Writer
}

// MergeArgs contains the arguments for merging sharded mutation test reports.
type MergeArgs struct {
	Reports m.Path
	// View is how the merged reports are shown and written, as report view
	// does; its Reports, Paths, All and thresholds are set by the merge.
	View ViewArgs
	// Scopes reports both scopes: it merges the --diff shards in the run
	// dir and shows the changed lines, then folds them into the base, keeps
	// the merged run dir and shows the whole project.
	Scopes bool
	// DiffWrites are the report files of the changed lines' scope.
	DiffWrites []ReportWrite
	// Thresholds are the minimum scores of the merged reports.
	Thresholds Thresholds
	// DiffThresholds replace Thresholds when the shards are a --diff run's.
	DiffThresholds Thresholds
}

// Workflow defines the interface for the mutation testing workflow.
type Workflow interface {
	Estimate(ctx context.Context, args EstimateArgs) error
	// Ignored lists the mutants that //gooze:ignore directives keep from
	// being tested.
	Ignored(ctx context.Context, args IgnoredArgs) error
	Test(ctx context.Context, args TestArgs) error
	View(ctx context.Context, args ViewArgs) error
	Merge(ctx context.Context, args MergeArgs) error
}

type workflow struct {
	reports      ReportStore
	sources      SourceFSAdapter
	progress     Reporter
	orchestrator Orchestrator
	mutagen      Mutagen
	changes      ChangeDetector   // nil disables diff mode
	buildCache   BuildCache       // nil leaves mutant builds in the shared cache
	buildEnv     BuildEnvironment // receives the environment buildCache returns
	testCommand  TestCommand      // receives a run's go test flags, or nil
	buildTags    BuildTags        // receives a run's build tags, or nil
}

// NewWorkflow creates a new Workflow instance with the provided dependencies.
func NewWorkflow(
	fsAdapter SourceFSAdapter,
	reportStore ReportStore,
	reporter Reporter,
	orchestrator Orchestrator,
	mutagen Mutagen,
	opts ...WorkflowOption,
) Workflow {
	w := &workflow{
		sources:      fsAdapter,
		reports:      reportStore,
		progress:     reporter,
		orchestrator: orchestrator,
		mutagen:      mutagen,
	}

	for _, opt := range opts {
		opt(w)
	}

	return w
}

func (w *workflow) Estimate(ctx context.Context, args EstimateArgs) error {
	w.setBuildTags(args)

	if err := w.progress.StartEstimate(ctx); err != nil {
		slog.Error("Failed to start workflow UI", "error", err)
		return err
	}

	_, closeCache, err := w.prepareBuildCache(ctx, args.GoCache)
	if err != nil {
		w.progress.Close(ctx)

		return err
	}

	estimation, err := w.estimateMutations(ctx, args)

	closeCache()

	if err != nil {
		w.progress.Close(ctx)
		slog.Error("Failed to estimate mutations", "error", err)

		return fmt.Errorf("estimate mutations: %w", err)
	}

	if err := w.progress.DisplayEstimation(ctx, estimation, nil); err != nil {
		w.progress.Close(ctx)
		slog.Error("Failed to display estimation", "error", err)

		return fmt.Errorf("display: %w", err)
	}

	// Wait for UI to be closed by user (press 'q')
	w.progress.Wait(ctx)
	w.progress.Close(ctx)

	return nil
}

func (w *workflow) Test(ctx context.Context, args TestArgs) error {
	started := time.Now()

	return w.withTestUI(ctx, func() error {
		slog.Info("Starting mutation testing", "threads", args.Threads, "shardIndex", args.ShardIndex, "totalShardCount", args.TotalShardCount, "testFlags", args.TestFlags)

		w.setBuildTags(args.EstimateArgs)

		if w.testCommand != nil {
			w.testCommand.SetTestFlags(args.TestFlags)
			w.testCommand.SetMemoryLimit(args.MutationMemory)
			w.testCommand.SetDiskLimit(args.MutationDisk)
		}

		w.progress.DisplayConcurrencyInfo(ctx, args.Threads, args.ShardIndex, args.TotalShardCount)

		// Before the sources are scanned: generating mutants builds too.
		env, closeCache, err := w.prepareBuildCache(ctx, args.GoCache)
		if err != nil {
			return err
		}

		defer closeCache()

		sources, sel, err := w.testSources(ctx, args.EstimateArgs)
		if err != nil {
			return err
		}

		defer sources.close()

		reportsDir, err := w.prepareReportsDir(ctx, args, sel, sources)
		if err != nil {
			return err
		}

		if err := w.prewarmBuildCache(ctx, args.GoCache, env, args.TestFlags, sources.changed); err != nil {
			return err
		}

		return w.testAndFinalize(ctx, args, sel, reportsDir, sources, started)
	})
}

// testAndFinalize tests the mutations of the changed sources and saves and
// scores the results. An interrupted run saves the results of the mutants it
// finished and returns the interruption.
func (w *workflow) testAndFinalize(ctx context.Context, args TestArgs, sel Selection, reportsDir m.Path, sources sourceSet, started time.Time) error {
	stored, err := w.storedReports(ctx, args, sel, sources)
	if err != nil {
		return err
	}

	defer closeSpill("stored reports", stored)

	cached, err := w.cachedSelection(ctx, args, sel, sources)
	if err != nil {
		return err
	}

	defer closeSpill("cached reports", cached)

	resumed, err := resumeFrom(stored, sel, sources)
	if err != nil {
		return err
	}

	include := func(mutation m.Mutation) bool {
		return inShard(mutation.ID, args.ShardIndex, args.TotalShardCount) && !resumed.has(mutation)
	}

	mutations, total, err := w.generateMutations(ctx, sources.changed, include, sel)
	if err != nil {
		slog.Error("Failed to generate mutations", "error", err)
		return fmt.Errorf("generate mutations: %w", err)
	}

	defer closeSpill("mutations", mutations)

	w.progress.DisplayUpcomingTestsInfo(ctx, total)

	run := testedRun{mutations: mutations, planned: total, stored: stored, cached: cached, resumed: resumed, started: started}

	untested, err := w.testMutations(ctx, args, sel, sources, &run)
	if err != nil {
		return err
	}

	slog.Info("Completed mutation tests", "reportsCount", run.reports.Len(), "interrupted", run.interrupted, "failFast", run.failFast)

	return untestedErr(w.finishRun(ctx, args, sel, reportsDir, sources, run), untested)
}

// testMutations tests run's mutations and records the results in run.
func (w *workflow) testMutations(ctx context.Context, args TestArgs, sel Selection, sources sourceSet, run *testedRun) (*untestedPackages, error) {
	gate, err := w.loadCoverage(ctx, args.CoverageProfile)
	if err != nil {
		slog.Error("Failed to load coverage profile", "error", err)
		return nil, fmt.Errorf("load coverage profile: %w", err)
	}

	gate.Conditions = args.CoverageConditions

	// Fail-fast cancels runCtx with its verdict; an interruption cancels ctx.
	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	watch, err := w.failFastWatch(args, run.mutations, run.stored, run.cached, run.resumed, sources, stop)
	if err != nil {
		return nil, fmt.Errorf("plan fail-fast: %w", err)
	}

	if watch == nil {
		runCtx = ctx
	}

	checks := newTestChecks(args.baselinePolicy(), args.TestSelection, args.Workspace).withDiffCoverage(args.mapsDiffCoverage())

	schemata := newSchemataCache(ctx, args.Workspace, w.sources, w.orchestrator, run.mutations, gate)
	defer schemata.Close()

	testing := time.Now()
	reports, collected, err := w.testReports(runCtx, run.mutations, gate, sel, args.Threads, mutantLimits{timeout: args.MutationTimeout, retries: args.TimeoutRetries}, args.Workspace, watch, checks, schemata)

	if reports == nil {
		slog.Error("Failed to run mutation tests", "error", err)
		return nil, fmt.Errorf("run mutation tests: %w", err)
	}

	run.reports = reports
	run.spillErr = err
	run.timing = collected.timing.timing
	run.flaky = checks.skipped()
	run.timing.Testing = time.Since(testing)
	// The run was interrupted when it returns results on a canceled context.
	run.interrupted = ctx.Err() != nil || err != nil

	if !run.interrupted {
		run.failFast = watch.actedOn()
		run.stop = context.Cause(runCtx)
	}

	return &collected.untested, nil
}

// untestedErr returns the error a run ends with: failing tests outrank a
// gate's verdict (exit 3), since the score leaves out the packages whose
// mutants weren't tested, and any other error outranks both.
func untestedErr(err error, untested *untestedPackages) error {
	var verdict *m.CodedError
	if err != nil && (!errors.As(err, &verdict) || verdict.Code != m.ExitBelowThreshold) {
		return err
	}

	if failing := untested.err(); failing != nil {
		return failing
	}

	return err
}

// finishRun saves and scores the run's results. An interrupted run saves them
// on a cancellation-free context and then returns the interruption.
func (w *workflow) finishRun(ctx context.Context, args TestArgs, sel Selection, reportsDir m.Path, sources sourceSet, run testedRun) error {
	if !run.interrupted {
		return w.finalizeReports(ctx, args, sel, reportsDir, sources, run)
	}

	if err := w.finalizeReports(context.WithoutCancel(ctx), args, sel, reportsDir, sources, run); err != nil {
		return err
	}

	return fmt.Errorf("run mutation tests: %w", cmp.Or(run.spillErr, ctx.Err()))
}

// prepareReportsDir returns the directory the run writes to. A full run first
// drops the stored reports of deleted sources; a narrowed run leaves the main
// reports alone and starts its own directory afresh.
func (w *workflow) prepareReportsDir(ctx context.Context, args TestArgs, sel Selection, sources sourceSet) (m.Path, error) {
	reportsDir, err := runReportsDir(args, sel)
	if err != nil || sel.Narrowed() {
		return reportsDir, err
	}

	return reportsDir, w.cleanDeleted(ctx, args.Reports, args.Sharded(), sources.deleted)
}

// cleanDeleted drops the stored reports of deleted sources from base. A shard
// writes to its own dir inside base, so base's index is rebuilt for it here.
func (w *workflow) cleanDeleted(ctx context.Context, base m.Path, sharded bool, deleted pkg.FileSpill[rpt.Source]) error {
	// Equivalent: Len is never negative, so == 0 is <= 0.
	if deleted == nil || deleted.Len() == 0 { //gooze:ignore comparison
		return nil
	}

	if err := w.reports.CleanReports(ctx, base, deleted); err != nil {
		slog.Error("Failed to clean reports for deleted sources", "error", err)
		return fmt.Errorf("clean reports: %w", err)
	}

	if !sharded {
		return nil
	}

	return w.regenerateIndex(ctx, base)
}

// generateMutations generates every mutation of the given sources once,
// keeping those include accepts and sel selects, and spills them so the test
// pass can replay them without regenerating or holding them in memory.
func (w *workflow) generateMutations(ctx context.Context, sources pkg.FileSpill[rpt.Source], include func(m.Mutation) bool, sel Selection) (pkg.FileSpill[m.Mutation], int, error) {
	var total int

	mutations, err := pkg.NewFileSpill[m.Mutation]()
	if err != nil {
		return nil, total, fmt.Errorf("create mutations spill: %w", err)
	}

	// A run reports the equivalent mutants too.
	opts := sel.Options
	opts.Equivalent = true

	err = sources.Range(func(_ uint64, source rpt.Source) error {
		return w.streamMutations(ctx, source, opts, func(mutation m.Mutation) error {
			if (include != nil && !include(mutation)) || !sel.Includes(mutation) {
				return nil
			}

			total++

			return mutations.Append(mutation)
		}, sel.Types()...)
	})
	if err != nil {
		closeSpill("mutations", mutations)
		return nil, total, err
	}

	return mutations, total, nil
}

func closeSpill[T any](name string, spill pkg.FileSpill[T]) {
	if spill == nil {
		return
	}

	if err := spill.Close(); err != nil {
		slog.Error("Failed to close spill", "spill", name, "error", err)
	}
}

// finalizeReports replaces previous reports for the tested sources with the
// run's, regenerates the reports index and displays the run's score. The
// thresholds are not checked on an interrupted run.
func (w *workflow) finalizeReports(ctx context.Context, args TestArgs, sel Selection, reportsDir m.Path, sources sourceSet, run testedRun) error {
	defer closeSpill("tested reports", run.reports)

	reports, err := completeReports(run)
	if err != nil {
		return fmt.Errorf("complete reports: %w", err)
	}

	defer closeSpill("reports", reports)

	// Read before the save replaces them.
	run.since = sinceStored(run, args.Thresholds.TimeoutsKilled)

	if err := w.saveReports(ctx, sel, reportsDir, sources, reports); err != nil {
		return err
	}

	score, err := w.scoreRun(ctx, args, sel, reportsDir, sources, reports, run)
	if err != nil {
		return err
	}

	slog.Info("Calculated mutation score", "score", score.Score(), "cached", score.Cached, "tested", score.Tested)
	w.progress.DisplayMutationScore(ctx, score)

	if score.Interrupted {
		return nil
	}

	// The results so far fail the gate a stop breached; the stop's own
	// verdict counts where no gate is checked.
	if !score.ThresholdsSkipped {
		if err := args.Thresholds.Err(score); err != nil {
			return err
		}
	}

	return codedStop(run.stop)
}

// scoreRun scores the run (see runScore) and records in reportsDir whether it
// stopped before it tested every mutant, so report view and merge can say so.
func (w *workflow) scoreRun(ctx context.Context, args TestArgs, sel Selection, reportsDir m.Path, sources sourceSet, reports pkg.FileSpill[m.Report], run testedRun) (MutationScore, error) {
	score, err := runScore(sel, reportsDir, sources, reports, run)
	if err != nil {
		return MutationScore{}, fmt.Errorf("calculate mutation score: %w", err)
	}

	score = score.timeoutsKilled(args.Thresholds.TimeoutsKilled)
	// Only a run that tested a mutant can have tested stale results again.
	// Equivalent: Tested is never negative, so > 0 is != 0.
	score.CacheReset = sources.cacheReset && score.Tested > 0 //gooze:ignore comparison
	score.Timing = run.timing
	score.Flaky = run.flaky
	score.SinceStored = run.since
	score.Timing.Elapsed = time.Since(run.started)
	score.ChangedTests = sel.Diff.ChangedTests()

	score.ThresholdsSkipped = args.Thresholds.Set() && args.Sharded()
	if args.Sharded() {
		score.Shard = fmt.Sprintf("%d/%d", args.ShardIndex, args.TotalShardCount)
	}

	score.Interrupted = run.interrupted
	score.FailFast = run.failFast

	var partial rpt.Partial

	if run.partial() {
		score.Planned = run.planned
		partial = score.partial()
	}

	if err := w.reports.SavePartial(ctx, reportsDir, partial); err != nil {
		return MutationScore{}, fmt.Errorf("record the partial run: %w", err)
	}

	return score, nil
}

// codedStop returns a fail-fast stop's verdict with exit code 3, or nil.
func codedStop(stop error) error {
	var stopped *FailFastError
	if errors.As(stop, &stopped) {
		return WithExitCode(m.ExitBelowThreshold, stop)
	}

	return stop
}

// saveReports replaces the stored reports of the changed sources with reports
// and regenerates the index; a narrowed run also records its selection.
func (w *workflow) saveReports(ctx context.Context, sel Selection, reportsDir m.Path, sources sourceSet, reports pkg.FileSpill[m.Report]) error {
	if err := w.reports.CleanReports(ctx, reportsDir, sources.changed); err != nil {
		slog.Error("Failed to clean stale reports", "error", err, "path", reportsDir)
		return fmt.Errorf("clean stale reports: %w", err)
	}

	if err := w.reports.SaveReports(ctx, reportsDir, reports); err != nil {
		slog.Error("Failed to save reports", "error", err, "path", reportsDir)
		return fmt.Errorf("save reports: %w", err)
	}

	slog.Debug("Saved reports", "path", reportsDir)

	if err := w.reports.RegenerateIndex(ctx, reportsDir); err != nil {
		slog.Error("Failed to regenerate reports index", "error", err, "path", reportsDir)
		return fmt.Errorf("regenerate index: %w", err)
	}

	slog.Debug("Regenerated reports index", "path", reportsDir)

	if sel.Narrowed() {
		if err := w.reports.SaveSelection(ctx, reportsDir, sel.record()); err != nil {
			slog.Error("Failed to save the run's selection", "error", err, "path", reportsDir)
			return fmt.Errorf("save selection: %w", err)
		}
	}

	return nil
}

// runScore scores a run over every source in its scope: the results tested now
// plus the stored results of unchanged sources. reports are the run's results
// as saved; they include those it resumed and, for a narrowed run or a shard,
// the cached ones (see cachedSelection). A shard scores only its own slice,
// and a narrowed run only its selection; `report merge` scores the whole set.
func runScore(sel Selection, reportsDir m.Path, sources sourceSet, reports pkg.FileSpill[m.Report], run testedRun) (MutationScore, error) {
	score, err := scoreReports(reports, nil)
	if err != nil {
		return MutationScore{}, err
	}

	tested, err := scoreReports(run.reports, nil)
	if err != nil {
		return MutationScore{}, err
	}

	score.Tested = tested.Total
	score.Cached = score.Total - score.Tested

	if sel.Narrowed() {
		score.Selection = sel.Describe()
		score.ReportsDir = reportsDir

		return score, nil
	}

	if run.stored == nil {
		return score, nil
	}

	all, err := reportsInScope(run.stored, reports, sources)
	if err != nil {
		return MutationScore{}, err
	}

	defer closeSpill("reports in scope", all)

	scope, err := scoreReports(all, nil)
	if err != nil {
		return MutationScore{}, err
	}

	scope.Cached = max(scope.Total-score.Tested, 0)
	scope.Tested = score.Tested

	return scope, nil
}

func shardReportsDir(base m.Path, shardIndex int, totalShardCount int) m.Path {
	if totalShardCount <= 1 {
		return base
	}

	return m.Path(filepath.Join(string(base), fmt.Sprintf("%s%d", ShardDirPrefix, shardIndex)))
}

func (w *workflow) Merge(ctx context.Context, args MergeArgs) error {
	base := args.Reports
	slog.Info("Merging sharded mutation test reports", "basePath", base)

	if len(base) == 0 {
		slog.Error("Reports directory path is required but not provided")
		return fmt.Errorf("reports directory path is required")
	}

	if err := w.mergeShardDirs(ctx, base); err != nil {
		return err
	}

	if args.Scopes {
		return w.mergeScopes(ctx, args)
	}

	if err := w.mergeRunReports(ctx, base, false); err != nil {
		slog.Error("Failed to merge the run reports", "error", err, "basePath", base)
		return err
	}

	if err := w.regenerateIndex(ctx, base); err != nil {
		return err
	}

	view := args.View
	view.Reports, view.Paths = base, nil
	view.Thresholds, view.DiffThresholds = args.Thresholds, args.DiffThresholds

	return w.showReports(ctx, view)
}

// mergeShardDirs merges the shard dirs of dir into it, and keeps the
// selection they share.
func (w *workflow) mergeShardDirs(ctx context.Context, dir m.Path) error {
	shardDirs, err := w.findShardDirs(dir)
	if err != nil {
		slog.Error("Failed to find shard directories", "error", err, "basePath", dir)
		return err
	}

	selection, err := w.shardSelection(ctx, shardDirs)
	if err != nil {
		return err
	}

	partial, err := w.shardsPartial(ctx, shardDirs)
	if err != nil {
		return err
	}

	if err := w.mergeShards(ctx, dir, shardDirs); err != nil {
		return err
	}

	// Without shards there is nothing to merge, and no shard selection or
	// partial run to record. Equivalent mutant: a length is never negative.
	if len(shardDirs) == 0 { //gooze:ignore comparison
		return nil
	}

	// The merged reports are partial when a shard's were, and complete
	// otherwise; their results are merged either way.
	if err := w.reports.SavePartial(ctx, dir, partial); err != nil {
		return fmt.Errorf("record the partial run: %w", err)
	}

	if sameSelection(selection, rpt.Selection{}) {
		return nil
	}

	if err := w.reports.SaveSelection(ctx, dir, selection); err != nil {
		return fmt.Errorf("save selection: %w", err)
	}

	return nil
}

// mergeShards moves the shard reports into base and removes the shard dirs.
// shardSelection returns the selection the shards of a narrowed run share, so
// the merged reports keep it, or an error when they differ.
func (w *workflow) shardSelection(ctx context.Context, shardDirs []string) (rpt.Selection, error) {
	var (
		selection rpt.Selection
		previous  string
	)

	for _, dir := range shardDirs {
		shard, err := w.reports.LoadSelection(ctx, m.Path(dir))
		if err != nil {
			return rpt.Selection{}, fmt.Errorf("load the selection of %s: %w", dir, err)
		}

		if previous != "" && !sameSelection(shard, selection) {
			return rpt.Selection{}, fmt.Errorf("shards were run with different selections: %s and %s", previous, dir)
		}

		selection, previous = shard, dir
	}

	return selection, nil
}

// shardsPartial sums the partial runs the shards recorded.
func (w *workflow) shardsPartial(ctx context.Context, shardDirs []string) (rpt.Partial, error) {
	var partial rpt.Partial

	for _, dir := range shardDirs {
		shard, err := w.reports.LoadPartial(ctx, m.Path(dir))
		if err != nil {
			return rpt.Partial{}, fmt.Errorf("load the partial run of %s: %w", dir, err)
		}

		partial.Add(shard)
	}

	return partial, nil
}

func sameSelection(a, b rpt.Selection) bool {
	return a.Diff == b.Diff && a.Base == b.Base && a.Run == b.Run && slices.Equal(a.Mutagens, b.Mutagens)
}

func (w *workflow) mergeShards(ctx context.Context, base m.Path, shardDirs []string) error {
	if err := w.mergeReports(ctx, base, shardDirs); err != nil {
		slog.Error("Failed to merge shard reports", "error", err, "basePath", base)
		return err
	}

	slog.Info("Merged shard reports", "basePath", base)

	return w.removeShardDirs(shardDirs)
}

func (w *workflow) findShardDirs(base m.Path) ([]string, error) {
	shardDirs, err := findShardDirs(string(base))
	if errors.Is(err, os.ErrNotExist) {
		return nil, noReportsError(base)
	}

	if err != nil {
		slog.Error("Failed to find shard directories", "error", err, "basePath", base)
		return nil, fmt.Errorf("find shard directories: %w", err)
	}

	return shardDirs, nil
}

func (w *workflow) regenerateIndex(ctx context.Context, base m.Path) error {
	if err := w.reports.RegenerateIndex(ctx, base); err != nil {
		return fmt.Errorf("regenerate index: %w", err)
	}

	return nil
}

// mergeReports moves the shard reports into base. Baseline reports for sources
// a shard re-tested are removed first, as are baseline reports for files that
// no longer exist when the merge runs inside the project checkout.
func (w *workflow) mergeReports(ctx context.Context, base m.Path, shardDirs []string) error {
	shardReports, err := w.loadShardReports(ctx, shardDirs)
	if err != nil {
		return err
	}

	defer closeSpill("shard reports", shardReports)

	stale, err := w.staleBaselineSources(ctx, base, shardReports)
	if err != nil {
		return err
	}

	defer closeSpill("stale sources", stale)

	if err := w.reports.CleanReports(ctx, base, stale); err != nil {
		return fmt.Errorf("clean superseded reports: %w", err)
	}

	if err := w.reports.SaveReports(ctx, base, shardReports); err != nil {
		slog.Error("Failed to save merged reports", "error", err, "basePath", base)
		return fmt.Errorf("save merged reports: %w", err)
	}

	slog.Debug("Merged reports from shards", "shards", shardReports.Len(), "superseded", stale.Len())

	return w.regenerateIndex(ctx, base)
}

func (w *workflow) loadShardReports(ctx context.Context, shardDirs []string) (pkg.FileSpill[m.Report], error) {
	merged, err := pkg.NewFileSpill[m.Report]()
	if err != nil {
		return nil, fmt.Errorf("create shard reports spill: %w", err)
	}

	for _, shardDir := range shardDirs {
		if err := w.appendReportsFrom(ctx, m.Path(shardDir), merged); err != nil {
			closeSpill("shard reports", merged)
			slog.Error("Failed to load shard reports", "error", err, "shardDir", shardDir)

			return nil, fmt.Errorf("load shard reports from %s: %w", shardDir, err)
		}
	}

	return merged, nil
}

func (w *workflow) appendReportsFrom(ctx context.Context, dir m.Path, into pkg.FileSpill[m.Report]) error {
	reports, err := w.reports.LoadSpillReports(ctx, dir)
	if err != nil {
		return err
	}

	defer closeSpill("reports", reports)

	return reports.Range(func(_ uint64, report m.Report) error {
		return into.Append(report)
	})
}

// staleBaselineSources returns the baseline sources to drop from base: every
// source a shard re-tested, plus, when the merge runs in the project checkout,
// baseline sources whose file no longer exists.
func (w *workflow) staleBaselineSources(ctx context.Context, base m.Path, shardReports pkg.FileSpill[m.Report]) (pkg.FileSpill[rpt.Source], error) {
	stale, err := pkg.NewFileSpill[rpt.Source]()
	if err != nil {
		return nil, fmt.Errorf("create stale sources spill: %w", err)
	}

	addStale := uniqueSourceAppender(stale)

	inCheckout, err := shardSourcesInCheckout(shardReports, addStale)
	if err == nil && inCheckout {
		err = w.rangeBaseline(ctx, base, func(report m.Report) error {
			if sourceFileExists(report.Source) {
				return nil
			}

			return addStale(report.Source)
		})
	}

	if err != nil {
		closeSpill("stale sources", stale)
		return nil, err
	}

	return stale, nil
}

func uniqueSourceAppender(into pkg.FileSpill[rpt.Source]) func(rpt.Source) error {
	seen := make(map[string]struct{})

	return func(source rpt.Source) error {
		key := source.Key()
		if key == "" {
			return nil
		}

		if _, ok := seen[key]; ok {
			return nil
		}

		seen[key] = struct{}{}

		return into.Append(source)
	}
}

// shardSourcesInCheckout passes every shard source to add and reports whether
// all shard sources with a project-relative path resolve from the current
// directory, i.e. the merge runs inside the project checkout.
func shardSourcesInCheckout(shardReports pkg.FileSpill[m.Report], add func(rpt.Source) error) (bool, error) {
	checked, resolvable := false, true

	err := shardReports.Range(func(_ uint64, report m.Report) error {
		if report.Source.Origin != nil && len(report.Source.Origin.ShortPath) > 0 {
			checked = true
			resolvable = resolvable && sourceFileExists(report.Source)
		}

		return add(report.Source)
	})

	return checked && resolvable, err
}

func (w *workflow) rangeBaseline(ctx context.Context, base m.Path, fn func(m.Report) error) error {
	baseline, err := w.reports.LoadSpillReports(ctx, base)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("load existing reports from base: %w", err)
	}

	defer closeSpill("baseline reports", baseline)

	return baseline.Range(func(_ uint64, report m.Report) error {
		return fn(report)
	})
}

func sourceFileExists(source rpt.Source) bool {
	if source.Origin == nil {
		return false
	}

	for _, candidate := range []string{source.Origin.ShortPath, source.Origin.FullPath} {
		if _, err := os.Stat(candidate); err == nil {
			return true
		}
	}

	return false
}

func (w *workflow) removeShardDirs(shardDirs []string) error {
	for _, shardDir := range shardDirs {
		if err := os.RemoveAll(shardDir); err != nil {
			return fmt.Errorf("remove shard directory %s: %w", shardDir, err)
		}
	}

	return nil
}

func findShardDirs(baseDir string) ([]string, error) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}

		return nil, err
	}

	shardDirs := make([]string, 0)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		if !strings.HasPrefix(entry.Name(), ShardDirPrefix) {
			continue
		}

		shardDirs = append(shardDirs, filepath.Join(baseDir, entry.Name()))
	}

	sort.Strings(shardDirs)

	return shardDirs, nil
}

func (w *workflow) withTestUI(ctx context.Context, fn func() error) error {
	slog.Info("Starting workflow in test mode")

	if err := w.progress.StartTest(ctx); err != nil {
		slog.Error("Failed to start workflow in test mode", "error", err)
		return err
	}

	defer func() {
		slog.Info("Closing workflow UI")
		w.progress.Close(ctx)
	}()

	err := fn()
	if err != nil {
		return err
	}

	// Wait for UI to be closed by user (press 'q')
	w.progress.Wait(ctx)

	return nil
}

// sourceSet holds the sources a run or an estimate operates on. Without
// caching every scanned source is changed and deleted is empty.
type sourceSet struct {
	scanned pkg.FileSpill[rpt.Source] // every source in the run's scope
	changed pkg.FileSpill[rpt.Source] // the sources to (re-)test
	deleted pkg.FileSpill[rpt.Source] // stored sources whose files are gone, or nil
	cached  bool                      // whether unchanged sources reuse stored reports
	// cacheReset is set when stored results used another cache key, so
	// their sources are tested again.
	cacheReset bool
}

func (s sourceSet) close() {
	// changed may be scanned itself; closing a spill twice is a no-op.
	closeSpill("scanned sources", s.scanned)
	closeSpill("changed sources", s.changed)
	closeSpill("deleted sources", s.deleted)
}

// resolveSources scans the sources in scope. With caching enabled, unchanged
// files are left out of changed and sources whose files are gone are returned
// as deleted. A file also counts as changed when one of types generates
// mutations for it but its stored reports hold no results of that mutagen,
// such as a mutagen added to gooze after the file was tested. The caller must
// close the set.
func (w *workflow) resolveSources(ctx context.Context, args EstimateArgs, sel Selection) (sourceSet, error) {
	scanned, err := w.scanSources(ctx, args)
	if err != nil {
		return sourceSet{}, err
	}

	if !args.UseCache || len(args.Reports) == 0 {
		return sourceSet{scanned: scanned, changed: scanned}, nil
	}

	changed, deleted, err := w.reports.CheckUpdates(ctx, args.Reports, scanned, w.untested(ctx, args.mutationOptions(), sel.Types(), sel.exactTypes()))
	if err != nil {
		closeSpill("scanned sources", scanned)
		return sourceSet{}, fmt.Errorf("check updates: %w", err)
	}

	reset, err := w.reports.StaleCacheKey(ctx, args.Reports)
	if err != nil {
		closeSpill("scanned sources", scanned)
		sourceSet{changed: changed, deleted: deleted}.close()

		return sourceSet{}, fmt.Errorf("check the cache key: %w", err)
	}

	return sourceSet{scanned: scanned, changed: changed, deleted: deleted, cached: true, cacheReset: reset}, nil
}

// errFound stops a mutation stream at the first mutation.
var errFound = errors.New("found a mutation")

// streamMutations streams the mutations of source with opts, or without them
// when the mutagen can't take options.
func (w *workflow) streamMutations(ctx context.Context, source rpt.Source, opts MutationOptions, fn func(m.Mutation) error, types ...mgen.Type) error {
	if mg, ok := w.mutagen.(MutagenWithOptions); ok {
		return mg.StreamMutationsWith(ctx, source, opts, fn, types...)
	}

	return w.mutagen.StreamMutations(ctx, source, fn, types...)
}

// untested reports whether any of types that a source's stored reports hold
// no results of generates a mutation for it. With exact, results of a mutagen
// outside types also make it untested, so its reports are replaced by ones of
// types alone. A source that can't be read or parsed counts as untested, so
// the run reports the error.
func (w *workflow) untested(ctx context.Context, opts MutationOptions, types []mgen.Type, exact bool) func(rpt.Source, []string) bool {
	return func(source rpt.Source, tested []string) bool {
		if exact && slices.ContainsFunc(tested, func(name string) bool {
			return !slices.ContainsFunc(types, func(t mgen.Type) bool { return t.Name == name })
		}) {
			return true
		}

		missing := slices.DeleteFunc(slices.Clone(types), func(t mgen.Type) bool {
			return slices.Contains(tested, t.Name)
		})
		if len(missing) == 0 {
			return false
		}

		err := w.streamMutations(ctx, source, opts, func(m.Mutation) error { return errFound }, missing...)

		return err != nil
	}
}

// sourceKeys returns the Key of every source in the spill.
func sourceKeys(sources pkg.FileSpill[rpt.Source]) (map[string]struct{}, error) {
	keys := make(map[string]struct{})

	err := sources.Range(func(_ uint64, source rpt.Source) error {
		keys[source.Key()] = struct{}{}
		return nil
	})

	return keys, err
}

// scanSources drains the streaming scanner into a spill.
func (w *workflow) scanSources(ctx context.Context, args EstimateArgs) (pkg.FileSpill[rpt.Source], error) {
	sourceCh, scanErrc := w.sources.Stream(ctx, args.Paths, args.Exclude...)

	sources, err := pkg.NewFileSpill[rpt.Source]()
	if err != nil {
		return nil, fmt.Errorf("create sources spill: %w", err)
	}

	var appendErr error

	for source := range sourceCh {
		if appendErr != nil {
			continue
		}

		appendErr = sources.Append(source)
	}

	scanErr := <-scanErrc

	if err := errors.Join(appendErr, scanErr); err != nil {
		closeSpill("sources", sources)
		return nil, fmt.Errorf("get sources: %w", err)
	}

	return sources, nil
}

// estimateMutations streams sources and mutations and returns per-file counts,
// without ever holding the sources or mutations in memory all at once. Files
// whose stored reports are still valid are listed too, marked as cached.
func (w *workflow) estimateMutations(ctx context.Context, args EstimateArgs) (Estimation, error) {
	sel, err := w.selection(ctx, args)
	if err != nil {
		return Estimation{}, err
	}

	sources, err := w.resolveSources(ctx, args, sel)
	if err != nil {
		return Estimation{}, err
	}

	defer sources.close()

	isCached := func(rpt.Source) bool { return false }

	if sources.cached {
		changed, err := sourceKeys(sources.changed)
		if err != nil {
			return Estimation{}, err
		}

		isCached = func(source rpt.Source) bool {
			_, ok := changed[source.Key()]
			return !ok
		}
	}

	return w.countMutations(ctx, sources.scanned, isCached, sel)
}

// countMutations generates the mutations for the given sources and aggregates
// per-file counts. Mutations are processed one at a time and never retained.
// Only the sources and mutations sel selects are counted.
func (w *workflow) countMutations(ctx context.Context, sources pkg.FileSpill[rpt.Source], isCached func(rpt.Source) bool, sel Selection) (Estimation, error) {
	tally := newEstimateTally(sel)

	err := sources.Range(func(_ uint64, source rpt.Source) error {
		if !sel.InScope(source) {
			return nil
		}

		tally.addSource()

		cached := isCached(source)

		return w.streamMutations(ctx, source, sel.Options, func(mutation m.Mutation) error {
			if sel.Includes(mutation) {
				tally.add(mutation, cached)
			}

			return nil
		}, sel.Types()...)
	})
	if err != nil {
		return Estimation{}, err
	}

	return tally.estimation(), nil
}

// estimateTally accumulates per-file mutation counts for an Estimation.
type estimateTally struct {
	result Estimation
	byKey  map[string]*FileEstimate
	order  []string
}

func newEstimateTally(sel Selection) *estimateTally {
	tally := &estimateTally{byKey: map[string]*FileEstimate{}}

	if sel.Diff != nil {
		info := sel.Diff.Info()
		tally.result.Diff = &info
	}

	if sel.Run != nil {
		tally.result.Run = sel.Run.String()
	}

	for _, t := range sel.Mutagens {
		tally.result.Mutagens = append(tally.result.Mutagens, t.Name)
	}

	return tally
}

// addSource counts a source file in scope of a diff-mode estimate.
func (t *estimateTally) addSource() {
	if t.result.Diff != nil {
		t.result.Diff.Files++
	}
}

func (t *estimateTally) add(mutation m.Mutation, cached bool) {
	t.result.Total++

	if cached {
		t.result.Cached++
	}

	key, path := fileKey(mutation)

	estimate, ok := t.byKey[key]
	if !ok {
		estimate = &FileEstimate{Path: path, Cached: cached}
		t.byKey[key] = estimate
		t.order = append(t.order, key)
	}

	estimate.Count++
}

// estimation returns the counts, with files sorted by path.
func (t *estimateTally) estimation() Estimation {
	estimation := t.result
	estimation.Files = make([]FileEstimate, 0, len(t.order))

	for _, key := range t.order {
		estimation.Files = append(estimation.Files, *t.byKey[key])
	}

	slices.SortFunc(estimation.Files, func(a, b FileEstimate) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), cmp.Compare(a.Count, b.Count))
	})

	return estimation
}

func fileKey(mutation m.Mutation) (string, string) {
	if mutation.Source.Origin == nil {
		return "", ""
	}

	path := mutation.Source.Origin.ShortPath

	key := cmp.Or(mutation.Source.Origin.Hash, path)

	return key, path
}

// inShard reports whether a mutation ID is assigned to the given shard. A
// total below 1 means sharding is disabled and everything is included.
func inShard(id string, shardIndex int, totalShardCount int) bool {
	h := sha256.Sum256([]byte(id))

	return int(binary.BigEndian.Uint32(h[:4]))%max(totalShardCount, 1) == shardIndex
}

// mutationOutcome is the result of testing one mutation, carried over the
// results channel from a worker to the collector.
type mutationOutcome struct {
	mutation m.Mutation
	result   m.Result
	err      error
	// ran is set when a worker ran the mutant's tests, elapsed long; the
	// package's baseline check is not part of it.
	ran     bool
	elapsed time.Duration
	// retried is the part of elapsed spent in attempts that timed out and
	// were run again (run.timeout_retries).
	retried time.Duration
	// dropped is set for a mutant the run was interrupted in: its result is
	// not known.
	dropped bool
}

// testReports runs mutation testing as a fan-out/fan-in channel pipeline:
//
//	dispatcher --> [ per-thread mutation queues ] --> workers --> results --> collector --> FileSpill
//
// The dispatcher streams mutations source-by-source and hands each one to a
// ready worker queue (one queue per configured thread). Each worker owns a
// reusable workspace, tests the mutation, and sends the outcome on the shared
// results channel. A single collector drains results and spills reports to disk.
// Peak memory is bounded by one file's mutations plus the small channel buffers,
// not the whole project's mutations. When a report can't be spilled, the run
// stops and returns the reports spilled so far with the error.
// loadCoverage reads and parses the supplied coverage profile.
func (w *workflow) loadCoverage(ctx context.Context, profile m.Path) (*CoverageIndex, error) {
	if profile == "" {
		return ParseCoverage(nil)
	}

	content, err := w.sources.ReadFile(ctx, profile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", profile, err)
	}

	return ParseCoverage(content)
}

func (w *workflow) testReports(
	ctx context.Context,
	mutations pkg.FileSpill[m.Mutation],
	gate *CoverageIndex, sel Selection, threads int,
	limits mutantLimits, workspace WorkspaceMode,
	watch *failFastWatch, checks *testChecks, schemata *schemataCache,
) (pkg.FileSpill[m.Report], *collectorResult, error) {
	reports, err := newReportSpill()
	if err != nil {
		slog.Error("failed to create reports filespill", "error", err)
		return nil, nil, fmt.Errorf("create reports filespill: %w", err)
	}

	effectiveThreads := max(threads, 1)

	// Unbuffered per-thread queues (count == --parallel): reflect.Select can only
	// hand a mutation to a thread whose worker is idle, giving true load balancing.
	queues := makeQueues(effectiveThreads)
	results := make(chan mutationOutcome, effectiveThreads)
	states := newPackageStates()

	// A failed report write stops the dispatch of mutants.
	dispatchCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	// Collector drains results into the spill while the dispatcher and workers run.
	collected := make(chan collectorResult)
	go func() { collected <- w.collectResults(ctx, results, reports, sel.ReportScope, stop) }()

	var group errgroup.Group

	group.Go(w.dispatchMutations(dispatchCtx, mutations, gate, watch, queues, states, results))

	for threadID := range effectiveThreads {
		group.Go(w.consumeMutations(ctx, queues[threadID], threadID, limits, workspace, checks, schemata, states, watch, results))
	}

	runErr := group.Wait()

	close(results)

	outcome := <-collected
	if outcome.spillErr != nil {
		return reports, &outcome, outcome.spillErr
	}

	if err := runError(ctx, runErr, outcome); err != nil {
		closeSpill("reports", reports)
		return nil, nil, err
	}

	return reports, &outcome, nil
}

// runError returns the run's error. An interrupted run has none, so that the
// results of the finished mutants are kept, unless a mutant failed before.
func runError(ctx context.Context, runErr error, outcome collectorResult) error {
	if ctx.Err() != nil && len(outcome.errs) == 0 {
		return nil
	}

	return testRunError(runErr, outcome)
}

func makeQueues(n int) []chan m.Mutation {
	queues := make([]chan m.Mutation, n)
	for i := range queues {
		queues[i] = make(chan m.Mutation)
	}

	return queues
}

// testRunError reduces the pipeline outcome to a single error: a fatal pipeline
// error wins, otherwise the aggregated per-mutation errors.
func testRunError(runErr error, outcome collectorResult) error {
	switch {
	case runErr != nil:
		return runErr
	case len(outcome.errs) > 0:
		return fmt.Errorf("errors occurred during mutation testing: %w", errors.Join(outcome.errs...))
	default:
		return nil
	}
}

// collectorResult aggregates everything the collector observed: non-fatal
// per-mutation errors and the failed write that stopped the spill.
type collectorResult struct {
	errs     []error
	spillErr error
	untested untestedPackages
	timing   timingTally
}

// collectResults drains the results channel until it is closed, spilling a
// report for each successful outcome and accumulating errors. The first failed
// write stops the run with stop and ends the spilling. Because a single
// goroutine owns the report spill and the error slices, no locking is needed.
func (w *workflow) collectResults(
	ctx context.Context,
	results <-chan mutationOutcome,
	reports pkg.FileSpill[m.Report],
	scopeOf func(rpt.Source) *rpt.Scope,
	stop context.CancelCauseFunc,
) collectorResult {
	var collected collectorResult

	for outcome := range results {
		if outcome.dropped || collected.spillErr != nil {
			continue
		}

		var failing *FailingTestsError
		if errors.As(outcome.err, &failing) {
			collected.untested.add(failing)
			continue
		}

		if outcome.err != nil {
			collected.errs = append(collected.errs, outcome.err)
			continue
		}

		if outcome.ran {
			collected.timing.add(packageOf(outcome.mutation.Source.Key()), outcome.elapsed, outcome.retried, timedOut(outcome.result))
			collected.timing.addMutant(fmt.Sprintf("%s:%d", outcome.mutation.Source.Key(), outcome.mutation.Line), outcome.elapsed)
			outcome.result = withDuration(outcome.result, outcome.mutation, outcome.elapsed)
		}

		if err := reports.Append(buildReport(outcome.mutation, outcome.result, scopeOf(outcome.mutation.Source))); err != nil {
			slog.Error("failed to append report to filespill", "path", reports.Path(), "error", err)

			collected.spillErr = fmt.Errorf("append report to %s: %w", reports.Path(), err)
			stop(collected.spillErr)

			continue
		}

		w.progress.DisplayCompletedTestInfo(ctx, outcome.mutation, outcome.result)
	}

	return collected
}

// buildReport records the result of mutation; scope is what the run's
// selection covered of the source (nil: all of it).
func buildReport(mutation m.Mutation, result m.Result, scope *rpt.Scope) m.Report {
	report := m.Report{
		Source: mutation.Source,
		Result: result,
		Line:   mutation.Line,
		Scope:  scope,
	}

	// Equivalent: Killed is the lowest status, so != is >.
	if getMutationStatus(result, mutation) != rpt.Killed { //gooze:ignore comparison
		diff := mutation.DiffCode
		report.Diff = &diff
	}

	return report
}

// dispatchMutations returns a task that replays the generated mutations and
// hands each one to a ready worker queue, short-circuiting mutations on lines
// the coverage profile marks as uncovered, skipping files the fail-fast
// watch gave up on, and closes every queue when done so the workers
// terminate. When multiple workers run, it interleaves packages so workers
// compile and baseline distinct packages in parallel.
func (w *workflow) dispatchMutations(
	ctx context.Context,
	mutations pkg.FileSpill[m.Mutation],
	gate *CoverageIndex,
	watch *failFastWatch,
	queues []chan m.Mutation,
	states *packageStates,
	results chan<- mutationOutcome,
) func() error {
	return func() error {
		defer closeQueues(queues)

		var d *pkgDispatcher
		if len(queues) > 1 {
			d = newPkgDispatcher(watch, queues, states)
			defer d.closeActive()
		}

		err := mutations.Range(func(_ uint64, mutation m.Mutation) error {
			if watch.skips(mutation.Source.Key()) {
				return nil
			}

			if result, ok := resultWithoutRun(mutation, gate); ok {
				mutation.MutatedCode = nil

				if err := sendOutcome(ctx, results, mutationOutcome{mutation: mutation, result: result}); err != nil {
					return err
				}

				watch.record(mutation, result)

				return nil
			}

			if d != nil {
				return d.push(ctx, mutation)
			}

			return dispatch(ctx, queues, mutation)
		})
		if err != nil || d == nil {
			return err
		}

		return d.drain(ctx)
	}
}

// resultWithoutRun returns the result of a mutation that isn't run, if it is one: an
// equivalent mutant, whatever its coverage, or one no test covers.
func resultWithoutRun(mutation m.Mutation, gate *CoverageIndex) (m.Result, bool) {
	if mutation.Equivalent != nil {
		result := resultForStatus(mutation, rpt.Equivalent)
		result[mutation.Type][0].Rule = mutation.Equivalent.Rule

		return result, true
	}

	if gate.NotCovered(mutation) {
		return resultForStatus(mutation, rpt.NotCovered), true
	}

	return nil, false
}

// sendOutcome delivers a precomputed outcome to the collector, respecting cancellation.
func sendOutcome(ctx context.Context, results chan<- mutationOutcome, outcome mutationOutcome) error {
	select {
	case results <- outcome:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// dispatch sends a mutation to whichever worker queue can accept it first,
// blocking only when every queue is full. It returns the context error if the
// context is canceled while waiting.
func dispatch(ctx context.Context, queues []chan m.Mutation, mutation m.Mutation) error {
	if len(queues) == 0 {
		return errNoWorkers
	}

	cases := make([]reflect.SelectCase, len(queues)+1)
	for i, queue := range queues {
		cases[i] = reflect.SelectCase{Dir: reflect.SelectSend, Chan: reflect.ValueOf(queue), Send: reflect.ValueOf(mutation)}
	}

	cases[len(queues)] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())}

	reflect.Select(cases)

	return ctx.Err()
}

var errNoWorkers = errors.New("no workers to test mutations")

// newReportSpill creates the spill a run collects its reports in.
var newReportSpill = pkg.NewFileSpill[m.Report]

func closeQueues(queues []chan m.Mutation) {
	for _, queue := range queues {
		close(queue)
	}
}

// consumeMutations returns a worker task that owns a single reusable workspace
// (so its setup happens once per worker, not once per mutation), tests each
// mutation arriving on its dedicated queue, and sends the outcome to the shared
// results channel.
func (w *workflow) consumeMutations(
	ctx context.Context,
	queue <-chan m.Mutation,
	threadID int,
	limits mutantLimits,
	workspace WorkspaceMode,
	checks *testChecks,
	schemata *schemataCache,
	states *packageStates,
	watch *failFastWatch,
	results chan<- mutationOutcome,
) func() error {
	return func() error {
		ws := w.orchestrator.NewWorkspace(workspace)
		defer ws.Close(ctx)

		runWS := schemata.wrap(ws)

		for mutation := range queue {
			if ctx.Err() != nil || watch.skips(mutation.Source.Key()) {
				continue
			}

			outcome := w.runMutation(ctx, runWS, checks, states, mutation, threadID, limits)
			// Recorded before the next mutation, so a stop starts no other test.
			if outcome.result != nil {
				watch.record(outcome.mutation, outcome.result)
			}

			// The collector drains results until they are closed, so this
			// send never blocks for good, and an outcome finished before an
			// interruption is not lost.
			results <- outcome
		}

		return ctx.Err()
	}
}

// runMutation tests a single mutation under a per-mutation timeout and returns
// its outcome. The timeout starts here (at execution time), not when the
// mutation was queued.
func (w *workflow) runMutation(
	ctx context.Context,
	ws *schemataWorkspace,
	checks *testChecks,
	states *packageStates,
	mutation m.Mutation,
	threadID int,
	limits mutantLimits,
) mutationOutcome {
	dir := packageDir(mutation)
	defer states.markReady(dir)
	defer ws.schemata.finish(mutation)

	if err := w.checkTests(ctx, checks, ws, mutation, limits.timeout); err != nil {
		mutation.MutatedCode = nil

		return mutationOutcome{mutation: mutation, err: err}
	}

	limits.timeout = checks.mutantTimeout(dir, limits.timeout)

	ctx, covered := checks.selectTests(ctx, ws.Workspace, mutation)
	if !covered {
		mutation.MutatedCode = nil

		return mutationOutcome{mutation: mutation, result: resultForStatus(mutation, rpt.NotCovered)}
	}

	ws.schemata.prepare(ctx, mutation, limits.timeout)

	states.markReady(dir)

	w.progress.DisplayStartingTestInfo(ctx, mutation, threadID)

	started := time.Now()
	result, retried, err := runRetrying(ctx, ws, mutation, limits)
	elapsed := time.Since(started)

	mutation.MutatedCode = nil

	if ctx.Err() != nil {
		return mutationOutcome{mutation: mutation, dropped: true}
	}

	return mutationOutcome{mutation: mutation, result: result, err: err, ran: true, elapsed: elapsed, retried: retried}
}

// mutantLimits bound the tests of each mutant: timeout, and how many times a
// mutant that timed out is tested again (run.timeout_retries).
type mutantLimits struct {
	timeout time.Duration
	retries int
}

// runRetrying runs mutation in ws within limits.timeout, and again up to
// limits.retries times while its deadline passes: a slow machine or a flaky
// test can time out once, a mutant that loops forever every time. A memory or
// disk limit, which a retry would hit again, isn't retried. It also returns
// how long the attempts that were run again took.
func runRetrying(ctx context.Context, ws Workspace, mutation m.Mutation, limits mutantLimits) (m.Result, time.Duration, error) {
	var retried time.Duration

	started := time.Now()
	result, expired, err := runWithin(ctx, ws, mutation, limits.timeout)

	for range limits.retries {
		if err != nil || ctx.Err() != nil || !expired {
			break
		}

		retried += time.Since(started)
		started = time.Now()
		result, expired, err = runWithin(ctx, ws, mutation, limits.timeout)
	}

	return result, retried, err
}

// runWithin runs mutation in ws, within timeout when it is positive, and
// reports whether that deadline passed.
func runWithin(ctx context.Context, ws Workspace, mutation m.Mutation, timeout time.Duration) (m.Result, bool, error) {
	if timeout <= 0 {
		result, err := ws.Run(ctx, mutation)

		return result, false, err
	}

	attempt, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result, err := ws.Run(attempt, mutation)

	return result, ctx.Err() == nil && errors.Is(attempt.Err(), context.DeadlineExceeded), err
}

func getMutationStatus(result m.Result, mutation m.Mutation) rpt.TestStatus {
	for _, entry := range result[mutation.Type] {
		if entry.MutationID == mutation.ID {
			return entry.Status
		}
	}

	// If the orchestrator returned entries for a different mutation ID, do not
	// guess: treating it as an error avoids inflating the score and attaching an
	// incorrect diff.
	return rpt.Error
}
