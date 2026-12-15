package domain

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strconv"
)

// shortcut: functions whose expanded schemata exceeds 256 KiB fall back to per-mutant overlay; batch per-function if large functions dominate.
var maxSchemataFuncBytes = 256 << 10

var schemataDiagRe = regexp.MustCompile(SchemataFilePrefix + `([^/\s\\:]+):(\d+):`)

var schemataNewline = []byte{'\n'}

type schemataWriter struct {
	out      bytes.Buffer
	line     int
	lineFile string
}

func (w *schemataWriter) write(b []byte) {
	w.out.Write(b)
	w.line += bytes.Count(b, schemataNewline)
}

func (w *schemataWriter) writeLine(lineNum int) {
	if len(w.lineFile) == 0 {
		return
	}

	if b := w.out.Bytes(); len(b) > 0 && b[len(b)-1] != '\n' {
		w.write(schemataNewline)
	}

	w.write([]byte("//line " + w.lineFile + ":" + strconv.Itoa(lineNum) + "\n"))
}

type mutantEdit struct {
	id         string
	start, end int
	repl       []byte
}

type mutantLineRange struct {
	id         string
	start, end int
}

// buildFileSchemata rewrites original so eligible function-body mutants in edits
// are selectable at runtime through SchemataIdent. When lineFile is non-empty,
// //line directives preserve original file and line numbers in stack traces.
func buildFileSchemata(lineFile string, original []byte, edits []mutantEdit, excluded map[string]bool) (pkgName string, code []byte, ranges []mutantLineRange, err error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, "", original, 0)
	if err != nil {
		return "", nil, nil, err
	}

	tokFile := fset.File(file.Pos())
	w := schemataWriter{line: 1, lineFile: lineFile}
	cursor := tokFile.Offset(file.Package)
	w.write(original[:cursor])
	w.writeLine(tokFile.Line(file.Package))

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || hasLabeledStmt(fn.Body) {
			continue
		}

		innerStart, innerEnd := tokFile.Offset(fn.Body.Lbrace)+1, tokFile.Offset(fn.Body.Rbrace)
		origBody := original[innerStart:innerEnd]
		matched := matchingEdits(edits, excluded, innerStart, innerEnd)

		if len(matched) == 0 || len(origBody)*len(matched) > maxSchemataFuncBytes {
			continue
		}

		w.write(original[cursor:innerStart])
		ranges = append(ranges, w.appendFuncSwitch(origBody, innerStart, tokFile.Line(fn.Body.Lbrace), tokFile.Line(fn.Body.Rbrace), matched)...)
		cursor = innerEnd
	}

	if len(ranges) == 0 {
		return file.Name.Name, nil, nil, nil
	}

	w.write(original[cursor:])

	return file.Name.Name, w.out.Bytes(), ranges, nil
}

func (w *schemataWriter) appendFuncSwitch(origBody []byte, innerStart, startOrigLine, endOrigLine int, edits []mutantEdit) []mutantLineRange {
	ranges := make([]mutantLineRange, 0, len(edits))

	w.write([]byte("\nswitch " + SchemataIdent + " {\n"))

	for _, edit := range edits {
		startLine := w.line

		w.write([]byte("case " + strconv.Quote(edit.id) + ":\n"))
		w.writeLine(startOrigLine)
		w.write(origBody[:edit.start-innerStart])
		w.write(edit.repl)
		w.write(origBody[edit.end-innerStart:])
		w.write(schemataNewline)

		ranges = append(ranges, mutantLineRange{id: edit.id, start: startLine, end: w.line - 1})
	}

	w.write([]byte("default:\n"))
	w.writeLine(startOrigLine)
	w.write(origBody)
	w.write([]byte("\n}\n"))
	w.writeLine(endOrigLine)

	return ranges
}

func matchingEdits(edits []mutantEdit, excluded map[string]bool, start, end int) []mutantEdit {
	var matched []mutantEdit

	for _, edit := range edits {
		if !excluded[edit.id] && edit.start >= start && edit.end <= end {
			matched = append(matched, edit)
		}
	}

	return matched
}

func hasLabeledStmt(body *ast.BlockStmt) bool {
	found := false

	ast.Inspect(body, func(n ast.Node) bool {
		_, isLabel := n.(*ast.LabeledStmt)
		found = found || isLabel

		return !found
	})

	return found
}

// diffRange returns the minimal byte range [start, end) in original replaced by
// repl to produce mutated.
func diffRange(original, mutated []byte) (start, end int, repl []byte, ok bool) {
	prefix := firstDifference(original, mutated)
	if prefix < 0 {
		return 0, 0, nil, false
	}

	end, mutEnd := len(original), len(mutated)
	for range min(end, mutEnd) - prefix {
		if original[end-1] != mutated[mutEnd-1] {
			break
		}

		end--
		mutEnd--
	}

	return prefix, end, slices.Clone(mutated[prefix:mutEnd]), true
}

// offendingMutants maps Go compiler "file:line:" errors back to mutant IDs.
func offendingMutants(compileOutput string, byBase map[string][]mutantLineRange) map[string]bool {
	offending := map[string]bool{}

	for _, match := range schemataDiagRe.FindAllStringSubmatch(compileOutput, -1) {
		lineNum, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}

		for _, r := range byBase[match[1]] {
			if lineNum >= r.start && lineNum <= r.end {
				offending[r.id] = true
			}
		}
	}

	return offending
}
