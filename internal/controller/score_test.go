package controller

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestFormatMutationScore(t *testing.T) {
	cases := []struct {
		name  string
		score domain.MutationScore
		want  string
	}{
		{
			name:  "no mutations",
			score: domain.MutationScore{},
			want:  "100.00% (no mutations)",
		},
		{
			name:  "a shard with no mutations",
			score: domain.MutationScore{Shard: "2/3"},
			want:  "n/a (no mutations in shard 2/3)",
		},
		{
			name:  "a narrowed shard with no mutations",
			score: domain.MutationScore{Shard: "2/3", Selection: "changed lines since main"},
			want:  "n/a (no mutations in shard 2/3; changed lines since main)",
		},
		{
			name:  "equivalent mutants are named apart",
			score: domain.MutationScore{Summary: rpt.Summary{Total: 4, Killed: 3, Survived: 1, Equivalent: 2}, Cached: 1, Tested: 3},
			want:  "75.00% (3 killed, 1 survived; 2 equivalent, not scored; 1 cached, 3 tested)",
		},
		{
			name:  "only equivalent mutants",
			score: domain.MutationScore{Summary: rpt.Summary{Equivalent: 2}},
			want:  "100.00% (no mutations; 2 equivalent, not scored)",
		},
		{
			name:  "a shard with mutations",
			score: domain.MutationScore{Summary: rpt.Summary{Total: 4, Killed: 3, Survived: 1}, Cached: 4, Shard: "0/3"},
			want:  "75.00% (3 killed, 1 survived; 4 cached, 0 tested)",
		},
		{
			name:  "reports directory",
			score: domain.MutationScore{Summary: rpt.Summary{Total: 4, Killed: 3, Survived: 1}},
			want:  "75.00% (3 killed, 1 survived)",
		},
		{
			name: "fully cached run",
			score: domain.MutationScore{
				Summary: rpt.Summary{Total: 16, Killed: 14, Survived: 2},
				Cached:  16,
			},
			want: "87.50% (14 killed, 2 survived; 16 cached, 0 tested)",
		},
		{
			name:  "uncached run",
			score: domain.MutationScore{Summary: rpt.Summary{Total: 1, Killed: 1}, Tested: 1},
			want:  "100.00% (1 killed, 0 survived; 0 cached, 1 tested)",
		},
		{
			name:  "one cached result",
			score: domain.MutationScore{Summary: rpt.Summary{Total: 1, Survived: 1}, Cached: 1},
			want:  "0.00% (0 killed, 1 survived; 1 cached, 0 tested)",
		},
		{
			name: "other statuses when present",
			score: domain.MutationScore{
				Summary: rpt.Summary{Total: 8, Killed: 2, Survived: 1, NotCovered: 1, Timeout: 1, Skipped: 1, Error: 2},
				Cached:  3,
				Tested:  5,
			},
			want: "33.33% (2 killed, 1 survived, 1 not_covered, 1 timeout, 1 skipped, 2 error; 3 cached, 5 tested)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatMutationScore(tc.score); got != tc.want {
				t.Fatalf("formatMutationScore() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCachedEstimateHint(t *testing.T) {
	if got := cachedEstimateHint(domain.Estimation{Total: 3}); got != "" {
		t.Fatalf("cachedEstimateHint() without cached files = %q, want empty", got)
	}

	want := "2 of 3 mutations are in cached files and will not be re-tested; use --no-cache to re-test everything."
	if got := cachedEstimateHint(domain.Estimation{Total: 3, Cached: 2}); got != want {
		t.Fatalf("cachedEstimateHint() = %q, want %q", got, want)
	}
}

func TestDiffEstimateLine(t *testing.T) {
	cases := []struct {
		name string
		diff *domain.DiffInfo
		want string
	}{
		{name: "not diff mode", diff: nil, want: ""},
		{
			name: "one file, long base shortened",
			diff: &domain.DiffInfo{Ref: "origin/main", Base: "1a2b3c4d5e6f7a8b", Files: 1},
			want: "Diff mode: 1 file changed since origin/main (merge base 1a2b3c4); counts cover changed lines only.",
		},
		{
			name: "several files, short base kept",
			diff: &domain.DiffInfo{Ref: "HEAD~1", Base: "abc", Files: 3},
			want: "Diff mode: 3 files changed since HEAD~1 (merge base abc); counts cover changed lines only.",
		},
		{
			name: "no changed files",
			diff: &domain.DiffInfo{Ref: "main", Base: "1a2b3c4d", Files: 0},
			want: "Diff mode: no changed files since main (merge base 1a2b3c4).",
		},
	}

	for _, tc := range cases {
		if got := diffEstimateLine(domain.Estimation{Diff: tc.diff}); got != tc.want {
			t.Errorf("%s: diffEstimateLine() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSelectionLine(t *testing.T) {
	cases := []struct {
		name       string
		estimation domain.Estimation
		want       string
	}{
		{name: "no filters", estimation: domain.Estimation{}, want: ""},
		{
			name:       "run",
			estimation: domain.Estimation{Run: "^InRange$"},
			want:       "Only functions matching ^InRange$.",
		},
		{
			name:       "mutagens",
			estimation: domain.Estimation{Mutagens: []string{"comparison", "arithmetic"}},
			want:       "Only mutagens comparison, arithmetic.",
		},
		{
			name:       "both",
			estimation: domain.Estimation{Run: "Next$", Mutagens: []string{"comparison"}},
			want:       "Only functions matching Next$, mutagens comparison.",
		},
	}

	for _, tc := range cases {
		if got := selectionLine(tc.estimation); got != tc.want {
			t.Errorf("%s: selectionLine() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFormatMutationScore_InterruptedRun(t *testing.T) {
	score := domain.MutationScore{
		Summary:     rpt.Summary{Total: 9, Killed: 5, Survived: 1},
		Cached:      3,
		Tested:      6,
		Interrupted: true,
		Planned:     130,
	}

	want := "55.56% (5 killed, 1 survived; 3 cached, 6 tested; interrupted after 6 of 130)"
	if got := formatMutationScore(score); got != want {
		t.Errorf("formatMutationScore() = %q, want %q", got, want)
	}

	score.Selection = "functions matching ^Add$"

	want = "55.56% (5 killed, 1 survived; 3 cached, 6 tested; functions matching ^Add$; interrupted after 6 of 130)"
	if got := formatMutationScore(score); got != want {
		t.Errorf("formatMutationScore() = %q, want %q", got, want)
	}

	none := domain.MutationScore{Interrupted: true, Planned: 130}

	want = "100.00% (no mutations; interrupted after 0 of 130)"
	if got := formatMutationScore(none); got != want {
		t.Errorf("formatMutationScore() = %q, want %q", got, want)
	}
}

func TestFormatMutationScore_FailFastRun(t *testing.T) {
	cases := map[domain.FailFast]string{
		domain.FailFastGate:  "50.00% (1 killed, 1 survived; 0 cached, 2 tested; stopped early by fail-fast gate after 2 of 6)",
		domain.FailFastFirst: "50.00% (1 killed, 1 survived; 0 cached, 2 tested; stopped early by fail-fast first after 2 of 6)",
		domain.FailFastFile:  "50.00% (1 killed, 1 survived; 0 cached, 2 tested; fail-fast file skipped 4 of 6)",
	}

	for policy, want := range cases {
		score := domain.MutationScore{Summary: rpt.Summary{Total: 2, Killed: 1, Survived: 1}, Tested: 2, Planned: 6, FailFast: policy}
		if got := formatMutationScore(score); got != want {
			t.Errorf("formatMutationScore(%s) = %q, want %q", policy, got, want)
		}
	}
}

func TestFormatMutationScore_NarrowedRun(t *testing.T) {
	score := domain.MutationScore{
		Summary:   rpt.Summary{Total: 4, Killed: 2, Survived: 2},
		Tested:    4,
		Selection: "functions matching ^Add$",
	}

	want := "50.00% (2 killed, 2 survived; 0 cached, 4 tested; functions matching ^Add$)"
	if got := formatMutationScore(score); got != want {
		t.Errorf("formatMutationScore() = %q, want %q", got, want)
	}

	// The CI gate's sed reads the score from the start of the line.
	if !strings.HasPrefix(want, "50.00%") {
		t.Fatal("score must lead the line")
	}

	empty := domain.MutationScore{Selection: "functions matching ^Nope$"}
	if got := formatMutationScore(empty); got != "100.00% (no mutations; functions matching ^Nope$)" {
		t.Errorf("formatMutationScore(no mutations) = %q", got)
	}
}

func TestRunReportsHint(t *testing.T) {
	if got := runReportsHint(domain.MutationScore{}); got != "" {
		t.Errorf("full run hint = %q, want none", got)
	}

	got := runReportsHint(domain.MutationScore{ReportsDir: m.Path(filepath.Join(".gooze-reports", "run"))})
	want := "Reports of this run are in " + filepath.Join(".gooze-reports", "run") + "; add them to the main reports with gooze report merge."

	if got != want {
		t.Errorf("runReportsHint() = %q, want %q", got, want)
	}
}

func TestRunReportsHint_ShardWithThresholds(t *testing.T) {
	want := "Thresholds are not checked on a shard; gooze report merge checks them on all the results."

	if got := runReportsHint(domain.MutationScore{ThresholdsSkipped: true}); got != want {
		t.Errorf("runReportsHint() = %q, want %q", got, want)
	}

	got := runReportsHint(domain.MutationScore{ReportsDir: "run/shard_0", ThresholdsSkipped: true})
	if !strings.HasPrefix(got, "Reports of this run are in run/shard_0;") || !strings.HasSuffix(got, "\n"+want) {
		t.Errorf("runReportsHint() = %q, want the reports line, then %q", got, want)
	}
}

func TestFormatMutationScore_TimeoutsKilled(t *testing.T) {
	score := domain.MutationScore{Summary: rpt.Summary{Total: 4, Killed: 2, Survived: 1, Timeout: 1, TimeoutsKilled: true}}

	assert.Equal(t, "75.00% (2 killed, 1 survived, 1 timeout; timeouts count as killed)", formatMutationScore(score))

	score.Selection = "whole project"
	assert.Equal(t, "75.00% (2 killed, 1 survived, 1 timeout; whole project; timeouts count as killed)", formatMutationScore(score))
}

func TestFormatMutationScore_ChangedTestsOnly(t *testing.T) {
	score := domain.MutationScore{ChangedTests: 2, Selection: "changed lines since main"}
	assert.Equal(t, "100.00% (2 changed test files, no changed source lines to mutate; changed lines since main)", formatMutationScore(score))

	score.ChangedTests = 1
	assert.Equal(t, "100.00% (1 changed test file, no changed source lines to mutate; changed lines since main)", formatMutationScore(score))

	score.Summary = rpt.Summary{Total: 1, Killed: 1}
	assert.Equal(t, "100.00% (1 killed, 0 survived; changed lines since main)", formatMutationScore(score), "only when nothing was mutated")
}

func TestFormatRunTiming(t *testing.T) {
	for name, tc := range map[string]struct {
		timing domain.RunTiming
		want   string
	}{
		"nothing tested": {domain.RunTiming{Elapsed: 3 * time.Second}, ""},
		"full": {
			domain.RunTiming{
				Elapsed: 179*time.Second + 400*time.Millisecond, Testing: 172 * time.Second,
				TestTime: 568 * time.Second, Tested: 591, TimeoutTime: 35 * time.Second, Timeouts: 7,
				SlowestPackage: "./spectator/writer", SlowestPackageTime: 301 * time.Second,
				SlowestMutant: "spectator/writer/writer.go:101", SlowestMutantTime: 5 * time.Second,
			},
			"Time: 2m59s, testing mutants 2m52s: 0.96s of tests per mutant, 35s in 7 timeouts; slowest package ./spectator/writer (5m1s of tests), slowest mutant spectator/writer/writer.go:101 (5s)",
		},
		"short, no timeouts": {
			domain.RunTiming{
				Elapsed: 2300 * time.Millisecond, Testing: 1900 * time.Millisecond,
				TestTime: 160 * time.Millisecond, Tested: 4, SlowestPackage: ".", SlowestPackageTime: 160 * time.Millisecond,
			},
			"Time: 2.3s, testing mutants 1.9s: 0.04s of tests per mutant; slowest package . (0.16s of tests)",
		},
		"instant tests": {
			domain.RunTiming{Elapsed: 40 * time.Millisecond, Testing: 9 * time.Millisecond, TestTime: 50 * time.Microsecond, Tested: 1, SlowestPackage: ".", SlowestPackageTime: 10 * time.Millisecond},
			"Time: 0.04s, testing mutants <0.01s: <0.01s of tests per mutant; slowest package . (0.01s of tests)",
		},
		"one timeout": {
			domain.RunTiming{
				Elapsed: 12 * time.Second, Testing: 10 * time.Second, TestTime: 10 * time.Second, Tested: 1,
				TimeoutTime: 10 * time.Second, Timeouts: 1, SlowestPackage: ".", SlowestPackageTime: 10 * time.Second,
			},
			"Time: 12s, testing mutants 10s: 10s of tests per mutant, 10s in 1 timeout; slowest package . (10s of tests)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, formatRunTiming(tc.timing))
		})
	}
}

func TestRunReportsHint_CacheReset(t *testing.T) {
	assert.Equal(t, "Stored results of files in scope used the cache key of another gooze version, so they are tested again.",
		runReportsHint(domain.MutationScore{CacheReset: true}))
}

func TestRunReportsHint_Flaky(t *testing.T) {
	score := domain.MutationScore{Flaky: []domain.FlakyTests{
		{Package: "./a", Tests: []string{"TestX"}, Failed: 1, Runs: 3},
		{Package: "./b", Tests: []string{"TestY", "TestZ"}, Failed: 2, Runs: 3},
	}}

	assert.Equal(t, "Flaky tests skipped: ./a: TestX (failed in 1 of 3 runs); ./b: TestY, TestZ (failed in 2 of 3 runs).", runReportsHint(score))
}

func TestSinceStoredHint(t *testing.T) {
	assert.Empty(t, sinceStoredHint(nil))
	assert.Equal(t, "Since the stored results: 0 survivors killed, 2 still alive, 1 newly surviving.",
		sinceStoredHint(&domain.SinceStored{StillAlive: 2, NewlySurviving: 1}))
	assert.Equal(t, "Since the stored results: 0 survivors killed, 0 still alive, 0 newly surviving; 1 in edited files not compared.",
		sinceStoredHint(&domain.SinceStored{Edited: 1}))

	killed := func(n int) []domain.Survivor {
		survivors := make([]domain.Survivor, n)
		for i := range survivors {
			survivors[i] = domain.Survivor{Path: "a.go", Line: i + 1, Mutagen: "arithmetic"}
		}

		return survivors
	}

	assert.Equal(t, "Since the stored results: 1 survivor killed, 0 still alive, 0 newly surviving.\nKilled: a.go:1 (arithmetic).",
		sinceStoredHint(&domain.SinceStored{Killed: killed(1)}))

	hint := sinceStoredHint(&domain.SinceStored{Killed: killed(25)})
	assert.Contains(t, hint, "25 survivors killed")
	assert.Contains(t, hint, "a.go:10 (arithmetic), and 15 more places.")
	assert.NotContains(t, hint, "a.go:11")

	assert.Contains(t, sinceStoredHint(&domain.SinceStored{Killed: killed(11)}), "a.go:10 (arithmetic), and 1 more place.")

	hint = sinceStoredHint(&domain.SinceStored{Killed: killed(10)})
	assert.True(t, strings.HasSuffix(hint, "a.go:10 (arithmetic)."), hint)

	same := domain.Survivor{Path: "a.go", Line: 8, Mutagen: "arithmetic"}
	other := domain.Survivor{Path: "a.go", Line: 8, Mutagen: "comparison"}
	assert.Equal(t, "Since the stored results: 4 survivors killed, 0 still alive, 0 newly surviving.\nKilled: a.go:8 (arithmetic ×3), a.go:8 (comparison).",
		sinceStoredHint(&domain.SinceStored{Killed: []domain.Survivor{same, same, same, other}}), "one place per line and mutagen")
}

func TestRunReportsHint_SinceStored(t *testing.T) {
	hint := runReportsHint(domain.MutationScore{SinceStored: &domain.SinceStored{NewlySurviving: 1}, CacheReset: true})
	assert.True(t, strings.HasPrefix(hint, "Stored results of files in scope used the cache key"), "the reset explains why files were tested again")
	assert.Contains(t, hint, "\nSince the stored results:")
}
