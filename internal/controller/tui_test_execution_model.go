package controller

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/progress"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"gooze.dev/pkg/gooze/internal/domain"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// testResult holds information about a completed mutation test.
type testResult struct {
	id     string
	file   string
	typ    string
	status string
	diff   string
}

// Implement list.Item interface for testResult.
func (r testResult) FilterValue() string {
	return r.id + " " + r.file + " " + r.typ + " " + r.status
}

// Widths of the result columns, padding included. The status column fits the
// longest status label (not_covered), so no row wraps onto a second line.
const (
	idColumnWidth   = 6
	typeColumnWidth = 12
	// columnSpacing is the gaps between the four columns plus a right margin.
	columnSpacing = 12
)

var statusColumnWidth = longestStatusLabel() + 2

// Tick intervals: the first tick after start, then the one that drives the
// results view's scrolling file names.
const (
	startTickInterval     = 100 * time.Millisecond
	animationTickInterval = 150 * time.Millisecond
)

// longestStatusLabel returns the length of the longest TestStatus name.
func longestStatusLabel() int {
	// Equivalent: every label is longer than 1, so starting at 1 changes nothing.
	longest := 0 //gooze:ignore numbers
	// Equivalent: every status label sorts before "unknown", so < stops at
	// the same place as !=.
	for status := rpt.Killed; status.String() != "unknown"; status++ { //gooze:ignore comparison
		longest = max(longest, len(status.String()))
	}

	return longest
}

// testResultDelegate is the delegate for rendering test results in the list.
type testResultDelegate struct {
	offset int
}

func (d testResultDelegate) Height() int  { return 1 }
func (d testResultDelegate) Spacing() int { return 0 }
func (d testResultDelegate) Update(_ tea.Msg, _ *list.Model) tea.Cmd {
	return nil
}

func (d testResultDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	result, ok := item.(testResult)
	if !ok {
		return
	}

	isSelected := index == m.Index()
	fileWidth := m.Width() - (idColumnWidth + statusColumnWidth + typeColumnWidth + columnSpacing)

	idStyle, statusStyle, typeStyle, fileStyle, displayFile := d.getStylesAndFile(result, isSelected, fileWidth)

	line := fmt.Sprintf("%s  %s  %s  %s",
		idStyle.Render(fmt.Sprintf("%-4s", result.id[:4])),
		statusStyle.Render(result.status),
		typeStyle.Render(fmt.Sprintf("%-10s", result.typ)),
		fileStyle.Render(displayFile),
	)
	_, _ = fmt.Fprint(w, line)
}

func (d testResultDelegate) getStylesAndFile(result testResult, isSelected bool, fileWidth int) (lipgloss.Style, lipgloss.Style, lipgloss.Style, lipgloss.Style, string) {
	if isSelected {
		base := themeSelectedStyle()

		return base.Width(idColumnWidth).Align(lipgloss.Left),
			base.Width(statusColumnWidth).Align(lipgloss.Left),
			base.Width(typeColumnWidth).Align(lipgloss.Left),
			base,
			animateScroll(result.file, fileWidth, d.offset)
	}

	idStyle := lipgloss.NewStyle().Foreground(themeText).Bold(true).Width(idColumnWidth).Align(lipgloss.Left)
	statusStyle := themeStatusStyle(result.status).Width(statusColumnWidth).Align(lipgloss.Left)
	typeStyle := lipgloss.NewStyle().Foreground(themeMuted).Width(typeColumnWidth).Align(lipgloss.Left)
	fileStyle := lipgloss.NewStyle().Foreground(themeAccent)

	return idStyle, statusStyle, typeStyle, fileStyle, truncateToWidth(result.file, fileWidth)
}

