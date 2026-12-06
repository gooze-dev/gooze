package mutagens

import (
	"go/ast"
	"go/token"
	"strings"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// nonZero is the value a result of each predeclared type gets in a body
// mutant's second variant.
var nonZero = func() map[string]string {
	values := map[string]string{"bool": "true", "string": `"gooze"`}
	for _, number := range strings.Fields("int int8 int16 int32 int64 uint uint8 uint16 uint32 uint64 uintptr float32 float64 byte rune") {
		values[number] = "1"
	}

	return values
}()

// zeroLiterals are the literals of zero values.
var zeroLiterals = map[string]bool{"nil": true, "false": true, "0": true, `""`: true}

// GenerateBodyMutations replaces the body of a function with a fixed one:
// nothing, for a function without results; a return of the zero value of
// each result, as *new(T), and, when a result is a predeclared bool, number
// or string, a return with true, 1 or "gooze" for those. A function whose
// body can go without any test failing is pseudo-tested. A body that returns
// zero values already doesn't get the zero mutant.
func GenerateBodyMutations(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	fn, ok := n.(*ast.FuncDecl)
	// Equivalent mutant: a length is never negative, so == 0 is <= 0.
	if !ok || fn.Body == nil || len(fn.Body.List) == 0 { //gooze:ignore comparison
		return nil
	}

	start, end := nodeOffsets(fset, fn.Body)
	results := resultTypes(fn.Type, fset, content)

	bodies := []string{"{}"}
	if len(results) > 0 {
		bodies = returnBodies(results, returnsZeros(fn.Body))
	}

	mutations := make([]m.Mutation, 0, len(bodies))
	for _, body := range bodies {
		mutated := ensureTrailingNewline(replaceRange(content, start, end, body))
		mutations = append(mutations, m.Mutation{ID: mutationID(mutated), Source: source, Type: mgen.Body, MutatedCode: mutated})
	}

	return mutations
}

// returnBodies returns the bodies that return fixed values of results: zero
// values, unless the body returns them already, and true, 1 or "gooze" for
// the predeclared bool, number and string results, when there is one.
func returnBodies(results []string, zeroAlready bool) []string {
	zeros := make([]string, len(results))
	others := make([]string, len(results))
	changed := false

	for i, result := range results {
		zeros[i] = "*new(" + result + ")"
		others[i] = zeros[i]

		if value, ok := nonZero[result]; ok {
			others[i], changed = value, true
		}
	}

	var bodies []string

	if !zeroAlready {
		bodies = append(bodies, "{ return "+strings.Join(zeros, ", ")+" }")
	}

	if changed {
		bodies = append(bodies, "{ return "+strings.Join(others, ", ")+" }")
	}

	return bodies
}

// resultTypes returns the type of each result of fn, as code, once per name.
func resultTypes(fn *ast.FuncType, fset *token.FileSet, content []byte) []string {
	if fn.Results == nil {
		return nil
	}

	var types []string

	for _, field := range fn.Results.List {
		start, end := nodeOffsets(fset, field.Type)
		for range max(len(field.Names), 1) {
			types = append(types, string(content[start:end]))
		}
	}

	return types
}

// returnsZeros reports whether body is a single return of zero literals:
// nil, false, 0 or "".
func returnsZeros(body *ast.BlockStmt) bool {
	ret, ok := body.List[0].(*ast.ReturnStmt)
	// Equivalent mutant: the body isn't empty, so > 1 is != 1.
	if !ok || len(body.List) > 1 || len(ret.Results) == 0 { //gooze:ignore comparison
		return false
	}

	for _, result := range ret.Results {
		if !zeroLiterals[literal(result)] {
			return false
		}
	}

	return true
}

// literal returns the text of an identifier or a basic literal, or "".
func literal(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.BasicLit:
		return e.Value
	default:
		return ""
	}
}

// nodeOffsets returns the [start, end) offsets of n, a node of the file:
// its positions are always in the file.
func nodeOffsets(fset *token.FileSet, n ast.Node) (start, end int) {
	start, _ = offsetForPos(fset, n.Pos())
	end, _ = offsetForPos(fset, n.End())

	return start, end
}
