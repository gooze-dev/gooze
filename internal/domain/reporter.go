package domain

import (
	"context"
	"io"
	"time"

	m "gooze.dev/pkg/gooze/internal/model"
)

// FileEstimate is the number of mutations that would be generated for a single
// source file.
type FileEstimate struct {
	Path  string
	Count int
	// Cached reports whether the file's stored reports are still valid, so a
	// run would reuse them instead of testing its mutations.
	Cached bool
}

// Estimation summarizes how many mutations would be generated for a run,
// broken down per source file. It carries only counts, so producing it never
// requires holding the mutations themselves in memory. Total includes the
// Cached mutations of files a run would not re-test.
type Estimation struct {
	Total  int
	Cached int
	Files  []FileEstimate
	// Diff is set in diff mode: the counts then cover changed lines only.
	Diff *DiffInfo
	// Run is the --run pattern the counts are limited to, if any.
	Run string
	// Mutagens are the only mutagens counted, if a subset was chosen.
	Mutagens []string
}

// Reporter is the presentation port the workflow depends on. It is defined in
// the domain so the domain layer does not import the controller (presentation)
// layer. Any UI implementation that satisfies this interface can be injected.
//
//nolint:interfacebloat // One presentation port keeps every workflow output in a single UI.
type Reporter interface {
	StartEstimate(ctx context.Context) error
	StartTest(ctx context.Context) error
	Close(ctx context.Context)
	Wait(ctx context.Context)
	DisplayEstimation(ctx context.Context, estimation Estimation, err error) error
	DisplayConcurrencyInfo(ctx context.Context, threads, shardIndex, shardCount int)
	DisplayUpcomingTestsInfo(ctx context.Context, total int)
	DisplayStartingTestInfo(ctx context.Context, mutation m.Mutation, threadID int)
	DisplayCompletedTestInfo(ctx context.Context, mutation m.Mutation, result m.Result)
	DisplayMutationScore(ctx context.Context, score MutationScore)
	// DisplayReportSummary prints a per-file summary of stored reports. It is
	// static output: callers do not start the UI first.
	DisplayReportSummary(ctx context.Context, summary ReportSummary)
	// WriteReportSummary writes the text of a per-file summary to out, as
	// DisplayReportSummary prints it.
	WriteReportSummary(ctx context.Context, out io.Writer, summary ReportSummary) error
}

// BaselineCheck describes a shared package check before mutation testing.
type BaselineCheck struct {
	// Directory identifies the check even when separate modules use the same
	// display package name.
	Directory string
	Package   string
	Started   time.Time
	Timeout   time.Duration
	Done      bool
	TimedOut  bool
	LastTest  string
}

// BaselineReporter is implemented by UIs that show baseline checks.
type BaselineReporter interface {
	DisplayBaselineCheck(check BaselineCheck)
}
