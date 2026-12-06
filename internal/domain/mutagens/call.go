package mutagens

import (
	"go/ast"
	"go/token"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// CallMutations are the mutants of a call that type information says build:
// Swap, when HasSwap is set, are the offsets of two arguments of the same
// type to swap; Zero an argument to replace with ZeroCode, when it isn't "";
// and Result the zero value to replace the whole call with, when it isn't "".
type CallMutations struct {
	Swap     [2][2]int
	HasSwap  bool
	Zero     [2]int
	ZeroCode string
	Result   string
}

// GenerateCallMutations is GenerateCallMutationsWith without type
// information: it knows no call's mutants, so it generates none.
func GenerateCallMutations(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	return GenerateCallMutationsWith(n, fset, content, source, Facts{})
}

// GenerateCallMutationsWith changes what crosses a call (Facts.Calls): two
// arguments of the same type swapped, an argument made its zero value, and a
// result made the zero value. A test that checks only that a dependency was
// called, as with a loose mock matcher, lets these mutants survive.
func GenerateCallMutationsWith(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source, facts Facts) []m.Mutation {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return nil
	}

	start, ok1 := offsetForPos(fset, call.Pos())
	end, ok2 := offsetForPos(fset, call.End())

	fact, known := facts.Calls[[2]int{start, end}]
	// Equivalent mutant: a call of the file always has offsets.
	if !ok1 || !ok2 || !known { //gooze:ignore logical
		return nil
	}

	var mutated [][]byte

	if fact.HasSwap {
		a, b := fact.Swap[0], fact.Swap[1]
		swapped := replaceRange(content, b[0], b[1], string(content[a[0]:a[1]]))
		mutated = append(mutated, replaceRange(swapped, a[0], a[1], string(content[b[0]:b[1]])))
	}

	if fact.ZeroCode != "" {
		mutated = append(mutated, replaceRange(content, fact.Zero[0], fact.Zero[1], fact.ZeroCode))
	}

	if fact.Result != "" {
		mutated = append(mutated, replaceRange(content, start, end, fact.Result))
	}

	mutations := make([]m.Mutation, 0, len(mutated))
	for _, code := range mutated {
		mutations = append(mutations, m.Mutation{ID: mutationID(code), Source: source, Type: mgen.Call, MutatedCode: code})
	}

	return mutations
}
