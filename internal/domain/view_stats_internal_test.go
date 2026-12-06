package domain

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func counts(killed, survived int) rpt.Summary {
	return rpt.Summary{Total: killed + survived, Killed: killed, Survived: survived}
}

func TestStatsTally(t *testing.T) {
	var tally statsTally

	tally.add("calc/add.go", "Add", counts(3, 1))
	tally.add("calc/add.go", "Add", counts(1, 0))
	tally.add("calc/sub.go", "Sub", counts(1, 4))
	tally.add("calc/sub.go", "", counts(2, 0))
	tally.add("calc/mul.go", "Mul", counts(2, 0))
	tally.add("calc/div.go", "Div", rpt.Summary{Total: 2, Error: 2})
	tally.add("main.go", "main", counts(1, 1))

	stats := tally.stats(2)

	assert.Equal(t, []PackageStats{
		{Package: ".", Files: 1, Functions: 1, Summary: counts(1, 1), MedianScore: 0.5, MinScore: 0.5, Scored: true},
		{
			Package: "./calc", Files: 4, Functions: 4,
			Summary:     rpt.Summary{Total: 16, Killed: 9, Survived: 5, Error: 2},
			MedianScore: 0.8, MinScore: 0.2, Scored: true,
		},
	}, stats.Packages, "Div has no scored mutant")

	assert.Equal(t, []FunctionStats{
		{Path: "calc/sub.go", Name: "Sub", Summary: counts(1, 4)},
		{Path: "main.go", Name: "main", Summary: counts(1, 1)},
	}, stats.Weakest, "lowest score first, at most n, none at 100%")
}

func TestStatsTally_TiesAndUnscoredPackages(t *testing.T) {
	var tally statsTally

	tally.add("b/b.go", "B", counts(1, 1))
	tally.add("a/a.go", "A2", counts(2, 2))
	tally.add("a/a.go", "A1", counts(1, 1))
	tally.add("e/e.go", "", counts(1, 0))

	stats := tally.stats(10)

	assert.Equal(t, []string{"A2", "A1", "B"}, functionNames(stats.Weakest), "ties: more survivors first, then path and name")
	assert.Equal(t, PackageStats{Package: "./e", Files: 1, Summary: counts(1, 0)}, stats.Packages[2], "no function, no function scores")
}

func TestMedian(t *testing.T) {
	assert.InDelta(t, 2.0, median([]float64{3, 1, 2}), 1e-9)
	assert.InDelta(t, 2.5, median([]float64{4, 1, 3, 2}), 1e-9)
	assert.InDelta(t, 7.0, median([]float64{7}), 1e-9)
}

func functionNames(functions []FunctionStats) []string {
	names := make([]string, 0, len(functions))
	for _, function := range functions {
		names = append(names, function.Name)
	}

	return names
}

// lineFuncs names functions by line for the sources it knows.
type lineFuncs map[string]map[int]string

func (f lineFuncs) FuncNames(_ context.Context, source rpt.Source) (func(int) string, bool) {
	names, ok := f[source.Key()]
	if !ok {
		return nil, false
	}

	return func(line int) string { return names[line] }, true
}

func TestFunctionStats_Against(t *testing.T) {
	f := FunctionStats{Summary: rpt.Summary{Total: 20, Killed: 5, Survived: 1, NotCovered: 2, Timeout: 3, Skipped: 4, Error: 5}}
	assert.Equal(t, 10, f.Against())
}

func TestStatsTally_WeakestLeavesOutFullScoresAndCapsTheList(t *testing.T) {
	var tally statsTally

	tally.add("a/a.go", "Full", counts(3, 0))

	for i := range 12 {
		tally.add("a/a.go", fmt.Sprintf("F%02d", i), counts(1, 1))
	}

	stats := tally.stats(weakestFunctions)
	assert.Len(t, stats.Weakest, 10)
	tally.add("a/a.go", "One", counts(0, 1))

	names := functionNames(tally.stats(20).Weakest)
	assert.NotContains(t, names, "Full", "a function at 100%")
	assert.Contains(t, names, "One", "a function with one scored mutation")
}

// locatingMutagen is a Mutagen that names functions.
type locatingMutagen struct {
	Mutagen
	lineFuncs
}

func TestWorkflow_FuncCache(t *testing.T) {
	locating := &workflow{mutagen: locatingMutagen{lineFuncs: lineFuncs{}}}

	assert.NotNil(t, locating.funcCache(context.Background(), true))
	assert.Nil(t, locating.funcCache(context.Background(), false), "no --stats")
	assert.Nil(t, (&workflow{}).funcCache(context.Background(), true), "a mutagen that can't name functions")
}

func TestStatsTally_TimeoutsKilled(t *testing.T) {
	var tally statsTally

	tally.add("a/a.go", "A", rpt.Summary{Total: 2, Killed: 1, Timeout: 1, TimeoutsKilled: true})

	stats := tally.stats(10)
	assert.InDelta(t, 1.0, stats.Packages[0].MinScore, 1e-9, "a timeout counts as killed")
	assert.Empty(t, stats.Weakest)
	assert.Zero(t, FunctionStats{Summary: rpt.Summary{Timeout: 3, TimeoutsKilled: true}}.Against())
}
