package mutagens

import (
	"go/ast"
	"go/token"
	"slices"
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
		bodies = returnBodies(fn, results, returnsZeros(fn.Body), fset, content)
	}

	mutations := make([]m.Mutation, 0, len(bodies))
	for _, body := range bodies {
		mutated := ensureTrailingNewline(replaceRange(content, start, end, body))
		// Equivalent mutant: a body that returns these values already.
		if string(mutated) == string(ensureTrailingNewline(content)) { //gooze:ignore comparison
			continue
		}

		mutations = append(mutations, m.Mutation{ID: mutationID(mutated), Source: source, Type: mgen.Body, MutatedCode: mutated})
	}

	return mutations
}

// returnBodies returns the bodies of fn that return fixed values of
// results: zero values, unless the body returns them already, and true, 1
// or "gooze" for the predeclared bool, number and string results, when there
// is one, unless the body returns those already. A named result is zero in
// the new body, so it stands for its zero; for an unnamed one *new(T) does,
// unless a name of the signature shadows new or the type's package, when the
// body that needs it is left out.
func returnBodies(fn *ast.FuncDecl, results []string, zeroAlready bool, fset *token.FileSet, content []byte) []string {
	zeros := zeroValues(results, resultNames(fn.Type), shadowsZero(fn))
	others, changed := otherValues(zeros, results)

	var bodies []string

	if !zeroAlready && !slices.Contains(zeros, "") {
		bodies = append(bodies, "{ return "+strings.Join(zeros, ", ")+" }")
	}

	if changed && !slices.Contains(others, "") && !returnsValues(fn.Body, others, zeros, fset, content) {
		bodies = append(bodies, "{ return "+strings.Join(others, ", ")+" }")
	}

	return bodies
}

// zeroValues returns the zero value of each of results as code: its name
// among names, when there are names, else *new(T), or "" when shadowed.
func zeroValues(results, names []string, shadowed bool) []string {
	zeros := make([]string, len(results))

	for i, result := range results {
		switch {
		case names != nil:
			zeros[i] = names[i]
		case !shadowed:
			zeros[i] = "*new(" + result + ")"
		}
	}

	return zeros
}

// otherValues returns zeros with true, 1 or "gooze" for the predeclared bool,
// number and string results, and whether there is one.
func otherValues(zeros, results []string) ([]string, bool) {
	others := slices.Clone(zeros)
	changed := false

	for i, result := range results {
		if value, ok := nonZero[result]; ok {
			others[i], changed = value, true
		}
	}

	return others, changed
}

// resultNames returns the names of the results of fn, when every result has
// one other than _, or nil.
func resultNames(fn *ast.FuncType) []string {
	var names []string

	for _, field := range fn.Results.List {
		// Equivalent mutant: a length is never negative, so == 0 is <= 0.
		if len(field.Names) == 0 { //gooze:ignore comparison
			return nil
		}

		for _, name := range field.Names {
			// A result named _ can't be read.
			if name.Name == "_" {
				return nil
			}

			names = append(names, name.Name)
		}
	}

	return names
}

// shadowsZero reports whether a name fn's signature declares hides new, or
// the package of a result type, from its body.
func shadowsZero(fn *ast.FuncDecl) bool {
	declared := map[string]bool{}

	for _, list := range []*ast.FieldList{fn.Recv, fn.Type.TypeParams, fn.Type.Params, fn.Type.Results} {
		if list == nil {
			continue
		}

		for _, field := range list.List {
			for _, name := range field.Names {
				declared[name.Name] = true
			}
		}
	}

	shadowed := declared["new"]

	ast.Inspect(fn.Type.Results, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && declared[pkg.Name] {
				shadowed = true
			}
		}

		return true
	})

	return shadowed
}

// returnsValues reports whether body is a single return of values, with nil
// or a zero literal standing for a value that is its zero in zeros.
func returnsValues(body *ast.BlockStmt, values, zeros []string, fset *token.FileSet, content []byte) bool {
	ret, ok := body.List[0].(*ast.ReturnStmt)
	// Equivalent mutant: the body isn't empty, so > 1 is != 1; a return of
	// another count of values is a call's, which no value equals.
	if !ok || len(body.List) > 1 || len(ret.Results) != len(values) { //gooze:ignore comparison,logical
		return false
	}

	for i, result := range ret.Results {
		start, end := nodeOffsets(fset, result)
		code := string(content[start:end])

		if code != values[i] && (values[i] != zeros[i] || !zeroLiterals[code]) {
			return false
		}
	}

	return true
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
