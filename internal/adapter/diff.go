package adapter

import (
	"bytes"
	"strconv"
)

const diffContext = 3

// UnifiedDiffer renders unified diffs between original and mutated sources.
type UnifiedDiffer struct{}

// NewUnifiedDiffer constructs a UnifiedDiffer.
func NewUnifiedDiffer() *UnifiedDiffer {
	return &UnifiedDiffer{}
}

// Diff returns a unified diff of original against mutated, or nil when both are empty.
func (d *UnifiedDiffer) Diff(original, mutated []byte) []byte {
	if len(original) == 0 && len(mutated) == 0 {
		return nil
	}

	orig := ensureTrailingNewline(original)
	mut := ensureTrailingNewline(mutated)

	if bytes.Equal(orig, mut) {
		return []byte{}
	}

	prefix := commonPrefixLen(orig, mut)
	diffStart := bytes.LastIndexByte(orig[:prefix], '\n') + 1

	suffix := commonSuffixLen(orig[diffStart:], mut[diffStart:])
	origEnd := len(orig) - suffix
	mutEnd := len(mut) - suffix

	if endsMidLine(orig[diffStart:origEnd]) || endsMidLine(mut[diffStart:mutEnd]) {
		lineEnd := bytes.IndexByte(orig[origEnd:], '\n') + 1
		origEnd += lineEnd
		mutEnd += lineEnd
	}

	winStart := leadingContextStart(orig, diffStart)
	trailing := advanceLines(orig[origEnd:], diffContext)

	return formatHunk(
		bytes.Count(orig[:winStart], []byte{'\n'}),
		orig[winStart:diffStart],
		orig[diffStart:origEnd],
		mut[diffStart:mutEnd],
		orig[origEnd:origEnd+trailing],
	)
}

func formatHunk(skipped int, lead, removed, added, trail []byte) []byte {
	ctxLines := bytes.Count(lead, []byte{'\n'}) + bytes.Count(trail, []byte{'\n'})
	fromCount := ctxLines + bytes.Count(removed, []byte{'\n'})
	toCount := ctxLines + bytes.Count(added, []byte{'\n'})

	var buf bytes.Buffer
	buf.WriteString("--- original\n+++ mutated\n@@ -")
	buf.WriteString(formatRange(skipped, fromCount))
	buf.WriteString(" +")
	buf.WriteString(formatRange(skipped, toCount))
	buf.WriteString(" @@\n")
	writePrefixed(&buf, ' ', lead)
	writePrefixed(&buf, '-', removed)
	writePrefixed(&buf, '+', added)
	writePrefixed(&buf, ' ', trail)

	return buf.Bytes()
}

func formatRange(start0, count int) string {
	switch count {
	case 0:
		return strconv.Itoa(start0) + ",0"
	case 1:
		return strconv.Itoa(start0 + 1)
	default:
		return strconv.Itoa(start0+1) + "," + strconv.Itoa(count)
	}
}

func writePrefixed(buf *bytes.Buffer, prefix byte, lines []byte) {
	for line := range bytes.Lines(lines) {
		buf.WriteByte(prefix)
		buf.Write(line)
	}
}

func ensureTrailingNewline(content []byte) []byte {
	if len(content) == 0 || bytes.HasSuffix(content, []byte{'\n'}) {
		return content
	}

	out := make([]byte, len(content)+1)
	copy(out, content)
	out[len(content)] = '\n'

	return out
}

func endsMidLine(b []byte) bool {
	return len(b) > 0 && !bytes.HasSuffix(b, []byte{'\n'})
}

func commonPrefixLen(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}

	return n
}

func commonSuffixLen(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[len(a)-1-i] != b[len(b)-1-i] {
			return i
		}
	}

	return n
}

func leadingContextStart(orig []byte, start int) int {
	for range diffContext {
		switch start {
		case 0:
			return 0
		default:
			start = bytes.LastIndexByte(orig[:start-1], '\n') + 1
		}
	}

	return start
}

func advanceLines(tail []byte, lines int) int {
	pos := 0

	for range lines {
		nl := bytes.IndexByte(tail[pos:], '\n')
		if nl < 0 {
			return len(tail)
		}

		pos += nl + 1
	}

	return pos
}
