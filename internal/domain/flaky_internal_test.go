package domain

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBaselineVerdict(t *testing.T) {
	failA := &FailingTestsError{Package: "./p", Output: "=== RUN   TestA\n--- FAIL: TestA (0.00s)\n=== RUN   TestB\n--- PASS: TestB (0.00s)\nFAIL\n"}
	failAB := &FailingTestsError{Package: "./p", Output: "--- FAIL: TestA (0.00s)\n--- FAIL: TestB (0.00s)\n    --- FAIL: TestB/sub (0.00s)\nFAIL\n"}
	boom := errors.New("boom")

	t.Run("passes every time", func(t *testing.T) {
		flaky, err := baselineVerdict("./p", []error{nil, nil, nil})
		require.NoError(t, err)
		assert.Nil(t, flaky)
	})

	t.Run("fails every time", func(t *testing.T) {
		flaky, err := baselineVerdict("./p", []error{failA, failA})
		require.ErrorIs(t, err, failA)
		assert.Nil(t, flaky)
	})

	t.Run("another error", func(t *testing.T) {
		_, err := baselineVerdict("./p", []error{nil, boom})
		require.ErrorIs(t, err, boom)
	})

	t.Run("a slow run", func(t *testing.T) {
		for name, slow := range map[string]*FailingTestsError{
			"timeout": {Package: "./p", TimedOut: true},
			"memory":  {Package: "./p", OverMemory: true},
			"disk":    {Package: "./p", OverDisk: true},
		} {
			flaky, err := baselineVerdict("./p", []error{nil, failA, slow})
			require.ErrorIs(t, err, slow, name)
			assert.Nil(t, flaky, name)
		}
	})

	t.Run("fails in some runs", func(t *testing.T) {
		flaky, err := baselineVerdict("./p", []error{nil, failA, nil, failAB})

		var failing *FailingTestsError
		require.ErrorAs(t, err, &failing)
		assert.True(t, failing.Flaky)
		assert.Equal(t, "tests of ./p fail in 2 of 4 runs without any mutation", failing.Error())
		assert.Equal(t, failA.Output, failing.Output, "the output of the first failing run")
		assert.Equal(t, &FlakyTests{Package: "./p", Tests: []string{"TestA", "TestB"}, Failed: 2, Runs: 4}, flaky)
	})
}

func TestFailingTestsError_FlakyAdvice(t *testing.T) {
	assert.Equal(t, "Fix the flaky tests, or set run.flaky to skip to test the mutants without them, then run gooze again.",
		(&FailingTestsError{Flaky: true, TimedOut: true}).advice())
}

func TestFlakyTests_String(t *testing.T) {
	assert.Equal(t, "./p: TestA, TestB (failed in 1 of 3 runs)", FlakyTests{Package: "./p", Tests: []string{"TestA", "TestB"}, Failed: 1, Runs: 3}.String())
}
