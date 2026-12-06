package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/tw"
	"github.com/spf13/cobra"
	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// SimpleUI implements UI using cobra Command's Println.
type SimpleUI struct {
	cmd *cobra.Command
}

// NewSimpleUI creates a new SimpleUI.
func NewSimpleUI(cmd *cobra.Command) *SimpleUI {
	return &SimpleUI{cmd: cmd}
}

// Start initializes the UI.
func (s *SimpleUI) Start(ctx context.Context, _ ...StartOption) error {
	return ctx.Err()
}

// StartEstimate initializes the UI in estimation mode.
func (s *SimpleUI) StartEstimate(ctx context.Context) error {
	return s.Start(ctx, WithEstimateMode())
}

// StartTest initializes the UI in test execution mode.
func (s *SimpleUI) StartTest(ctx context.Context) error {
	return s.Start(ctx, WithTestMode())
}

// Close finalizes the UI.
func (s *SimpleUI) Close(context.Context) {}

// Wait blocks until the UI is closed (no-op for SimpleUI).
func (s *SimpleUI) Wait(context.Context) {}

// DisplayEstimation prints the estimation results or error.
func (s *SimpleUI) DisplayEstimation(ctx context.Context, estimation domain.Estimation, err error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if err != nil {
		s.printf("estimation error: %v\n", err)
		return err
	}

	for _, line := range []string{diffEstimateLine(estimation), selectionLine(estimation)} {
		if line != "" {
			s.printf("%s\n", line)
		}
	}

	tableStr := renderEstimationTable(estimation)
	s.printf("\n%s", tableStr)

	if hint := cachedEstimateHint(estimation); hint != "" {
		s.printf("\n%s\n", hint)
	}

	return nil
}

func renderEstimationTable(estimation domain.Estimation) string {
	var tableBuffer bytes.Buffer

	table := tablewriter.NewTable(&tableBuffer,
		tablewriter.WithRendition(tw.Rendition{
			Borders: tw.Border{Left: tw.Off, Right: tw.Off, Top: tw.Off, Bottom: tw.Off},
		}),
		tablewriter.WithAlignment(tw.Alignment{tw.AlignLeft, tw.AlignCenter}),
		tablewriter.WithFooterAutoFormat(tw.On),
	)

	// Equivalent mutants: counts and lengths are never negative.
	withCache := estimation.Cached > 0 //gooze:ignore comparison
	if withCache {
		table.Header("Path", "Mutations", "Cache")
	} else {
		table.Header("Path", "Mutations")
	}

	for _, file := range estimation.Files {
		if err := table.Append(estimationRow(file, withCache)); err != nil {
			return fmt.Sprintf("failed to render estimation table: %v\n", err)
		}
	}

	footer := []string{
		fmt.Sprintf("Total Files %d", len(estimation.Files)),
		fmt.Sprintf("%d", estimation.Total),
	}
	if withCache {
		footer = append(footer, fmt.Sprintf("%d cached", estimation.Cached))
	}

	table.Footer(footer)

	if err := table.Render(); err != nil {
		return fmt.Sprintf("failed to render estimation table: %v\n", err)
	}

	return tableBuffer.String()
}

func estimationRow(file domain.FileEstimate, withCache bool) []string {
	row := []string{file.Path, fmt.Sprintf("%d", file.Count)}
	if !withCache {
		return row
	}

	if file.Cached {
		return append(row, "cached")
	}

	return append(row, "")
}

// DisplayConcurrencyInfo shows concurrency settings.
func (s *SimpleUI) DisplayConcurrencyInfo(ctx context.Context, threads int, shardIndex int, shardCount int) {
	if err := ctx.Err(); err != nil {
		return
	}

	s.printf("Running with %d worker(s) (shard %d/%d)\n", threads, shardIndex, shardCount)
}

