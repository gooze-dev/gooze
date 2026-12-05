package domain

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkg "gooze.dev/pkg/gooze/pkg"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"

	m "gooze.dev/pkg/gooze/internal/model"
)

func TestInterruptedOnly(t *testing.T) {
	for _, tc := range []struct {
		scope *rpt.Scope
		want  bool
	}{
		{scope: nil, want: false},
		{scope: &rpt.Scope{}, want: false},
		{scope: &rpt.Scope{Interrupted: true}, want: true},
		{scope: &rpt.Scope{Interrupted: true, Base: "main"}, want: false},
		{scope: &rpt.Scope{Interrupted: true, Lines: []rpt.LineRange{{Start: 1, End: 2}}}, want: false},
		{scope: &rpt.Scope{Interrupted: true, Run: "^Add$"}, want: false},
		{scope: &rpt.Scope{Interrupted: true, Mutagens: []string{"arithmetic"}}, want: false},
	} {
		assert.Equal(t, tc.want, interruptedOnly(tc.scope), "%+v", tc.scope)
	}
}

func TestOfTypes(t *testing.T) {
	report := m.Report{Result: m.Result{mgen.Arithmetic: nil}}
	old := mgen.Type{Name: mgen.Arithmetic.Name, Version: mgen.Arithmetic.Version - 1}

	assert.True(t, ofTypes(report, []mgen.Type{mgen.Boolean, mgen.Arithmetic}))
	assert.False(t, ofTypes(report, []mgen.Type{old}), "a result of another mutagen version is not resumed")
	assert.False(t, ofTypes(report, nil))
}

func TestRunError(t *testing.T) {
	failed := errors.New("dispatch failed")
	mutant := errors.New("workspace broken")

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	assert.ErrorIs(t, runError(context.Background(), failed, collectorResult{}), failed)
	assert.NoError(t, runError(context.Background(), nil, collectorResult{}))
	assert.NoError(t, runError(canceled, context.Canceled, collectorResult{}), "an interruption keeps the finished results")
	assert.ErrorIs(t, runError(canceled, nil, collectorResult{errs: []error{mutant}}), mutant)
}

func TestInterruptedReports_ResultsOfAnotherCacheKeyAreTestedAgain(t *testing.T) {
	source := rpt.Source{Origin: &rpt.File{ShortPath: "a.go", Hash: "a"}}
	interrupted := &rpt.Scope{Interrupted: true}
	report := func(key int) m.Report {
		return m.Report{Source: source, Scope: interrupted, CacheKey: key, Result: m.Result{mgen.Arithmetic: {{MutationID: "1"}}}}
	}

	resume := func(r m.Report) map[string][]m.Report {
		stored, err := pkg.FromSlice([]m.Report{r})
		require.NoError(t, err)
		t.Cleanup(func() { _ = stored.Close() })

		into := map[string][]m.Report{}
		require.NoError(t, interruptedReports(stored, map[string]rpt.Source{"a.go": source}, []mgen.Type{mgen.Arithmetic}, into))

		return into
	}

	assert.Len(t, resume(report(m.CacheKeyVersion))["a.go"], 1)
	assert.Empty(t, resume(report(m.CacheKeyVersion-1)), "stored with another key")
}
