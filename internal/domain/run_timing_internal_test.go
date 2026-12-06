package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestTimingTally_SumsTestsTimeoutsAndTheSlowestPackage(t *testing.T) {
	var tally timingTally

	tally.add("./a", 2*time.Second, 0, false)
	tally.add("./b", 5*time.Second, 0, true)
	tally.add("./a", 4*time.Second, 0, false)
	tally.add("./c", 0, 0, false)
	tally.add("./c", time.Second, 0, true)

	assert.Equal(t, RunTiming{
		TestTime:           12 * time.Second,
		Tested:             5,
		TimeoutTime:        6 * time.Second,
		Timeouts:           2,
		SlowestPackage:     "./a",
		SlowestPackageTime: 6 * time.Second,
	}, tally.timing)
}

func TestTimingTally_SlowestPackageTieKeepsTheFirst(t *testing.T) {
	var tally timingTally

	tally.add("./b", time.Second, 0, false)
	tally.add("./a", time.Second, 0, false)

	assert.Equal(t, "./b", tally.timing.SlowestPackage)
}

func TestTimedOut(t *testing.T) {
	for name, tc := range map[string]struct {
		result m.Result
		want   bool
	}{
		"none":      {m.Result{}, false},
		"killed":    {m.Result{mgen.Arithmetic: {{Status: rpt.Killed}}}, false},
		"error":     {m.Result{mgen.Arithmetic: {{Status: rpt.Error}}}, false},
		"skipped":   {m.Result{mgen.Arithmetic: {{Status: rpt.Skipped}}}, false},
		"timed out": {m.Result{mgen.Arithmetic: {{Status: rpt.Killed}, {Status: rpt.Timeout}}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, timedOut(tc.result))
		})
	}
}

func TestTimingTally_InstantTestsStillNameAPackage(t *testing.T) {
	var tally timingTally

	tally.add("./a", 0, 0, false)
	tally.add("./b", 0, 0, false)

	assert.Equal(t, "./a", tally.timing.SlowestPackage)
}

func TestTimingTally_RetriedTimeoutsCount(t *testing.T) {
	var tally timingTally

	// Timed out after 5s, then killed in 1s.
	tally.add("./a", 6*time.Second, 5*time.Second, false)
	// Timed out three times.
	tally.add("./a", 15*time.Second, 10*time.Second, true)

	assert.Equal(t, 20*time.Second, tally.timing.TimeoutTime)
	assert.Equal(t, 1, tally.timing.Timeouts, "the mutants that ended timed out")
}

func TestTimingTally_SlowestMutant(t *testing.T) {
	var tally timingTally

	tally.addMutant("a.go:3", time.Second)
	tally.addMutant("b.go:7", 3*time.Second)
	tally.addMutant("a.go:9", 2*time.Second)
	tally.addMutant("c.go:1", 3*time.Second)

	assert.Equal(t, "b.go:7", tally.timing.SlowestMutant, "a tie keeps the first")
	assert.Equal(t, 3*time.Second, tally.timing.SlowestMutantTime)
}

func TestWithDuration(t *testing.T) {
	mutation := m.Mutation{ID: "b", Type: mgen.Arithmetic}
	result := m.Result{mgen.Arithmetic: {{MutationID: "a"}, {MutationID: "b", Status: rpt.Killed}, {MutationID: "c"}}}

	got := withDuration(result, mutation, 2*time.Second)
	assert.Equal(t, 2*time.Second, got[mgen.Arithmetic][1].Duration)
	assert.Zero(t, got[mgen.Arithmetic][0].Duration, "another mutant")
	assert.Zero(t, got[mgen.Arithmetic][2].Duration, "another mutant")
}
