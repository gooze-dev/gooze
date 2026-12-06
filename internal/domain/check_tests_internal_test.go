package domain

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
)

func TestLastLines(t *testing.T) {
	output := "a\n\n  \nb\nc\n"

	assert.Equal(t, []string{"b", "c"}, lastLines(output, 2))
	assert.Equal(t, []string{"a", "b", "c"}, lastLines(output, 10))
	assert.Equal(t, []string{"4", "5"}, lastLines("1\n2\n3\n4\n5", 2))
	assert.Empty(t, lastLines("\n \n", 3))
}

func TestPlural(t *testing.T) {
	assert.Equal(t, "0 mutants", plural(0, "mutant", "mutants"))
	assert.Equal(t, "1 mutant", plural(1, "mutant", "mutants"))
	assert.Equal(t, "2 mutants", plural(2, "mutant", "mutants"))
}

func TestPackageOf(t *testing.T) {
	assert.Equal(t, ".", packageOf("main.go"))
	assert.Equal(t, "./internal/max", packageOf("internal/max/max.go"))
	assert.Equal(t, "./-x", packageOf("-x/y.go"))
	assert.Equal(t, "/abs", packageOf("/abs/x.go"))
}

func TestTestChecks_RunOncePerPackage(t *testing.T) {
	checks := newTestChecks(baselinePolicy{runs: 1}, TestSelectionPackage, WorkspaceOverlay)
	failure := errors.New("tests fail")
	calls := 0

	run := func() (time.Duration, error) {
		calls++
		return 0, failure
	}

	assert.Equal(t, failure, checks.check("/p/a", run))
	assert.Equal(t, failure, checks.check("/p/a", run))
	assert.NoError(t, checks.check("/p/b", func() (time.Duration, error) { return 0, nil }))
	assert.Equal(t, 1, calls)
}

func TestUntestedPackages_NoneIsNil(t *testing.T) {
	var untested untestedPackages

	assert.NoError(t, untested.err())
}

func TestUntestedPackages_AdviceFitsEachCause(t *testing.T) {
	for name, tc := range map[string]struct {
		err  FailingTestsError
		want string
	}{
		"failing": {
			FailingTestsError{Package: "./a"},
			"Fix these tests (go test should pass), then run gooze again.",
		},
		"timeout": {
			FailingTestsError{Package: "./a", TimedOut: true},
			"Raise run.mutation_timeout, or speed these tests up, then run gooze again.",
		},
		"memory": {
			FailingTestsError{Package: "./a", OverMemory: true, TimedOut: true},
			"Raise run.mutation_memory, then run gooze again.",
		},
		"disk": {
			FailingTestsError{Package: "./a", OverDisk: true, TimedOut: true},
			"Raise run.mutation_disk (0 is no limit), then run gooze again.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var untested untestedPackages

			untested.add(&tc.err)

			assert.True(t, strings.HasSuffix(untested.err().Error(), "\n\n"+tc.want), untested.err().Error())
		})
	}
}

func TestUntestedPackages_AdviceForEveryCauseOnceInCauseOrder(t *testing.T) {
	var untested untestedPackages

	untested.add(&FailingTestsError{Package: "./b"})
	untested.add(&FailingTestsError{Package: "./a", OverMemory: true})
	untested.add(&FailingTestsError{Package: "./c", OverMemory: true})

	assert.True(t, strings.HasSuffix(untested.err().Error(), `

Raise run.mutation_memory, then run gooze again.
Fix these tests (go test should pass), then run gooze again.`), untested.err().Error())
}

