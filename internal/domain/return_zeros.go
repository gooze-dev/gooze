package domain

import (
	"context"
	"slices"

	"gooze.dev/pkg/gooze/internal/domain/mutagens"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// returnZeros returns the zero values of the results of the return statements
// of source when types ask for return mutants and the mutagen has type
// information; otherwise nil.
func (mg *mutagen) returnZeros(ctx context.Context, source rpt.Source, types []mgen.Type) map[[2]int]string {
	if mg.types == nil || !slices.Contains(types, mgen.Return) {
		return nil
	}

	zeros := map[[2]int]string{}
	for span, zero := range mg.types.ReturnZeros(ctx, source.Origin.FullPath) {
		zeros[[2]int{span.Start, span.End}] = zero
	}

	return zeros
}

// CallFact holds the mutants of a call that build, from type information:
// Swap, when HasSwap is set, are two arguments of the same type to swap; Zero
// an argument to replace with ZeroCode, when it isn't ""; and Result the zero
// value to replace the call with, as x = f() assigns it, when it isn't "".
type CallFact struct {
	Swap     [2]Span
	HasSwap  bool
	Zero     Span
	ZeroCode string
	Result   string
}

// callFacts returns the mutants of the calls of source when types ask for
// call mutants and the mutagen has type information; otherwise nil.
func (mg *mutagen) callFacts(ctx context.Context, source rpt.Source, types []mgen.Type) map[[2]int]mutagens.CallMutations {
	if mg.types == nil || !slices.Contains(types, mgen.Call) {
		return nil
	}

	calls := map[[2]int]mutagens.CallMutations{}

	for span, fact := range mg.types.CallFacts(ctx, source.Origin.FullPath) {
		calls[[2]int{span.Start, span.End}] = mutagens.CallMutations{
			Swap:    [2][2]int{{fact.Swap[0].Start, fact.Swap[0].End}, {fact.Swap[1].Start, fact.Swap[1].End}},
			HasSwap: fact.HasSwap, Zero: [2]int{fact.Zero.Start, fact.Zero.End}, ZeroCode: fact.ZeroCode, Result: fact.Result,
		}
	}

	return calls
}
