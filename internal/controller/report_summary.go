package controller

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/tw"
	"gooze.dev/pkg/gooze/internal/domain"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// lineRemoved stands for the mutated code of a mutation that removes the line.
const lineRemoved = "(line removed)"

// renderReportSummary renders stored reports as plain text: a per-file table,
// one "path:line: status (mutagen): original -> mutated" line per survivor and
// per mutation that did not build, and the mutation score. With SurvivorLines,
// it lists the survivors once per line of a file instead.
//
// A brief summary leaves out the survivors and build errors. With Sections,
// the table and the lists are collapsible CI log sections.
func renderReportSummary(summary domain.ReportSummary) string {
	var out strings.Builder

	section := logSection{out: &out, on: summary.Sections, scope: summary.Scope}
	table := renderFileSummaryTable(summary)

	section.open("files", "Mutation scores per file", func() { out.WriteString(table) })

	// Equivalent mutant: the count of hidden files is never negative.
	if summary.HiddenFiles > 0 { //gooze:ignore comparison
		fmt.Fprintf(&out, "The %d of %d files with the most survivors.\n", len(summary.Files), len(summary.Files)+summary.HiddenFiles)
	}

	if summary.Brief {
		writeSlowest(&out, summary, section)
		writeStats(&out, summary, section)

		return writeScore(&out, summary)
	}

	out.WriteString("\n")

	writePseudoTested(&out, summary, section)
	writeSurvivors(&out, summary, section)

	if len(summary.BuildErrors) > 0 {
		out.WriteString("\n")
		section.list("build_errors", fmt.Sprintf("Build errors (%d):", len(summary.BuildErrors)), func() {
			for _, buildError := range summary.BuildErrors {
				out.WriteString(formatSurvivor(buildError))
				out.WriteString("\n")
			}
		})
	}

	writeSlowest(&out, summary, section)
	writeStats(&out, summary, section)

	return writeScore(&out, summary)
}

// writeSlowest lists the slowest mutants, when the view asked for them.
func writeSlowest(out *strings.Builder, summary domain.ReportSummary, section logSection) {
	if len(summary.Slowest) == 0 {
		return
	}

	out.WriteString("\n")
	section.list("slowest", fmt.Sprintf("Slowest mutants (%d):", len(summary.Slowest)), func() {
		for _, mutant := range summary.Slowest {
			fmt.Fprintf(out, "%s:%d (%s): %s\n", mutant.Path, mutant.Line, mutant.Mutagen, roundDuration(mutant.Duration))
		}
	})
}

// writeScore ends a report summary with the mutation score and the hint, and
// returns the whole summary.
func writeScore(out *strings.Builder, summary domain.ReportSummary) string {
	fmt.Fprintf(out, "\nMutation score: %s\n", formatMutationScore(summary.Score))

	if summary.Hint != "" {
		fmt.Fprintf(out, "\n%s\n", summary.Hint)
	}

	return out.String()
}

// sectionClock returns the Unix time GitLab section markers carry.
var sectionClock = func() int64 { return time.Now().Unix() }

// logSection writes parts of a report as GitLab CI collapsible log sections
// when on, and as they are otherwise. A summary of one of two scopes names its
// sections after the scope, so the CI log keeps them apart.
type logSection struct {
	out   *strings.Builder
	on    bool
	scope domain.ReportScope
}

// open writes what body writes as an open section named name, whose title
// shows only in the CI log. The scope's title heads it: as a line of its own
// outside a CI log, in the section title inside one.
func (s logSection) open(name, title string, body func()) {
	switch {
	case s.on && s.scope.Title != "":
		s.write(name, "", title+": "+s.scope.Title, body)
	case s.on:
		s.write(name, "", title, body)
	case s.scope.Title != "":
		// A blank line keeps it apart from the scope shown before it.
		s.out.WriteString("\n" + s.scope.Title + "\n")
		body()
	default:
		body()
	}
}

// list writes a heading and the list body writes, as a section named name
// that starts collapsed in the CI log.
func (s logSection) list(name, heading string, body func()) {
	if !s.on {
		s.out.WriteString(heading + "\n")
		body()

		return
	}

	s.write(name, "[collapsed=true]", heading, body)
}

// write writes the section_start marker with options and title, what body
// writes, and the section_end marker.
func (s logSection) write(name, options, title string, body func()) {
	now := sectionClock()
	name = strings.Join(slices.DeleteFunc([]string{"gooze", s.scope.Name, name}, func(part string) bool { return part == "" }), "_")
	fmt.Fprintf(s.out, "\x1b[0Ksection_start:%d:%s%s\r\x1b[0K%s\n", now, name, options, title)
	body()
	fmt.Fprintf(s.out, "\x1b[0Ksection_end:%d:%s\r\x1b[0K\n", now, name)
}

