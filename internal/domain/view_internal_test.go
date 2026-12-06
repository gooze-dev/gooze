package domain

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestMatchesPaths(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{ShortPath: "internal/domain/view.go", FullPath: "/src/gooze/internal/domain/view.go"}}

	tests := []struct {
		patterns []m.Path
		want     bool
	}{
		{patterns: nil, want: true},
		{patterns: []m.Path{"./..."}, want: true},
		{patterns: []m.Path{"..."}, want: true},
		{patterns: []m.Path{"./internal/..."}, want: true},
		{patterns: []m.Path{"internal/domain/..."}, want: true},
		{patterns: []m.Path{"./internal/domain"}, want: true},
		{patterns: []m.Path{"internal/domain/"}, want: true},
		{patterns: []m.Path{"internal/domain/view.go"}, want: true},
		{patterns: []m.Path{"/src/gooze/internal/..."}, want: true},
		{patterns: []m.Path{"/src/gooze/internal/domain/view.go"}, want: true},
		{patterns: []m.Path{"cmd/...", "internal/domain"}, want: true},
		{patterns: []m.Path{"./internal"}, want: false},
		{patterns: []m.Path{"internal/dom/..."}, want: false},
		{patterns: []m.Path{"internal/domain/workflow.go"}, want: false},
		{patterns: []m.Path{"/other/..."}, want: false},
		{patterns: []m.Path{"view.go"}, want: false},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, matchesPaths(source, tt.patterns), "%v", tt.patterns)
	}

	assert.False(t, matchesPaths(rpt.Source{}, []m.Path{"./..."}), "a source without origin matches only without patterns")

	root := rpt.Source{Origin: &rpt.File{ShortPath: "main.go"}}
	assert.True(t, matchesPaths(root, []m.Path{"."}), "\".\" matches files in the module root")
	assert.False(t, matchesPaths(source, []m.Path{"."}), "\".\" is not recursive")
	assert.False(t, matchesPaths(source, []m.Path{"-x/..."}), "a directory sorting before \".\" is not the root")

	absoluteOnly := rpt.Source{Origin: &rpt.File{FullPath: "/elsewhere/a.go"}}
	assert.False(t, matchesPaths(absoluteOnly, []m.Path{"./..."}), "relative patterns need a module-relative path")
	assert.True(t, matchesPaths(absoluteOnly, []m.Path{"/elsewhere/..."}))
	assert.True(t, matchesPaths(rpt.Source{}, nil))
}

func TestTopFiles(t *testing.T) {
	files := []FileSummary{
		{Path: "a.go", Summary: rpt.Summary{Total: 9, Killed: 9}},
		{Path: "b.go", Summary: rpt.Summary{Total: 9, Killed: 5, Survived: 2, NotCovered: 1, Timeout: 1}},
		{Path: "c.go", Summary: rpt.Summary{Total: 9, Killed: 6, Survived: 3}},
		{Path: "d.go", Summary: rpt.Summary{Total: 9, Killed: 6, Survived: 1, Error: 2}},
		{Path: "e.go", Summary: rpt.Summary{Total: 9, Killed: 6, Survived: 3}},
		{Path: "f.go", Summary: rpt.Summary{Total: 9, Killed: 4, Skipped: 5}},
	}

	assert.Equal(t, []string{"f.go", "b.go", "c.go", "e.go"}, paths(topFiles(files, 4)), "most mutants against the score first, then by path")
	assert.Equal(t, []string{"f.go", "b.go", "c.go", "e.go", "d.go", "a.go"}, paths(topFiles(files, 6)))
	assert.Equal(t, []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go"}, paths(files), "the files keep their order")
}

func paths(files []FileSummary) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		out = append(out, file.Path)
	}

	return out
}

