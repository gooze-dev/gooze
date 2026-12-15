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
	out, cursor, line := bytes.Buffer{}, 0, 1
	nl := []byte{'\n'}
	write := func(b []byte) {
		out.Write(b)
		line += bytes.Count(b, nl)
	}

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

		write(original[cursor:innerStart])
		ranges = append(ranges, appendFuncSwitch(write, &line, origBody, innerStart, matched, lineFile, tokFile.Line(fn.Body.Lbrace), tokFile.Line(fn.Body.Rbrace))...)
		cursor = innerEnd
	}

	if len(ranges) == 0 {
		return file.Name.Name, nil, nil, nil
	}

	write(original[cursor:])

	return file.Name.Name, out.Bytes(), ranges, nil
}

func appendFuncSwitch(write func([]byte), line *int, origBody []byte, innerStart int, edits []mutantEdit, lineFile string, startOrigLine, endOrigLine int) []mutantLineRange {
	ranges := make([]mutantLineRange, 0, len(edits))
	bodyDirective, endDirective := lineDirective(lineFile, startOrigLine), lineDirective(lineFile, endOrigLine)

	write([]byte("\nswitch " + SchemataIdent + " {\n"))

	for _, edit := range edits {
		startLine := *line

		write([]byte("case " + strconv.Quote(edit.id) + ":\n"))
		write(bodyDirective)
		write(origBody[:edit.start-innerStart])
		write(edit.repl)
		write(origBody[edit.end-innerStart:])
		write([]byte{'\n'})

		ranges = append(ranges, mutantLineRange{id: edit.id, start: startLine, end: *line - 1})
	}

	write([]byte("default:\n"))
	write(bodyDirective)
	write(origBody)
	write([]byte("\n}\n"))
	write(endDirective)

	return ranges
}

func lineDirective(file string, lineNum int) []byte {
	if len(file) == 0 {
		return nil
	}

	return []byte("//line " + file + ":" + strconv.Itoa(lineNum) + "\n")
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