// testExecutionModel handles the TUI display during mutation testing.
type testExecutionModel struct {
	width             int
	height            int
	progressBar       progress.Model
	currentFile       string
	currentMutationID string
	currentType       string
	currentStatus     string
	mutationScore     domain.MutationScore
	mutationScoreSet  bool
	totalMutations    int
	completedCount    int
	progressPercent   float64
	threads           int
	shardIndex        int
	totalShards       int
	threadFiles       map[int]string // Maps thread ID to current file being tested
	threadMutationIDs map[int]string // Maps thread ID to current mutation ID
	baselineChecks    map[string]domain.BaselineCheck
	baselineTimeout   domain.BaselineCheck
	now               time.Time
	rendered          bool
	counting          bool // true while the upfront count pass runs (before the total is known)
	testingFinished   bool
	results           []testResult
	resultsList       list.Model
	delegate          testResultDelegate
	animOffset        int
	lastSelected      int
	showDiff          bool
	selectedDiff      string
	selectedDiffPath  string
	updateLatest      string // newer release tag to announce, if any
}

func newTestExecutionModel() testExecutionModel {
	prog := progress.New(
		progress.WithDefaultGradient(),
		progress.WithWidth(40),
		progress.WithoutPercentage(),
	)

	delegate := testResultDelegate{}
	resultsList := list.New([]list.Item{}, delegate, 80, 20)
	resultsList.SetShowPagination(false)
	resultsList.SetShowFilter(true)
	resultsList.SetShowHelp(false)
	resultsList.SetShowTitle(false)
	resultsList.SetShowStatusBar(false)
	resultsList.FilterInput.Placeholder = "Filter results…"

	return testExecutionModel{
		progressBar:       prog,
		resultsList:       resultsList,
		delegate:          delegate,
		threadFiles:       make(map[int]string),
		threadMutationIDs: make(map[int]string),
		baselineChecks:    make(map[string]domain.BaselineCheck),
		lastSelected:      -1,
	}
}

func (m testExecutionModel) Init() tea.Cmd {
	return tea.Tick(startTickInterval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m testExecutionModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m = m.handleWindowSize(msg)

	case tea.KeyMsg:
		m, cmd = m.handleKeyMsg(msg)

	case tea.MouseMsg:
		m, cmd = m.handleMouseMsg(msg)

	case tickMsg:
		return m.handleTickMsg(msg)

	case startMutationMsg:
		m = m.handleStartMutation(msg)

	case completedMutationMsg:
		m = m.handleCompletedMutation(msg)

	case concurrencyMsg:
		m = m.handleConcurrency(msg)

	case upcomingMsg:
		m = m.handleUpcoming(msg)

	case domain.BaselineCheck, mutationScoreMsg, updateNoticeMsg:
		m = m.handleHeaderMsg(msg)
	}

	return m, cmd
}

// handleHeaderMsg records status shown above the worker or results list.
func (m testExecutionModel) handleHeaderMsg(msg tea.Msg) testExecutionModel {
	switch msg := msg.(type) {
	case domain.BaselineCheck:
		if msg.Done {
			delete(m.baselineChecks, msg.Directory)

			if msg.TimedOut {
				m.baselineTimeout = msg
			}
		} else {
			m.baselineChecks[msg.Directory] = msg
		}
	case mutationScoreMsg:
		m.mutationScore = msg.score
		m.mutationScoreSet = true
	case updateNoticeMsg:
		m.updateLatest = msg.latest
	}

	return m
}

func (m testExecutionModel) handleConcurrency(msg concurrencyMsg) testExecutionModel {
	m.threads = msg.threads
	m.shardIndex = msg.shardIndex
	m.totalShards = msg.shards
	m.progressPercent = 0
	// Concurrency info arrives before the count pass finishes, so show a counting
	// state instead of leaving the screen on "Initializing…".
	m.counting = true
	m.rendered = true

	return m
}

func (m testExecutionModel) handleUpcoming(msg upcomingMsg) testExecutionModel {
	m.totalMutations = msg.count
	m.completedCount = 0
	m.progressPercent = 0
	m.counting = false
	m.rendered = true

	if msg.count == 0 {
		m.testingFinished = true
		m.progressPercent = 1.0
	}

	return m
}

func (m testExecutionModel) View() string {
	if !m.rendered {
		return "Initializing test execution…\n"
	}

	if m.testingFinished {
		return m.viewResults()
	}

	return m.viewProgress()
}

