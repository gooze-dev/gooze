package mutagens

import (
	"go/ast"
	"go/token"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// GenerateReturnMutations is GenerateReturnMutationsWith without type
// information: it knows no zero value, so it generates no mutant.
func GenerateReturnMutations(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	return GenerateReturnMutationsWith(n, fset, content, source, Facts{})
}

// GenerateReturnMutationsWith replaces each result of a return statement that
// facts know a zero value of (Facts.Zeros) with it: a returned error with nil,
// a computed number, string or bool with 0, "" or false, a pointer, slice,
// map, channel, func or interface with nil. A test that checks only that a
// call succeeds lets these mutants survive.
func GenerateReturnMutationsWith(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source, facts Facts) []m.Mutation {
	ret, ok := n.(*ast.ReturnStmt)
	if !ok {
		return nil
	}

	var mutations []m.Mutation

	for _, result := range ret.Results {
		start, ok := offsetForPos(fset, result.Pos())
		if !ok {
			continue
		}

		end, ok := offsetForPos(fset, result.End())
		if !ok {
			continue
		}

		zero, ok := facts.Zeros[[2]int{start, end}]
		if !ok {
			continue
		}

		mutated := replaceRange(content, start, end, zero)
		mutations = append(mutations, m.Mutation{ID: mutationID(mutated), Source: source, Type: mgen.Return, MutatedCode: mutated})
	}

	return mutations
}