func TestDerivedTimeout(t *testing.T) {
	for name, tc := range map[string]struct {
		baseline time.Duration
		factor   int
		limit    time.Duration
		want     time.Duration
	}{
		"factor times the baseline": {baseline: 10 * time.Second, factor: 5, limit: 2 * time.Minute, want: 50 * time.Second},
		"at least the floor":        {baseline: time.Second, factor: 5, limit: 2 * time.Minute, want: 30 * time.Second},
		"the floor exactly":         {baseline: 6 * time.Second, factor: 5, limit: 2 * time.Minute, want: 30 * time.Second},
		"at most the limit":         {baseline: time.Minute, factor: 5, limit: 2 * time.Minute, want: 2 * time.Minute},
		"a floor above the limit":   {baseline: time.Second, factor: 5, limit: 5 * time.Second, want: 5 * time.Second},
		"factor off":                {baseline: 10 * time.Second, factor: 0, limit: 2 * time.Minute, want: 2 * time.Minute},
		"no baseline":               {baseline: 0, factor: 5, limit: 2 * time.Minute, want: 2 * time.Minute},
		"factor of one":             {baseline: 40 * time.Second, factor: 1, limit: 2 * time.Minute, want: 40 * time.Second},
		"a factor that overflows":   {baseline: time.Second, factor: 1 << 40, limit: 2 * time.Minute, want: 2 * time.Minute},
		"overflowing a large limit": {baseline: time.Second, factor: 1<<40 + 1, limit: 1 << 62, want: 1 << 62},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, derivedTimeout(tc.baseline, tc.factor, tc.limit))
		})
	}
}

func TestTestChecks_MutantTimeoutFollowsThePackagesBaseline(t *testing.T) {
	checks := newTestChecks(baselinePolicy{runs: 1, timeoutFactor: 5}, TestSelectionPackage, WorkspaceOverlay)

	require.NoError(t, checks.check("/p/a", func() (time.Duration, error) { return 10 * time.Second, nil }))
	require.NoError(t, checks.check("/p/a", func() (time.Duration, error) { return time.Hour, nil }), "checked once")

	assert.Equal(t, 50*time.Second, checks.mutantTimeout("/p/a", 2*time.Minute))
	assert.Equal(t, 2*time.Minute, checks.mutantTimeout("/p/b", 2*time.Minute), "a package without a baseline")
}

func TestTestChecks_MutantTimeoutScalesWithTheWorkers(t *testing.T) {
	checks := newTestChecks(baselinePolicy{runs: 1, timeoutFactor: 5, parallel: 4}, TestSelectionPackage, WorkspaceOverlay)

	require.NoError(t, checks.check("/p/a", func() (time.Duration, error) { return 10 * time.Second, nil }))

	assert.Equal(t, 200*time.Second, checks.mutantTimeout("/p/a", time.Hour), "4 workers share what the baseline had alone")
	assert.Equal(t, 20, checks.timeoutFactor())
	assert.Equal(t, 5, newTestChecks(baselinePolicy{timeoutFactor: 5}, TestSelectionPackage, WorkspaceOverlay).timeoutFactor(), "one worker at least")
}

func TestBaselinePolicy_TimeoutFactor(t *testing.T) {
	policy := TestArgs{TimeoutFactor: 5, Threads: 3}.baselinePolicy()

	assert.Equal(t, 5, policy.timeoutFactor)
	assert.Equal(t, 3, policy.parallel)
	assert.Equal(t, 1, TestArgs{}.baselinePolicy().parallel, "one worker at least")
}

func TestLogMutantTimeout(t *testing.T) {
	var logs bytes.Buffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	logMutantTimeout("./a", 10*time.Second, nil, 5, 2*time.Minute)
	assert.Contains(t, logs.String(), "package=./a baseline=10s timeout=50s")

	logs.Reset()
	logMutantTimeout("./a", time.Nanosecond, nil, 5, 2*time.Minute)
	assert.Contains(t, logs.String(), "timeout=30s", "the shortest baseline")

	logs.Reset()
	logMutantTimeout("./a", 4*time.Second, errors.New("tests fail"), 5, 2*time.Minute)
	logMutantTimeout("./a", 0, nil, 5, 2*time.Minute)
	assert.Empty(t, logs.String(), "failing tests, or a check the run cut short")
}

// pacedChecker takes each of its delays in turn to check the tests.
type pacedChecker struct {
	delays []time.Duration
	calls  int
}

func (c *pacedChecker) CheckTests(context.Context, m.Mutation) error {
	time.Sleep(c.delays[c.calls])
	c.calls++

	return nil
}

func TestRunBaseline_TheSlowestRunCounts(t *testing.T) {
	checks := newTestChecks(baselinePolicy{runs: 2}, TestSelectionPackage, WorkspaceOverlay)

	baseline, err := (&workflow{}).runBaseline(context.Background(), checks, &pacedChecker{delays: []time.Duration{40 * time.Millisecond, 0}}, m.Mutation{}, "./a", time.Minute)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, baseline, 40*time.Millisecond)
}