func (m testExecutionModel) viewProgress() string {
	// Styles
	titleStyle := themeTitleStyle()

	summaryStyle := lipgloss.NewStyle().
		Foreground(themeText).
		Padding(0, 0, 1, 2)

	accentStyle := lipgloss.NewStyle().Foreground(themeAccent)

	footerStyle := lipgloss.NewStyle().
		Foreground(themeMuted).
		Align(lipgloss.Center).
		Width(m.width)

	footer := footerStyle.Render("Press q to quit")

	// 1. Title
	title := withUpdateNotice(titleStyle.Render("🧬 Gooze Mutation Testing"), m.updateLatest)

	// While the upfront count pass runs the total isn't known yet.
	if m.counting {
		return lipgloss.JoinVertical(lipgloss.Left,
			title,
			summaryStyle.Render("Counting mutations…"),
			footer,
		)
	}

	// 2. Summary with metadata
	summary := m.progressSummary(summaryStyle, accentStyle)

	// 3. Progress Bar
	progressView := lipgloss.NewStyle().Padding(0, 2).Render(m.progressBar.ViewAs(m.progressPercent))

	// 4. Thread Progress Section
	threadsBox := m.renderThreadBox()

	return lipgloss.JoinVertical(lipgloss.Left,
		title,
		summary,
		joinLines(progressView, m.baselineStatus()),
		threadsBox,
		footer,
	)
}

func (m testExecutionModel) baselineStatus() string {
	var lines []string

	for _, dir := range slices.Sorted(maps.Keys(m.baselineChecks)) {
		check := m.baselineChecks[dir]
		elapsed := max(m.now.Sub(check.Started), 0).Truncate(time.Second)

		timing := fmt.Sprintf("elapsed %s", elapsed)
		if check.Timeout > 0 {
			timing += fmt.Sprintf(", timeout %s", check.Timeout)
		}

		lines = append(lines, fmt.Sprintf("Checking baseline tests for %s (%s)", check.Package, timing))
	}

	if check := m.baselineTimeout; check.TimedOut {
		lines = append(lines, fmt.Sprintf("Baseline tests timed out for %s; mutants skipped", check.Package))
		if check.LastTest != "" {
			lines = append(lines, "Last test started: "+check.LastTest)
		}
	}

	return strings.Join(lines, "\n")
}

// progressSummary renders the one-line "Progress / Threads / Shard" header.
func (m testExecutionModel) progressSummary(summaryStyle, accentStyle lipgloss.Style) string {
	num := func(n int) string { return accentStyle.Render(fmt.Sprintf("%d", n)) }

	return summaryStyle.Render(fmt.Sprintf(
		"Progress: %s / %s  •  Threads: %s  •  Shard: %s / %s",
		num(m.completedCount), num(m.totalMutations), num(m.threads), num(m.shardIndex), num(m.totalShards),
	))
}

func (m testExecutionModel) renderThreadBox() string {
	contentStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(themeAccent).
		Padding(0, 1).
		Margin(1, 1, 1, 0).
		Width(m.width - 4)

	// Width available for a thread line: the box width (m.width-4) minus its
	// border (2) and padding (2).
	fileBudget := m.width - 8
	threadLabelFormat := ""

	// Equivalent: with no threads there are no lines to label, so != 1 renders
	// the same as > 1.
	if m.threads > 1 { //gooze:ignore comparison
		digits := len(fmt.Sprintf("%d", m.threads-1))
		fileBudget -= 7 + digits + 2 // "Thread " + digits + ": "
		threadLabelFormat = fmt.Sprintf("Thread %%%dd: %%s", digits)
	}

	threadLines := make([]string, 0, m.threads)

	for i := range m.threads {
		line := m.threadLineContent(i, fileBudget)
		if m.threads > 1 { //gooze:ignore comparison
			line = fmt.Sprintf(threadLabelFormat, i, line)
		}

		threadLines = append(threadLines, line)
	}

	return contentStyle.Render(lipgloss.JoinVertical(lipgloss.Left, threadLines...))
}

