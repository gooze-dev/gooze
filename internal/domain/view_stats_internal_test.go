package domain

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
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

func TestSummarizeView_Stats(t *testing.T) {
	file := func(path string) rpt.Source {
		return rpt.Source{Origin: &rpt.File{ShortPath: path, FullPath: "/p/" + path, Hash: path}}
	}
	reports, err := pkg.FromSlice([]m.Report{
		{Source: file("calc/add.go"), Line: 4, Result: m.Result{mgen.Arithmetic: {{MutationID: "1", Status: rpt.Killed}, {MutationID: "2", Status: rpt.Survived}}}},
		{Source: file("calc/add.go"), Line: 9, Result: m.Result{mgen.Arithmetic: {{MutationID: "3", Status: rpt.Killed}}}},
		{Source: file("calc/gone.go"), Line: 2, Result: m.Result{mgen.Arithmetic: {{MutationID: "4", Status: rpt.Survived}}}},
	})
	require.NoError(t, err)

	locator := lineFuncs{"calc/add.go": {4: "Add", 9: "Sub"}}

	summary, err := summarizeView(reports, nil, 0, newFuncCache(context.Background(), locator))
	require.NoError(t, err)

	require.NotNil(t, summary.Stats)
	assert.Equal(t, []PackageStats{{
		Package: "./calc", Files: 2, Functions: 2,
		Summary:     rpt.Summary{Total: 4, Killed: 2, Survived: 2},
		MedianScore: 0.75, MinScore: 0.5, Scored: true,
	}}, summary.Stats.Packages, "a source that is gone counts in its package, not in a function")
	assert.Equal(t, []FunctionStats{{Path: "calc/add.go", Name: "Add", Summary: counts(1, 1)}}, summary.Stats.Weakest)

	summary, err = summarizeView(reports, nil, 0, nil)
	require.NoError(t, err)
	assert.Nil(t, summary.Stats, "not asked for")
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
