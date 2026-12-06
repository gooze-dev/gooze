package domain

import (
	"context"
	"slices"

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