// threadLineContent renders a single thread's status line: "idle", or its
// current mutation ID and (truncated) file.
func (m testExecutionModel) threadLineContent(thread, fileBudget int) string {
	file := m.threadFiles[thread]
	if file == "" {
		return "idle"
	}

	idStr := ""
	if id := m.threadMutationIDs[thread]; id != "" {
		idStr = fmt.Sprintf("ID: %-4s ", id[:4])
	}

	remainingForFile := max(fileBudget-len(idStr), 10)

	return fmt.Sprintf("%s%s",
		lipgloss.NewStyle().Foreground(themeMuted).Render(idStr),
		lipgloss.NewStyle().Foreground(themeAccent).Render(truncateToWidth(file, remainingForFile)),
	)
}

func (m testExecutionModel) viewResults() string {
	// Styles
	titleStyle := themeTitleStyle()

	summaryStyle := lipgloss.NewStyle().
		Foreground(themeText).
		Padding(0, 0, 1, 2)

	accentStyle := lipgloss.NewStyle().Foreground(themeAccent)

	// 1. Title
	title := withUpdateNotice(titleStyle.Render("🧬 Gooze Test Results"), m.updateLatest)

	// 2. Summary
	summaryParts := []string{
		fmt.Sprintf("Total: %s", accentStyle.Render(fmt.Sprintf("%d", len(m.results)))),
		fmt.Sprintf("Killed: %s", accentStyle.Render(fmt.Sprintf("%d", m.countStatus("killed")))),
		fmt.Sprintf("Survived: %s", accentStyle.Render(fmt.Sprintf("%d", m.countStatus("survived")))),
		fmt.Sprintf("Errors: %s", accentStyle.Render(fmt.Sprintf("%d", m.countStatus("error")))),
	}

	if m.mutationScoreSet {
		summaryParts = append(summaryParts, fmt.Sprintf("Score: %s", accentStyle.Render(formatMutationScore(m.mutationScore))))
	}

	summaryText := strings.Join(summaryParts, "  •  ")
	if hint := runReportsHint(m.mutationScore); m.mutationScoreSet && hint != "" {
		summaryText += "\n" + hint
	}

	summary := summaryStyle.Render(summaryText)

	// 3. Results table with list
	resultsBox := m.renderResultsBox()

	// 4. Footer
	footerStyle := lipgloss.NewStyle().
		Foreground(themeMuted).
		Align(lipgloss.Center).
		Width(m.width)

	footer := footerStyle.Render("↑/k up • ↓/j down • g/G top/bottom • / filter • enter/space/click diff • q quit")

	return lipgloss.JoinVertical(lipgloss.Left,
		title,
		summary,
		resultsBox,
		footer,
	)
}

func (m testExecutionModel) renderResultsBox() string {
	listWidth := m.width - 4
	diffBoxHeight := m.diffBoxHeight()

	listHeight := max(m.height-9-diffBoxHeight, 5)

	m.resultsList.SetHeight(listHeight)
	m.resultsList.SetWidth(listWidth)

	// Column Headers
	headerStyle := themeHeaderStyle().
		Border(lipgloss.NormalBorder(), false, false, true, false).
		BorderForeground(themeMuted).
		Width(listWidth)

	headers := headerStyle.Render(fmt.Sprintf("%6s  %10s  %12s  %s", "ID", "Status", "Type", "File"))

	resultsStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(themeAccent).
		Margin(0, 1, 0, 0).
		Padding(0, 1)

	resultsBox := resultsStyle.Render(
		lipgloss.JoinVertical(lipgloss.Left,
			headers,
			m.resultsList.View(),
		),
	)

	diffBox, _ := m.renderDiffBox(listWidth)
	if diffBox == "" {
		return resultsBox
	}

	return lipgloss.JoinVertical(lipgloss.Left, resultsBox, diffBox)
}

func (m testExecutionModel) countStatus(status string) int {
	count := 0

	for _, result := range m.results {
		if result.status == status {
			count++
		}
	}

	return count
}

