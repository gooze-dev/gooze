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

func sourceOf(path, hash string) rpt.Source {
	return rpt.Source{Origin: &rpt.File{ShortPath: path, FullPath: "/p/" + path, Hash: hash}}
}

func reportOf(source rpt.Source, line int, id string, status rpt.TestStatus) m.Report {
	return m.Report{Source: source, Line: line, Result: m.Result{mgen.Arithmetic: {{MutationID: id, Status: status}}}}
}

func spillOf(t *testing.T, reports ...m.Report) pkg.FileSpill[m.Report] {
	t.Helper()

	s, err := pkg.FromSlice(reports)
	require.NoError(t, err)

	return s
}

func TestCompareWithStored(t *testing.T) {
	a := sourceOf("a.go", "a1")
	stored := spillOf(t,
		reportOf(a, 3, "killed now", rpt.Survived),
		reportOf(a, 4, "covered now", rpt.NotCovered),
		reportOf(a, 5, "still alive", rpt.Survived),
		reportOf(a, 6, "was killed", rpt.Killed),
		reportOf(a, 7, "not tested now", rpt.Survived),
	)
	tested := spillOf(t,
		reportOf(a, 3, "killed now", rpt.Killed),
		reportOf(a, 4, "covered now", rpt.Killed),
		reportOf(a, 5, "still alive", rpt.Survived),
		reportOf(a, 6, "was killed", rpt.Survived),
		reportOf(a, 8, "first tested", rpt.Timeout),
	)

	since, err := compareWithStored(stored, tested, false)
	require.NoError(t, err)

	require.NotNil(t, since)
	assert.Equal(t, []Survivor{
		{Path: "a.go", Line: 3, Mutagen: "arithmetic", Status: rpt.Survived, MutationID: "killed now"},
		{Path: "a.go", Line: 4, Mutagen: "arithmetic", Status: rpt.NotCovered, MutationID: "covered now"},
	}, since.Killed, "the stored survivors the run killed, as they were stored")
	assert.Equal(t, 1, since.StillAlive)
	assert.Equal(t, 1, since.NewlySurviving, "a killed mutant that survives now; one without a stored result isn't counted")
	assert.Zero(t, since.Edited)
}

func TestCompareWithStored_EditedSourcesAreNotCompared(t *testing.T) {
	stored := spillOf(t,
		reportOf(sourceOf("a.go", "a9"), 3, "a old", rpt.Survived),
		reportOf(sourceOf("a.go", "a9"), 4, "a old killed", rpt.Killed),
		reportOf(sourceOf("b.go", "b1"), 3, "b", rpt.Survived),
	)
	tested := spillOf(t,
		reportOf(sourceOf("a.go", "a1"), 3, "a new", rpt.Survived),
		reportOf(sourceOf("b.go", "b1"), 3, "b", rpt.Killed),
	)

	since, err := compareWithStored(stored, tested, false)
	require.NoError(t, err)

	require.NotNil(t, since)
	assert.Len(t, since.Killed, 1)
	assert.Equal(t, 1, since.Edited, "a.go's stored survivor, in a file edited since")
	assert.Zero(t, since.NewlySurviving)
}

func TestCompareWithStored_TimeoutsKilled(t *testing.T) {
	a := sourceOf("a.go", "a1")
	stored := spillOf(t, reportOf(a, 3, "timed out", rpt.Timeout), reportOf(a, 4, "survived", rpt.Survived), reportOf(a, 5, "killed", rpt.Killed),
		reportOf(a, 6, "still", rpt.Survived), reportOf(a, 7, "uncovered", rpt.Survived))
	tested := spillOf(t, reportOf(a, 3, "timed out", rpt.Killed), reportOf(a, 4, "survived", rpt.Timeout), reportOf(a, 5, "killed", rpt.Timeout),
		reportOf(a, 6, "still", rpt.Survived), reportOf(a, 7, "uncovered", rpt.NotCovered))

	since, err := compareWithStored(stored, tested, true)
	require.NoError(t, err)

	require.NotNil(t, since)
	assert.Equal(t, []Survivor{{Path: "a.go", Line: 4, Mutagen: "arithmetic", Status: rpt.Survived, MutationID: "survived"}}, since.Killed,
		"a survivor that times out now counts as killed; a stored timeout counted as killed already")
	assert.Equal(t, 2, since.StillAlive, "survived, and not covered now")
	assert.Zero(t, since.NewlySurviving, "a killed mutant that times out now is still killed")
}

func TestCompareWithStored_SameIDOfAnotherMutagen(t *testing.T) {
	a := sourceOf("a.go", "a1")
	stored := spillOf(t, m.Report{Source: a, Line: 3, Result: m.Result{mgen.Arithmetic: {{MutationID: "x", Status: rpt.Survived}}, mgen.Boolean: {{MutationID: "x", Status: rpt.Killed}}}})
	tested := spillOf(t, m.Report{Source: a, Line: 3, Result: m.Result{mgen.Arithmetic: {{MutationID: "x", Status: rpt.Killed}}, mgen.Boolean: {{MutationID: "x", Status: rpt.Killed}}}})

	since, err := compareWithStored(stored, tested, false)
	require.NoError(t, err)

	require.NotNil(t, since)
	assert.Len(t, since.Killed, 1, "the arithmetic mutant only")
}

func TestCompareWithStored_NothingStoredToCompare(t *testing.T) {
	tested := spillOf(t, reportOf(sourceOf("a.go", "a1"), 3, "a", rpt.Survived))

	since, err := compareWithStored(spillOf(t, reportOf(sourceOf("a.go", "a1"), 3, "other", rpt.Survived)), tested, false)
	require.NoError(t, err)
	assert.Nil(t, since, "no tested mutant has a stored result")

	since, err = compareWithStored(spillOf(t), tested, false)
	require.NoError(t, err)
	assert.Nil(t, since, "nothing stored")
}

func TestCompareWithStored_OnlyEditedSources(t *testing.T) {
	stored := spillOf(t, reportOf(sourceOf("a.go", "a1"), 3, "a old", rpt.Survived))
	tested := spillOf(t, reportOf(sourceOf("a.go", "a2"), 3, "a new", rpt.Survived))

	since, err := compareWithStored(stored, tested, false)
	require.NoError(t, err)

	require.NotNil(t, since, "edited files are worth a word")
	assert.Equal(t, 1, since.Edited)
}