func TestShapeSummary_TopOfEveryFileOrMoreKeepsThePathOrder(t *testing.T) {
	summary := ReportSummary{Files: []FileSummary{
		{Path: "a.go", Summary: rpt.Summary{Total: 1, Killed: 1}},
		{Path: "b.go", Summary: rpt.Summary{Total: 3, Survived: 3}},
	}}

	for _, top := range []int{2, 3} {
		shapeSummary(&summary, ViewArgs{Top: top})

		assert.Equal(t, []string{"a.go", "b.go"}, paths(summary.Files), "top %d", top)
		assert.Zero(t, summary.HiddenFiles, "top %d", top)
	}
}

func TestSummarizeView_Slowest(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{ShortPath: "a.go", FullPath: "/p/a.go", Hash: "a"}}
	diff := func(line int) *[]byte {
		d := fmt.Appendf(nil, "--- original\n+++ mutated\n@@ -%d +%d @@\n-a\n+b\n", line, line)
		return &d
	}
	reports, err := pkg.FromSlice([]m.Report{
		{Source: source, Line: 3, Result: m.Result{mgen.Arithmetic: {{MutationID: "1", Status: rpt.Killed, Duration: 2 * time.Second}}}},
		{Source: source, Diff: diff(7), Result: m.Result{
			mgen.Comparison: {{MutationID: "3", Status: rpt.Survived, Duration: time.Second}, {MutationID: "2", Status: rpt.Killed, Duration: time.Second}},
			mgen.Arithmetic: {{MutationID: "4", Status: rpt.Killed, Duration: time.Second}},
		}},
		{Source: source, Diff: diff(9), Result: m.Result{mgen.Comparison: {{MutationID: "5", Status: rpt.NotCovered}}}},
		{Source: source, Line: 11, Result: m.Result{mgen.Comparison: {{MutationID: "6", Status: rpt.Killed, Duration: 1}}}},
	})
	require.NoError(t, err)

	t.Run("lists the slowest first, ties by place, mutagen and id", func(t *testing.T) {
		summary, err := summarizeView(reports, summaryOptions{slowest: 4})
		require.NoError(t, err)

		assert.Equal(t, []SlowMutant{
			{Path: "a.go", Line: 3, Mutagen: "arithmetic", MutationID: "1", Duration: 2 * time.Second},
			{Path: "a.go", Line: 7, Mutagen: "arithmetic", MutationID: "4", Duration: time.Second},
			{Path: "a.go", Line: 7, Mutagen: "comparison", MutationID: "2", Duration: time.Second},
			{Path: "a.go", Line: 7, Mutagen: "comparison", MutationID: "3", Duration: time.Second},
		}, summary.Slowest)
	})

	t.Run("keeps a mutant no test ran out", func(t *testing.T) {
		summary, err := summarizeView(reports, summaryOptions{slowest: 9})
		require.NoError(t, err)

		assert.Len(t, summary.Slowest, 5)
		assert.Equal(t, 11, summary.Slowest[4].Line)
	})

	t.Run("lists one", func(t *testing.T) {
		summary, err := summarizeView(reports, summaryOptions{slowest: 1})
		require.NoError(t, err)

		assert.Equal(t, "1", summary.Slowest[0].MutationID)
		assert.Len(t, summary.Slowest, 1)
	})

	t.Run("collects none unasked", func(t *testing.T) {
		summary, err := summarizeView(reports, summaryOptions{slowest: 0})
		require.NoError(t, err)

		assert.Empty(t, summary.Slowest)
	})
}

