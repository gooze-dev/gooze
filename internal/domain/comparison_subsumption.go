package domain

import (
	"go/ast"
	"go/token"
	"slices"

	"gooze.dev/pkg/gooze/internal/domain/mutagens"
	m "gooze.dev/pkg/gooze/internal/model"
)

// subsumeComparisons keeps, of the mutants of the comparison expr, the
// equivalent ones and those whose replacements subsume the others (see
// mutagens.SufficientComparisons). An equivalent mutant differs from expr
// only in orderings that can't occur, so the others are told apart on the
// rest. Replacements an ignore or the build left out are no candidates.
func subsumeComparisons(expr ast.Node, mutations []m.Mutation, content []byte) []m.Mutation {
	bin, ok := expr.(*ast.BinaryExpr)
	if !ok {
		return mutations
	}

	replacement := func(mutation m.Mutation) token.Token {
		return comparisonToken(replacementOf(content, mutation.MutatedCode))
	}

	var impossible mutagens.Orderings

	for _, mutation := range mutations {
		if mutation.Equivalent != nil {
			impossible |= mutagens.Differs(bin.Op, replacement(mutation))
		}
	}

	var candidates []token.Token

	for _, mutation := range mutations {
		if mutation.Equivalent == nil {
			candidates = append(candidates, replacement(mutation))
		}
	}

	sufficient := mutagens.SufficientComparisons(bin.Op, candidates, impossible)

	return slices.DeleteFunc(slices.Clone(mutations), func(mutation m.Mutation) bool {
		return mutation.Equivalent == nil && !slices.Contains(sufficient, replacement(mutation))
	})
}

// comparisonToken returns the comparison operator spelled op, or
// token.ILLEGAL.
func comparisonToken(op string) token.Token {
	for _, t := range []token.Token{token.LSS, token.GTR, token.LEQ, token.GEQ, token.EQL, token.NEQ} {
		if t.String() == op {
			return t
		}
	}

	return token.ILLEGAL
}