// DisplayUpcomingTestsInfo shows the number of upcoming mutations to be tested.
func (s *SimpleUI) DisplayUpcomingTestsInfo(ctx context.Context, i int) {
	if err := ctx.Err(); err != nil {
		return
	}

	s.printf("Upcoming mutations: %d\n", i)
}

// DisplayStartingTestInfo shows info about the mutation test starting.
func (s *SimpleUI) DisplayStartingTestInfo(ctx context.Context, currentMutation m.Mutation, _ int) {
	if err := ctx.Err(); err != nil {
		return
	}

	path := ""
	if currentMutation.Source.Origin != nil {
		path = currentMutation.Source.Origin.ShortPath
	}

	s.printf("Starting mutation %s (%s) %s\n", shortID(currentMutation.ID), currentMutation.Type.Name, path)
}

// DisplayCompletedTestInfo shows info about the mutation test completion.
func (s *SimpleUI) DisplayCompletedTestInfo(ctx context.Context, currentMutation m.Mutation, mutationResult m.Result) {
	if err := ctx.Err(); err != nil {
		return
	}

	status, killedBy := unknownStatusLabel, ""
	if results, ok := mutationResult[currentMutation.Type]; ok && len(results) > 0 {
		status = formatTestStatus(results[0].Status)
		// " by TestX" after the status, and nothing without a test name.
		killedBy = strings.TrimSuffix(" by "+results[0].KilledBy, " by ")
		// " (rule)" after an equivalent mutant, and nothing without a rule.
		killedBy += strings.TrimSuffix(" ("+results[0].Rule+")", " ()")
	}

	s.printf("Completed mutation %s (%s) -> %s%s\n", shortID(currentMutation.ID), currentMutation.Type.Name, status, killedBy)

	// A mutant that did not build is noise in a log, where diffs read as
	// survivors; gooze report view lists it by file and line.
	// Equivalent: no status label sorts before "error".
	if status == formatTestStatus(rpt.Error) { //gooze:ignore comparison
		return
	}

	if diff := reportedDiff(status, currentMutation.DiffCode); diff != nil {
		path := ""
		if currentMutation.Source.Origin != nil {
			path = currentMutation.Source.Origin.FullPath
		}

		if path != "" {
			s.printf("File: %s\n", path)
		}

		s.printf("%s\n", diff)
	}
}

// reportedDiff returns the diff to show for a completed mutation: none for
// killed mutations or empty diffs.
func reportedDiff(status string, diff []byte) []byte {
	if status == formatTestStatus(rpt.Killed) || len(diff) == 0 {
		return nil
	}

	return diff
}

// DisplayMutationScore prints the final mutation score and its breakdown.
func (s *SimpleUI) DisplayMutationScore(ctx context.Context, score domain.MutationScore) {
	if err := ctx.Err(); err != nil {
		return
	}

	s.printf("Mutation score: %s\n", formatMutationScore(score))

	if hint := runReportsHint(score); hint != "" {
		s.printf("%s\n", hint)
	}

	if timing := formatRunTiming(score.Timing); timing != "" {
		s.printf("%s\n", timing)
	}
}

// WriteReportSummary writes the text of a per-file summary to out.
func (s *SimpleUI) WriteReportSummary(_ context.Context, out io.Writer, summary domain.ReportSummary) error {
	_, err := io.WriteString(out, renderReportSummary(summary))

	return err //nolint:wrapcheck // the caller names the report it writes.
}

// DisplayReportSummary prints a per-file summary of stored reports.
func (s *SimpleUI) DisplayReportSummary(ctx context.Context, summary domain.ReportSummary) {
	if err := ctx.Err(); err != nil {
		return
	}

	s.printf("%s", renderReportSummary(summary))
}

func (s *SimpleUI) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(s.cmd.OutOrStdout(), format, args...)
}

func formatTestStatus(status rpt.TestStatus) string {
	return status.String()
}

const unknownStatusLabel = "unknown"

// shortID returns the first 4 characters of a mutation ID, or all of a
// shorter one.
func shortID(id string) string {
	return id[:min(4, len(id))]
}
