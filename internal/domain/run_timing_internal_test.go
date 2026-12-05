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

	tally.add("./a", 2*time.Second, false)
	tally.add("./b", 5*time.Second, true)
	tally.add("./a", 4*time.Second, false)
	tally.add("./c", 0, false)
	tally.add("./c", time.Second, true)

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

	tally.add("./b", time.Second, false)
	tally.add("./a", time.Second, false)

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

	tally.add("./a", 0, false)
	tally.add("./b", 0, false)

	assert.Equal(t, "./a", tally.timing.SlowestPackage)
}