func (m testExecutionModel) handleStartMutation(msg startMutationMsg) testExecutionModel {
	m.currentFile = msg.displayPath
	m.currentMutationID = msg.id
	m.currentType = fmt.Sprintf("%v", msg.kind)
	m.currentStatus = "running"
	// Track which file this thread is working on
	m.threadFiles[msg.thread] = msg.displayPath
	m.threadMutationIDs[msg.thread] = msg.id
	m.rendered = true

	return m
}

func (m testExecutionModel) handleCompletedMutation(msg completedMutationMsg) testExecutionModel {
	m.completedCount++
	m.currentStatus = msg.status

	// The worker that ran this mutation is now free; mark its thread idle until
	// it picks up the next one. (If the next mutation already started on that
	// thread, the IDs won't match and we leave it as-is.)
	for thread, id := range m.threadMutationIDs {
		if id == msg.id {
			delete(m.threadFiles, thread)
			delete(m.threadMutationIDs, thread)

			break
		}
	}

	result := testResult{
		id:     msg.id[:4],
		file:   msg.displayPath,
		typ:    fmt.Sprintf("%v", msg.kind),
		status: msg.status,
		diff:   string(msg.diff),
	}
	m.results = append(m.results, result)
	m.resultsList.InsertItem(len(m.resultsList.Items()), result)

	if m.totalMutations > 0 {
		m.progressPercent = float64(m.completedCount) / float64(m.totalMutations)
		// Mark as finished when all are complete
		if m.completedCount == m.totalMutations {
			m.testingFinished = true
		}
	} else if m.totalMutations == 0 { //gooze:ignore comparison
		// Equivalent: this branch has totalMutations <= 0, so >= 0 is the same as == 0.
		// If there are no mutations to test (e.g., due to caching), mark as finished immediately
		m.testingFinished = true
		m.progressPercent = 1.0
	}

	return m
}

func (m testExecutionModel) handleKeyMsg(msg tea.KeyMsg) (testExecutionModel, tea.Cmd) {
	var cmd tea.Cmd

	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	default:
		if m.testingFinished {
			if msg.String() == "enter" || msg.String() == " " {
				m.toggleSelectedDiff()
				return m, nil
			}

			var newList list.Model

			newList, cmd = m.resultsList.Update(msg)
			m.resultsList = newList

			// Detect selection change to reset animation
			if m.resultsList.Index() != m.lastSelected {
				m.lastSelected = m.resultsList.Index()
				m.animOffset = 0
				m.delegate.offset = 0
				m.resultsList.SetDelegate(m.delegate)
				m.showDiff = false
				m.selectedDiff = ""
				m.selectedDiffPath = ""
			}

			return m, cmd
		}
	}

	return m, nil
}

func (m testExecutionModel) handleMouseMsg(msg tea.MouseMsg) (testExecutionModel, tea.Cmd) {
	var cmd tea.Cmd

	if !m.testingFinished {
		return m, nil
	}

	var newList list.Model

	newList, cmd = m.resultsList.Update(msg)
	m.resultsList = newList

	if m.resultsList.Index() != m.lastSelected {
		m.lastSelected = m.resultsList.Index()
		m.animOffset = 0
		m.delegate.offset = 0
		m.resultsList.SetDelegate(m.delegate)
		m.showDiff = false
		m.selectedDiff = ""
		m.selectedDiffPath = ""
	}

	if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionRelease && m.resultsList.FilterState() != list.Filtering {
		m.toggleSelectedDiff()
	}

	return m, cmd
}

func (m *testExecutionModel) toggleSelectedDiff() {
	item := m.resultsList.SelectedItem()

	result, ok := item.(testResult)
	if !ok {
		return
	}

	diff := strings.TrimSpace(result.diff)
	if diff == "" {
		m.showDiff = false
		m.selectedDiff = ""

		return
	}

	if m.showDiff && m.selectedDiff == diff {
		m.showDiff = false
		m.selectedDiff = ""
		m.selectedDiffPath = ""

		return
	}

	m.showDiff = true
	m.selectedDiff = diff
	m.selectedDiffPath = result.file
}

