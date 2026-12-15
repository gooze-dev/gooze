package controller

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const mutationsHeader = "MUTATIONS"

// renderTable formats a borderless table with inner column separators and rules
// separating header, rows, and optional footer. align uses '<' (left), '^'
// (center), or '>' (right) per column; missing bytes default to left.
func renderTable(header []string, rows [][]string, footer []string, align string) string {
	widths := make([]int, len(header))
	for _, row := range append([][]string{header, footer}, rows...) {
		for i := range min(len(widths), len(row)) {
			widths[i] = max(widths[i], utf8.RuneCountInString(row[i]))
		}
	}

	head := formatTableRow(header, widths, align)
	if len(rows) == 0 && len(footer) == 0 {
		return head
	}

	rules := make([]string, len(widths))
	for i, w := range widths {
		rules[i] = strings.Repeat("─", w+2)
	}

	sep := strings.Join(rules, "┼") + "\n"
	lines := []string{head}

	if len(rows) > 0 {
		lines = append(lines, sep)

		for _, row := range rows {
			lines = append(lines, formatTableRow(row, widths, align))
		}
	}

	if len(footer) > 0 {
		lines = append(lines, sep, formatTableRow(footer, widths, align))
	}

	return strings.Join(lines, "")
}

func formatTableRow(row []string, widths []int, align string) string {
	cells := make([]string, len(widths))

	for i, w := range widths {
		cell := ""
		if i < len(row) {
			cell = row[i]
		}

		switch {
		case i < len(align) && align[i] == '>':
			cells[i] = fmt.Sprintf(" %*s ", w, cell)
		case i < len(align) && align[i] == '^':
			cells[i] = fmt.Sprintf(" %-*s ", w, strings.Repeat(" ", (w-utf8.RuneCountInString(cell))/2)+cell)
		default:
			cells[i] = fmt.Sprintf(" %-*s ", w, cell)
		}
	}

	return strings.Join(cells, "│") + "\n"
}
