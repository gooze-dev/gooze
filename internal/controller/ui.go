// Package controller provides output adapters for displaying mutation testing results.
package controller

import (
	"context"
	"io"

	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
)

// UI defines the interface for displaying mutation testing progress and results.
// Implementations can use different output methods (simple text, TUI, etc).
// It satisfies domain.Reporter so it can be injected into the workflow.
//
//nolint:interfacebloat // Mirrors domain.Reporter, the workflow's single presentation port.
type UI interface {
	StartEstimate(ctx context.Context) error
	StartTest(ctx context.Context) error
	Close(ctx context.Context)
	Wait(ctx context.Context) // Wait for UI to finish (user closes it)
	DisplayEstimation(ctx context.Context, estimation domain.Estimation, err error) error
	DisplayConcurrencyInfo(ctx context.Context, threads int, shardIndex int, shardCount int)
	DisplayUpcomingTestsInfo(ctx context.Context, i int)
	DisplayStartingTestInfo(ctx context.Context, currentMutation m.Mutation, threadID int)
	DisplayCompletedTestInfo(ctx context.Context, currentMutation m.Mutation, mutationResult m.Result)
	DisplayMutationScore(ctx context.Context, score domain.MutationScore)
	DisplayReportSummary(ctx context.Context, summary domain.ReportSummary)
	WriteReportSummary(ctx context.Context, out io.Writer, summary domain.ReportSummary) error
}

// UpdateNotifier is implemented by UIs that can announce a newer gooze release
// while they run. UIs without it rely on the notice printed after the command.
type UpdateNotifier interface {
	DisplayUpdateNotice(ctx context.Context, notice domain.UpdateNotice)
}