func (m testExecutionModel) diffMaxLines() int {
	maxLines := min(max(m.height/3, 6), 20)

	return maxLines
}

func (m testExecutionModel) diffBoxHeight() int {
	if !m.showDiff {
		return 0
	}

	diff := strings.TrimSpace(m.selectedDiff)
	if diff == "" {
		return 0
	}

	// The shown lines, capped like diffBodyLines, plus the border and header.
	return min(strings.Count(diff, "\n")+1, m.diffMaxLines()) + 3
}

func (m testExecutionModel) renderDiffBox(width int) (string, int) {
	if !m.showDiff {
		return "", 0
	}

	diff := strings.TrimSpace(m.selectedDiff)
	if diff == "" {
		return "", 0
	}

	contentWidth := max(width-4, 10)

	header := themeHeaderStyle().
		Render(truncateToWidth(m.diffHeader(), contentWidth))

	body := lipgloss.JoinVertical(lipgloss.Left, m.diffBodyLines(diff, contentWidth)...)

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(themeAccent).
		Margin(0, 1, 0, 0).
		Padding(0, 1).
		Width(width).
		Render(lipgloss.JoinVertical(lipgloss.Left, header, body))

	return box, lipgloss.Height(box)
}

func (m testExecutionModel) diffHeader() string {
	if m.selectedDiffPath != "" {
		return fmt.Sprintf("Diff • %s", m.selectedDiffPath)
	}

	return "Diff"
}

// diffBodyLines renders the diff lines, capped to the available height with a
// trailing ellipsis when truncated.
func (m testExecutionModel) diffBodyLines(diff string, contentWidth int) []string {
	lines := strings.Split(diff, "\n")

	maxLines := m.diffMaxLines()
	truncated := false

	if len(lines) > maxLines {
		lines = lines[:maxLines-1]
		truncated = true
	}

	bodyLines := make([]string, 0, len(lines))
	for _, line := range lines {
		bodyLines = append(bodyLines, renderDiffLine(line, contentWidth))
	}

	if truncated {
		bodyLines = append(bodyLines, truncateToWidth("…", contentWidth))
	}

	return bodyLines
}

func renderDiffLine(line string, width int) string {
	return diffLineStyle(line).Render(truncateToWidth(line, width))
}

// diffLineStyle colors a diff line like the site's MutationDiff: the original
// side in Gopher Blue, the mutated side in toxic.
func diffLineStyle(line string) lipgloss.Style {
	style := lipgloss.NewStyle()

	switch {
	case strings.HasPrefix(line, "+++"):
		return style.Foreground(themeToxic).Background(themeToxicFill).Bold(true)
	case strings.HasPrefix(line, "---"):
		return style.Foreground(themeAccent).Bold(true)
	case strings.HasPrefix(line, "@@"):
		return style.Foreground(themeMuted).Bold(true)
	case strings.HasPrefix(line, "+"):
		return style.Foreground(themeToxic).Background(themeToxicFill)
	case strings.HasPrefix(line, "-"):
		return style.Foreground(themeAccent)
	case strings.TrimSpace(line) == "":
		return style.Foreground(themeMuted)
	default:
		return style.Foreground(themeText)
	}
}

func (m testExecutionModel) handleWindowSize(msg tea.WindowSizeMsg) testExecutionModel {
	m.width = msg.Width
	m.height = msg.Height

	m.progressBar.Width = max(m.width-8, 20)

	return m
}

func (m testExecutionModel) handleTickMsg(msg tickMsg) (testExecutionModel, tea.Cmd) {
	m.now = time.Time(msg)
	// Keep the UI responsive
	if m.testingFinished && m.resultsList.FilterState() != list.Filtering {
		m.animOffset++
		m.delegate.offset = m.animOffset
		m.resultsList.SetDelegate(m.delegate)
	}

	return m, tea.Tick(animationTickInterval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}