func TestKeepSlowest(t *testing.T) {
	var held []SlowMutant
	for _, d := range []time.Duration{3, 1, 5, 4, 2} {
		held = keepSlowest(held, SlowMutant{Line: int(d), Duration: d}, 3)
	}

	assert.Equal(t, []SlowMutant{{Line: 5, Duration: 5}, {Line: 4, Duration: 4}, {Line: 3, Duration: 3}}, held)
	assert.Empty(t, keepSlowest(nil, SlowMutant{Duration: 1}, 0), "none asked for")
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

	var logs bytes.Buffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	summary, err := summarizeView(reports, summaryOptions{funcs: newFuncCache(context.Background(), locator)})
	require.NoError(t, err)

	require.NotNil(t, summary.Stats)
	assert.Equal(t, []PackageStats{{
		Package: "./calc", Files: 2, Functions: 2,
		Summary:     rpt.Summary{Total: 4, Killed: 2, Survived: 2},
		MedianScore: 0.75, MinScore: 0.5, Scored: true,
	}}, summary.Stats.Packages, "a source that is gone counts in its package, not in a function")
	assert.Equal(t, 1, strings.Count(logs.String(), "source=calc/gone.go"), "warned about once")
	assert.NotContains(t, logs.String(), "calc/add.go")
	assert.Equal(t, []FunctionStats{{Path: "calc/add.go", Name: "Add", Summary: counts(1, 1)}}, summary.Stats.Weakest)

	summary, err = summarizeView(reports, summaryOptions{funcs: newFuncCache(context.Background(), locator), timeoutsKilled: true})
	require.NoError(t, err)
	assert.True(t, summary.Stats.Packages[0].TimeoutsKilled, "threshold.timeouts: killed")

	summary, err = summarizeView(reports, summaryOptions{slowest: 0})
	require.NoError(t, err)
	assert.Nil(t, summary.Stats, "not asked for")
}

func TestSummarizeView_PseudoTested(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{ShortPath: "a.go", FullPath: "/p/a.go", Hash: "a"}}
	reports, err := pkg.FromSlice([]m.Report{
		{Source: source, Line: 3, Result: m.Result{mgen.Body: {{MutationID: "1", Status: rpt.Survived}}}},
		{Source: source, Line: 3, Result: m.Result{mgen.Body: {{MutationID: "2", Status: rpt.Survived}}}},
		{Source: source, Line: 9, Result: m.Result{mgen.Body: {{MutationID: "3", Status: rpt.Survived}, {MutationID: "4", Status: rpt.Killed}}}},
		{Source: source, Line: 12, Result: m.Result{mgen.Body: {{MutationID: "5", Status: rpt.NotCovered}}}},
		{Source: source, Line: 15, Result: m.Result{mgen.Arithmetic: {{MutationID: "6", Status: rpt.Survived}}}},
		{Source: source, Line: 18, Result: m.Result{mgen.Body: {{MutationID: "7", Status: rpt.Survived}, {MutationID: "8", Status: rpt.Timeout}}}},
	})
	require.NoError(t, err)

	summary, err := summarizeView(reports, summaryOptions{names: newFuncCache(context.Background(), lineFuncs{"a.go": {3: "Add"}})})
	require.NoError(t, err)

	assert.Equal(t, []PseudoTested{{Path: "a.go", Line: 3, Function: "Add", Mutants: 2}}, summary.PseudoTested,
		"every body mutant of Add survived; one of line 9 was killed, line 12's ran no test, line 15 has no body mutant, line 18's hung the tests")

	summary, err = summarizeView(reports, summaryOptions{})
	require.NoError(t, err)
	assert.Equal(t, []PseudoTested{{Path: "a.go", Line: 3, Mutants: 2}}, summary.PseudoTested, "without names")
}

func TestNamesShown(t *testing.T) {
	assert.True(t, namesShown(ViewArgs{}), "the default text summary")
	assert.True(t, namesShown(ViewArgs{Format: FormatText}))
	assert.True(t, namesShown(ViewArgs{Format: FormatGitHub}), "annotations, then the text summary")
	assert.False(t, namesShown(ViewArgs{Format: FormatCodeClimate}))
	assert.False(t, namesShown(ViewArgs{Format: FormatMetrics, Writes: []ReportWrite{{Format: FormatCodeClimate}}}))
	assert.False(t, namesShown(ViewArgs{Summary: true}), "a brief summary lists no function")
	assert.False(t, namesShown(ViewArgs{Format: FormatSARIF}))
	assert.True(t, namesShown(ViewArgs{Format: FormatMetrics, Writes: []ReportWrite{{Format: FormatSARIF}, {Format: FormatText}}}), "a text file holds the whole summary")
	assert.False(t, namesShown(ViewArgs{Summary: true, Writes: []ReportWrite{{Format: FormatCodeClimate}}}))
}
