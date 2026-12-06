package domain

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"

	"github.com/stretchr/testify/assert"
	m "gooze.dev/pkg/gooze/internal/model"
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

func TestSummarizeView_CollectsTheTestTime(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{ShortPath: "a.go", FullPath: "/p/a.go", Hash: "a"}}
	reports, err := pkg.FromSlice([]m.Report{
		{Source: source, Line: 3, Result: m.Result{mgen.Arithmetic: {{MutationID: "1", Status: rpt.Killed, Duration: 2 * time.Second}}}},
		{Source: source, Line: 7, Result: m.Result{mgen.Comparison: {{MutationID: "2", Status: rpt.Survived, Duration: time.Second}}}},
		{Source: source, Line: 9, Result: m.Result{mgen.Comparison: {{MutationID: "3", Status: rpt.NotCovered}}}},
		{Source: source, Line: 11, Result: m.Result{mgen.Comparison: {{MutationID: "4", Status: rpt.Killed, Duration: 1}}}},
	})
	require.NoError(t, err)

	summary, err := summarizeView(reports, nil)
	require.NoError(t, err)

	assert.ElementsMatch(t, []SlowMutant{
		{Path: "a.go", Line: 3, Mutagen: "arithmetic", Duration: 2 * time.Second},
		{Path: "a.go", Line: 7, Mutagen: "comparison", Duration: time.Second},
		{Path: "a.go", Line: 11, Mutagen: "comparison", Duration: 1},
	}, summary.Slowest, "a mutant no test ran has no time")
}

func TestShapeSummary_Slowest(t *testing.T) {
	all := []SlowMutant{
		{Path: "b.go", Line: 1, Duration: time.Second},
		{Path: "a.go", Line: 9, Duration: 3 * time.Second},
		{Path: "a.go", Line: 2, Duration: time.Second},
		{Path: "c.go", Line: 4, Duration: 2 * time.Second},
	}

	summary := ReportSummary{Slowest: slices.Clone(all)}
	shapeSummary(&summary, ViewArgs{Slowest: 3})
	assert.Equal(t, []SlowMutant{all[1], all[3], all[2]}, summary.Slowest, "slowest first, ties by place")

	summary = ReportSummary{Slowest: slices.Clone(all)}
	shapeSummary(&summary, ViewArgs{})
	assert.Nil(t, summary.Slowest, "not asked for")

	summary = ReportSummary{Slowest: slices.Clone(all)}
	shapeSummary(&summary, ViewArgs{Slowest: 1})
	assert.Equal(t, []SlowMutant{all[1]}, summary.Slowest)

	summary = ReportSummary{Slowest: slices.Clone(all)}
	shapeSummary(&summary, ViewArgs{Slowest: 9})
	assert.Len(t, summary.Slowest, 4)
}
