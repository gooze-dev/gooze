package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestCompareWithStored(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{ShortPath: "a.go", FullPath: "/p/a.go"}}
	report := func(line int, id string, status rpt.TestStatus) m.Report {
		return m.Report{Source: source, Line: line, Result: m.Result{mgen.Arithmetic: {{MutationID: id, Status: status}}}}
	}
	spill := func(reports ...m.Report) pkg.FileSpill[m.Report] {
		s, err := pkg.FromSlice(reports)
		require.NoError(t, err)

		return s
	}

	stored := spill(
		report(3, "killed now", rpt.Survived),
		report(4, "covered now", rpt.NotCovered),
		report(5, "still alive", rpt.Survived),
		report(6, "was killed", rpt.Killed),
		report(7, "not tested now", rpt.Survived),
	)
	tested := spill(
		report(3, "killed now", rpt.Killed),
		report(4, "covered now", rpt.Killed),
		report(5, "still alive", rpt.Survived),
		report(6, "was killed", rpt.Survived),
		report(8, "brand new", rpt.Timeout),
		report(9, "new and killed", rpt.Killed),
	)

	since, err := compareWithStored(stored, tested)
	require.NoError(t, err)

	require.NotNil(t, since)
	assert.Equal(t, []Survivor{
		{Path: "a.go", Line: 3, Mutagen: "arithmetic", Status: rpt.Survived, MutationID: "killed now"},
		{Path: "a.go", Line: 4, Mutagen: "arithmetic", Status: rpt.NotCovered, MutationID: "covered now"},
	}, since.Killed, "the stored survivors the run killed, as they were stored")
	assert.Equal(t, 1, since.StillAlive)
	assert.Equal(t, 2, since.New, "a killed mutant that survives now, and a new one")
}

func TestCompareWithStored_NothingStoredToCompare(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{ShortPath: "a.go"}}
	tested, err := pkg.FromSlice([]m.Report{{Source: source, Result: m.Result{mgen.Arithmetic: {{MutationID: "a", Status: rpt.Survived}}}}})
	require.NoError(t, err)

	empty, err := pkg.FromSlice([]m.Report{{Source: source, Result: m.Result{mgen.Arithmetic: {{MutationID: "other", Status: rpt.Survived}}}}})
	require.NoError(t, err)

	since, err := compareWithStored(empty, tested)
	require.NoError(t, err)
	assert.Nil(t, since, "no tested mutant has a stored result")
}
