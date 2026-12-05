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

// subsume is subsumeComparisons that counts the mutants it leaves out.
func (c *buildChecks) subsume(expr ast.Node, mutations []m.Mutation, content []byte) []m.Mutation {
	kept := subsumeComparisons(expr, mutations, content)
	c.subsumed += len(mutations) - len(kept)

	return kept
}

// orderedOperands reports whether type information knows an operand of n,
// a comparison, to be an integer or a string: then less, equal and greater
// are the only outcomes, which subsumeComparisons relies on. Floats have a
// fourth (NaN), and an operand of unknown type may have no order, so their
// comparisons keep every replacement.
func (c *buildChecks) orderedOperands(n ast.Node) bool {
	bin, ok := n.(*ast.BinaryExpr)
	if !ok {
		return false
	}

	x, y := c.spanOf(bin.X), c.spanOf(bin.Y)

	return c.typed.integers[x] || c.typed.integers[y] || c.typed.strings[x] || c.typed.strings[y]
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
