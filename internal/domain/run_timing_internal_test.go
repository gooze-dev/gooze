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
