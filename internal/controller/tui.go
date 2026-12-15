package controller

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
)

// tuiState tracks the lifecycle of the Bubble Tea program inside TUI.
type tuiState int

const (
	tuiIdle    tuiState = iota // not started yet
	tuiRunning                 // program started; program and done are non-nil
	tuiClosed                  // closed; cannot send or restart
)

// TUI implements UI using Bubble Tea for interactive display.
type TUI struct {
	output  io.Writer
	program *tea.Program
	mu      sync.Mutex
	state   tuiState
	done    chan struct{}
	notice  *domain.UpdateNotice // shown once the program starts, if set
	// options come after the program's own; tests use them to run it
	// without a terminal.
	options []tea.ProgramOption
}

// NewTUI creates a new TUI.
func NewTUI(output io.Writer) *TUI {
	return &TUI{output: output}
}

// Start initializes the UI with the specified mode.
func (t *TUI) Start(ctx context.Context, options ...StartOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	config := &StartConfig{mode: ModeEstimate}
	for _, opt := range options {
		opt(config)
	}

	var model tea.Model
	// Equivalent: ModeTest is the highest mode, so >= is ==.
	if config.mode == ModeTest { //gooze:ignore comparison(>=) reason=equivalent
		model = newTestExecutionModel()
	} else {
		model = newEstimateModel()
	}

	return t.startWithModel(model)
}

// StartEstimate initializes the UI in estimation mode.
func (t *TUI) StartEstimate(ctx context.Context) error {
	return t.Start(ctx, WithEstimateMode())
}

// StartTest initializes the UI in test execution mode.
func (t *TUI) StartTest(ctx context.Context) error {
	return t.Start(ctx, WithTestMode())
}

// startWithModel initializes the UI with a specific model.
func (t *TUI) startWithModel(model tea.Model) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	// Equivalent: tuiIdle is the lowest state, so > is !=.
	if t.state != tuiIdle { //gooze:ignore comparison(>) reason=equivalent
		return nil
	}

	// Use alt screen to hide the command line
	options := append([]tea.ProgramOption{tea.WithOutput(t.output), tea.WithAltScreen(), tea.WithMouseCellMotion()}, t.options...)
	program := tea.NewProgram(model, options...)
	t.program = program
	t.done = make(chan struct{})
	t.state = tuiRunning

	go func() {
		_, _ = program.Run()

		close(t.done)
	}()

	if t.notice != nil {
		msg := updateNoticeMsg{latest: t.notice.Latest}
		go program.Send(msg)
	}

	return nil
}

// Close finalizes the UI, even if ctx is already canceled.
func (t *TUI) Close(_ context.Context) {
	t.mu.Lock()

	if t.state != tuiRunning {
		t.mu.Unlock()
		return
	}

	t.state = tuiClosed
	program := t.program
	done := t.done
	t.program = nil
	t.mu.Unlock()

	program.Send(tea.Quit())
	<-done
}

// Wait blocks until the UI is closed by the user or ctx is canceled.
func (t *TUI) Wait(ctx context.Context) {
	t.mu.Lock()
	done := t.done
	t.mu.Unlock()

	if done == nil {
		return
	}

	select {
	case <-done:
	case <-ctx.Done():
	}
}

// DisplayEstimation prints the estimation results or error.
func (t *TUI) DisplayEstimation(ctx context.Context, estimation domain.Estimation, err error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if err != nil {
		t.send(estimationMsg{err: err})
		return err
	}

	fileStats := make(map[string]fileStat, len(estimation.Files))
	for _, file := range estimation.Files {
		fileStats[file.Path] = fileStat{path: file.Path, count: file.Count, cached: file.Cached}
	}

	t.send(estimationMsg{
		total:     estimation.Total,
		hint:      joinLines(diffEstimateLine(estimation), selectionLine(estimation), cachedEstimateHint(estimation)),
		paths:     len(estimation.Files),
		fileStats: fileStats,
	})

	// Don't close immediately - let user interact with the UI
	// User will press 'q' to quit
	return nil
}

