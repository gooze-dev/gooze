package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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

	run := func() error {
		calls++
		return failure
	}

	assert.Equal(t, failure, checks.check("/p/a", run))
	assert.Equal(t, failure, checks.check("/p/a", run))
	assert.NoError(t, checks.check("/p/b", func() error { return nil }))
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
