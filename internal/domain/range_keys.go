package domain

import (
	"context"
	"go/constant"
	"slices"

	"gooze.dev/pkg/gooze/internal/domain/mutagens"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// typeInfo is what type information tells the mutagens about a file: the
// spans of its string expressions (see dropStringOps), of its integer and
// unordered expressions (see buildChecks) and the comparison mutagen's facts.
type typeInfo struct {
	strings, integers, unordered map[Span]bool
	comparison                   mutagens.Facts
	// fixed are the string literals no mutant may change, and constants the
	// values of named constants that are case values or composite keys (see
	// ExprTypes).
	fixed     map[Span]bool
	constants map[Span]constant.Value
}

// comparisonFacts returns what type information tells the comparison
// mutagen about source (see mutagens.Facts): indexed range expressions,
// non-negative expressions, shadowed len/cap calls, and math type bounds.
// It knows nothing when types don't ask for comparison mutants or the mutagen
// has no type information.
func (mg *mutagen) comparisonFacts(ctx context.Context, source rpt.Source, types []mgen.Type) mutagens.Facts {
	if mg.types == nil || !slices.Contains(types, mgen.Comparison) {
		return mutagens.Facts{}
	}

	path := source.Origin.FullPath
	cf := mg.types.ComparisonFacts(ctx, path)

	bounds := map[[2]int]mutagens.Orderings{}

	for span, kind := range cf.TypeBounds {
		switch kind {
		case BoundLess:
			bounds[[2]int{span.Start, span.End}] = mutagens.Less
		case BoundGreater:
			bounds[[2]int{span.Start, span.End}] = mutagens.Greater
		default:
		}
	}

	return mutagens.Facts{
		Indexed:        spanSet(mg.types.IndexedExprs(ctx, path)),
		NonNegative:    spanSet(cf.NonNegative),
		ShadowedLenCap: spanSet(cf.ShadowedLenCap),
		TypeBounds:     bounds,
	}
}

func spanSet(spans map[Span]bool) map[[2]int]bool {
	out := make(map[[2]int]bool, len(spans))
	for span := range spans {
		out[[2]int{span.Start, span.End}] = true
	}

	return out
}