func renderFileSummaryTable(summary domain.ReportSummary) string {
	var buf bytes.Buffer

	table := tablewriter.NewTable(&buf,
		tablewriter.WithRendition(tw.Rendition{
			Borders: tw.Border{Left: tw.Off, Right: tw.Off, Top: tw.Off, Bottom: tw.Off},
		}),
		tablewriter.WithAlignment(tw.Alignment{tw.AlignLeft, tw.AlignRight, tw.AlignRight, tw.AlignRight, tw.AlignRight, tw.AlignRight, tw.AlignRight, tw.AlignRight}),
		// Auto-formatting would space out the score's decimal point.
		tablewriter.WithFooterAutoFormat(tw.Off),
	)
	table.Header("Path", "Mutations", "Killed", "Survived", "Not covered", "Timeout", "Error", "Score")

	for _, file := range summary.Files {
		if err := table.Append(summaryRow(file.Path, file.Summary)); err != nil {
			return fmt.Sprintf("failed to render report summary: %v\n", err)
		}
	}

	table.Footer(summaryRow(fmt.Sprintf("TOTAL FILES %d", len(summary.Files)+summary.HiddenFiles), summary.Score.Summary))

	if err := table.Render(); err != nil {
		return fmt.Sprintf("failed to render report summary: %v\n", err)
	}

	return buf.String()
}

func summaryRow(label string, counts rpt.Summary) []string {
	return []string{
		label,
		fmt.Sprintf("%d", counts.Total),
		fmt.Sprintf("%d", counts.Killed),
		fmt.Sprintf("%d", counts.Survived),
		fmt.Sprintf("%d", counts.NotCovered),
		fmt.Sprintf("%d", counts.Timeout),
		fmt.Sprintf("%d", counts.Error),
		fmt.Sprintf("%.2f%%", counts.Score()*100),
	}
}

// survivorLocation returns "path:line", or the path when the report has no line.
func survivorLocation(survivor domain.Survivor) string {
	// Equivalent mutants: Line is never negative.
	if survivor.Line > 0 { //gooze:ignore comparison
		return fmt.Sprintf("%s:%d", survivor.Path, survivor.Line)
	}

	return survivor.Path
}

// formatSurvivor renders a survivor as "path:line: status (mutagen): original
// -> mutated", leaving out the location details the report does not have.
func formatSurvivor(survivor domain.Survivor) string {
	text := fmt.Sprintf("%s: %s (%s)", survivorLocation(survivor), survivor.Status, survivor.Mutagen)

	switch {
	case survivor.Original == "":
		return text
	case survivor.Mutated == "":
		return fmt.Sprintf("%s: %s -> %s", text, survivor.Original, lineRemoved)
	default:
		return fmt.Sprintf("%s: %s -> %s", text, survivor.Original, survivor.Mutated)
	}
}

// formatSurvivorLine renders the survivors of one line as "path:line: 5 survived
// (comparison ×4, numbers): original -> >= 0, == 0, <= 0, < 0, > 1". A lone
// survivor reads as it does in the flat list.
func formatSurvivorLine(line domain.SurvivorLine) string {
	first := line.Survivors[0]

	// Equivalent: a line has at least one survivor, so <= 1 is == 1.
	if len(line.Survivors) == 1 { //gooze:ignore comparison
		return formatSurvivor(first)
	}

	statuses := tally(line.Survivors, func(s domain.Survivor) string { return s.Status.String() }, "%[2]d %[1]s", "%[2]d %[1]s")
	mutagens := tally(line.Survivors, func(s domain.Survivor) string { return s.Mutagen }, "%[1]s", "%[1]s ×%[2]d")
	text := fmt.Sprintf("%s: %s (%s)", survivorLocation(first), statuses, mutagens)

	if first.Original == "" {
		return text
	}

	mutated := make([]string, 0, len(line.Survivors))
	for _, survivor := range line.Survivors {
		mutated = append(mutated, survivor.Mutated)
	}

	return fmt.Sprintf("%s: %s -> %s", text, first.Original, strings.Join(foldChanges(first.Original, mutated), ", "))
}

// tally lists the distinct keys of survivors in the order they first appear,
// each written with its count through the format for a single or several
// survivors.
func tally(survivors []domain.Survivor, key func(domain.Survivor) string, single, several string) string {
	counts := map[string]int{}

	var keys []string

	for _, survivor := range survivors {
		name := key(survivor)
		// Equivalent: a count is never negative, so <= 0 is == 0.
		if counts[name] == 0 { //gooze:ignore comparison
			keys = append(keys, name)
		}

		counts[name]++
	}

	parts := make([]string, 0, len(keys))

	for _, name := range keys {
		format := several
		// Equivalent: a listed key has at least one survivor, so <= 1 is == 1.
		if counts[name] == 1 { //gooze:ignore comparison
			format = single
		}

		parts = append(parts, fmt.Sprintf(format, name, counts[name]))
	}

	return strings.Join(parts, ", ")
}