// DisplayConcurrencyInfo shows concurrency settings.
func (t *TUI) DisplayConcurrencyInfo(ctx context.Context, threads int, shardIndex int, count int) {
	if err := ctx.Err(); err != nil {
		return
	}

	t.send(concurrencyMsg{threads: threads, shardIndex: shardIndex, shards: count})
}

// DisplayUpcomingTestsInfo shows the number of upcoming mutations to be tested.
func (t *TUI) DisplayUpcomingTestsInfo(ctx context.Context, i int) {
	if err := ctx.Err(); err != nil {
		return
	}

	t.send(upcomingMsg{count: i})
}

// DisplayBaselineCheck shows progress for a shared package check.
func (t *TUI) DisplayBaselineCheck(check domain.BaselineCheck) {
	t.send(check)
}

// DisplayStartingTestInfo shows info about the mutation test starting.
func (t *TUI) DisplayStartingTestInfo(ctx context.Context, currentMutation m.Mutation, threadID int) {
	if err := ctx.Err(); err != nil {
		return
	}

	path := ""
	fileHash := ""

	if currentMutation.Source.Origin != nil {
		path = currentMutation.Source.Origin.ShortPath
		fileHash = currentMutation.Source.Origin.Hash
	}

	t.send(startMutationMsg{
		id:          shortID(currentMutation.ID),
		thread:      threadID,
		kind:        currentMutation.Type.Name,
		fileHash:    fileHash,
		displayPath: path,
	})
}

// DisplayCompletedTestInfo shows info about the completed mutation test.
func (t *TUI) DisplayCompletedTestInfo(ctx context.Context, currentMutation m.Mutation, mutationResult m.Result) {
	if err := ctx.Err(); err != nil {
		return
	}

	status := "unknown"
	if results, ok := mutationResult[currentMutation.Type]; ok && len(results) > 0 {
		status = formatTestStatus(results[0].Status)
	}

	path := ""
	fileHash := ""

	if currentMutation.Source.Origin != nil {
		path = currentMutation.Source.Origin.ShortPath
		fileHash = currentMutation.Source.Origin.Hash
	}

	t.send(completedMutationMsg{
		id:          shortID(currentMutation.ID),
		kind:        currentMutation.Type.Name,
		fileHash:    fileHash,
		displayPath: path,
		status:      status,
		diff:        reportedDiff(status, currentMutation.DiffCode),
	})
}

// DisplayMutationScore shows the final mutation score.
func (t *TUI) DisplayMutationScore(ctx context.Context, score domain.MutationScore) {
	if err := ctx.Err(); err != nil {
		return
	}

	t.send(mutationScoreMsg{score: score})
}

// WriteReportSummary writes the text of a per-file summary to out.
func (t *TUI) WriteReportSummary(_ context.Context, out io.Writer, summary domain.ReportSummary) error {
	_, err := io.WriteString(out, renderReportSummary(summary))

	return err //nolint:wrapcheck // the caller names the report it writes.
}

// DisplayReportSummary prints a per-file summary of stored reports as plain
// text: it is static output, so the interactive program is not started.
func (t *TUI) DisplayReportSummary(ctx context.Context, summary domain.ReportSummary) {
	if err := ctx.Err(); err != nil {
		return
	}

	_, _ = fmt.Fprint(t.output, renderReportSummary(summary))
}

// DisplayUpdateNotice announces a newer gooze release in the view title. It
// may arrive before the program starts, in which case it is shown on start.
func (t *TUI) DisplayUpdateNotice(ctx context.Context, notice domain.UpdateNotice) {
	if err := ctx.Err(); err != nil {
		return
	}

	t.mu.Lock()
	t.notice = &notice
	program := t.program
	t.mu.Unlock()

	if program != nil {
		program.Send(updateNoticeMsg{latest: notice.Latest})
	}
}

func (t *TUI) send(msg tea.Msg) {
	t.mu.Lock()
	program := t.program
	t.mu.Unlock()

	if program == nil {
		return
	}

	program.Send(msg)
}

// joinLines joins the non-empty lines with newlines.
func joinLines(lines ...string) string {
	kept := lines[:0:0]

	for _, line := range lines {
		if line != "" {
			kept = append(kept, line)
		}
	}

	return strings.Join(kept, "\n")
}