// foldChanges returns what differs in each mutated line, dropping the
// space-separated tokens at either end that the original and every mutated line
// share. Each keeps at least one token, and a removed line ("") reads as such.
func foldChanges(original string, mutated []string) []string {
	lines := [][]string{strings.Split(original, " ")}

	for _, text := range mutated {
		if text != "" {
			lines = append(lines, strings.Split(text, " "))
		}
	}

	limit := len(slices.MinFunc(lines, func(a, b []string) int { return cmp.Compare(len(a), len(b)) })) - 1
	prefix := commonTokens(lines, limit, func(_ []string, i int) int { return i })
	suffix := commonTokens(lines, limit-prefix, func(line []string, i int) int { return len(line) - 1 - i })

	folded := make([]string, 0, len(mutated))

	for _, text := range mutated {
		if text == "" {
			folded = append(folded, lineRemoved)
			continue
		}

		tokens := strings.Split(text, " ")
		folded = append(folded, strings.Join(tokens[prefix:len(tokens)-suffix], " "))
	}

	return folded
}

// commonTokens counts, up to limit, the leading steps at which every line has
// the same token; index says which token a step reads in a line.
func commonTokens(lines [][]string, limit int, index func(line []string, step int) int) int {
	for step := range limit {
		token := lines[0][index(lines[0], step)]
		if slices.ContainsFunc(lines, func(line []string) bool { return line[index(line, step)] != token }) {
			return step
		}
	}

	return limit
}

// writeStats lists the statistics per package and the weakest functions,
// when the view asked for them.
func writeStats(out *strings.Builder, summary domain.ReportSummary, section logSection) {
	if summary.Stats == nil {
		return
	}

	out.WriteString("\n")
	section.list("stats", "Statistics per package:", func() { out.WriteString(renderPackageStats(summary.Stats.Packages)) })

	// Equivalent mutant: a length is never negative.
	if len(summary.Stats.Weakest) == 0 { //gooze:ignore comparison
		return
	}

	out.WriteString("\n")
	section.list("weakest", fmt.Sprintf("Weakest functions (%d):", len(summary.Stats.Weakest)), func() {
		for _, function := range summary.Stats.Weakest {
			fmt.Fprintf(out, "%s %s: %.2f%% (%d of %d against the score)\n", function.Path, function.Name, function.Score()*100,
				function.Against(), function.Scored())
		}
	})
}

// renderPackageStats renders the table of the statistics per package.
func renderPackageStats(packages []domain.PackageStats) string {
	var buf bytes.Buffer

	table := tablewriter.NewTable(&buf,
		tablewriter.WithRendition(tw.Rendition{
			Borders: tw.Border{Left: tw.Off, Right: tw.Off, Top: tw.Off, Bottom: tw.Off},
		}),
		tablewriter.WithAlignment(tw.Alignment{tw.AlignLeft, tw.AlignRight, tw.AlignRight, tw.AlignRight, tw.AlignRight, tw.AlignRight, tw.AlignRight}),
	)
	table.Header("Package", "Files", "Functions", "Mutations", "Score", "Median function", "Min function")

	for _, pkg := range packages {
		median, lowest := "-", "-"
		if pkg.Scored {
			median, lowest = fmt.Sprintf("%.2f%%", pkg.MedianScore*100), fmt.Sprintf("%.2f%%", pkg.MinScore*100)
		}

		row := []string{pkg.Package, strconv.Itoa(pkg.Files), strconv.Itoa(pkg.Functions), strconv.Itoa(pkg.Total), fmt.Sprintf("%.2f%%", pkg.Score()*100), median, lowest}
		if err := table.Append(row); err != nil {
			return fmt.Sprintf("failed to render statistics: %v\n", err)
		}
	}

	if err := table.Render(); err != nil {
		return fmt.Sprintf("failed to render statistics: %v\n", err)
	}

	return buf.String()
}

// writePseudoTested lists the functions every body mutant of survived, ahead
// of the single survivors.
func writePseudoTested(out *strings.Builder, summary domain.ReportSummary, section logSection) {
	if len(summary.PseudoTested) == 0 {
		return
	}

	section.list("pseudo_tested", fmt.Sprintf("Pseudo-tested functions (%d): every body mutant survived", len(summary.PseudoTested)), func() {
		for _, function := range summary.PseudoTested {
			name := ""
			if function.Function != "" {
				name = " " + function.Function
			}

			noun := "mutants"
			// Equivalent mutant: a function has a body mutant at least.
			if function.Mutants == 1 { //gooze:ignore comparison
				noun = "mutant"
			}

			fmt.Fprintf(out, "%s:%d%s (%d %s)\n", function.Path, function.Line, name, function.Mutants, noun)
		}
	})

	out.WriteString("\n")
}
