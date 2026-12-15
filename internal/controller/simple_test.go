package controller

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/spf13/cobra"
	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestSimpleUI_DisplayEstimation_PrintsTable(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	ui := NewSimpleUI(cmd)

	estimation := domain.Estimation{
		Total: 4,
		Files: []domain.FileEstimate{
			{Path: "a.go", Count: 2},
			{Path: "b.go", Count: 1},
		},
	}

	if err := ui.DisplayEstimation(context.Background(), estimation, nil); err != nil {
		t.Fatalf("DisplayEstimation() error = %v", err)
	}

	output := buf.String()

	for _, want := range []string{
		"a.go",
		"b.go",
		"2",
		"1",
		"TOTAL FILES 2",
		"4",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output missing %q\noutput:\n%s", want, output)
		}
	}
}

func TestSimpleUI_DisplayEstimation_MarksCachedFiles(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	estimation := domain.Estimation{
		Total:  5,
		Cached: 3,
		Files: []domain.FileEstimate{
			{Path: "a.go", Count: 3, Cached: true},
			{Path: "b.go", Count: 2},
		},
	}

	if err := NewSimpleUI(cmd).DisplayEstimation(context.Background(), estimation, nil); err != nil {
		t.Fatalf("DisplayEstimation() error = %v", err)
	}

	output := buf.String()

	for _, want := range []string{
		"CACHE",
		"cached",
		"TOTAL FILES 2",
		"3 CACHED",
		"3 of 5 mutations are in cached files and will not be re-tested; use --no-cache to re-test everything.",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output missing %q\noutput:\n%s", want, output)
		}
	}

	for line := range strings.SplitSeq(output, "\n") {
		if strings.Contains(line, "b.go") && strings.Contains(line, "cached") {
			t.Fatalf("b.go marked cached\noutput:\n%s", output)
		}
	}
}

func TestSimpleUI_DisplayEstimation_NoCacheColumnWithoutCachedFiles(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	estimation := domain.Estimation{Total: 1, Files: []domain.FileEstimate{{Path: "a.go", Count: 1}}}
	if err := NewSimpleUI(cmd).DisplayEstimation(context.Background(), estimation, nil); err != nil {
		t.Fatalf("DisplayEstimation() error = %v", err)
	}

	output := buf.String()
	if strings.Contains(strings.ToLower(output), "cache") {
		t.Fatalf("output mentions the cache\noutput:\n%s", output)
	}

	if want := "\n" + renderEstimationTable(estimation); output != want {
		t.Fatalf("output = %q, want only the table %q", output, want)
	}
}

func TestSimpleUI_DisplayEstimation_OneCachedMutation(t *testing.T) {
	estimation := domain.Estimation{Total: 2, Cached: 1, Files: []domain.FileEstimate{
		{Path: "a.go", Count: 1, Cached: true},
		{Path: "b.go", Count: 1},
	}}

	if table := renderEstimationTable(estimation); !strings.Contains(table, "1 CACHED") {
		t.Fatalf("table missing cache column\n%s", table)
	}
}

func TestEstimationRow(t *testing.T) {
	cases := []struct {
		file      domain.FileEstimate
		withCache bool
		want      []string
	}{
		{file: domain.FileEstimate{Path: "a.go", Count: 2, Cached: true}, withCache: false, want: []string{"a.go", "2"}},
		{file: domain.FileEstimate{Path: "a.go", Count: 2, Cached: true}, withCache: true, want: []string{"a.go", "2", "cached"}},
		{file: domain.FileEstimate{Path: "b.go", Count: 1}, withCache: true, want: []string{"b.go", "1", ""}},
	}

	for _, tc := range cases {
		if got := estimationRow(tc.file, tc.withCache); strings.Join(got, "|") != strings.Join(tc.want, "|") || len(got) != len(tc.want) {
			t.Fatalf("estimationRow(%+v, %v) = %q, want %q", tc.file, tc.withCache, got, tc.want)
		}
	}
}

func TestSimpleUI_DisplayEstimation_Error(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	ui := NewSimpleUI(cmd)
	boom := errors.New("boom")

	if err := ui.DisplayEstimation(context.Background(), domain.Estimation{}, boom); err == nil {
		t.Fatalf("DisplayEstimation() expected error")
	}

	output := buf.String()
	if !strings.Contains(output, "estimation error: boom") {
		t.Fatalf("output missing error message\noutput:\n%s", output)
	}
}

func TestSimpleUI_OtherDisplays(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	ui := NewSimpleUI(cmd)
	ctx := context.Background()
	if err := ui.StartEstimate(ctx); err != nil {
		t.Fatalf("StartEstimate() error = %v", err)
	}
	if err := ui.StartTest(ctx); err != nil {
		t.Fatalf("StartTest() error = %v", err)
	}
	ui.Wait(ctx)
	ui.Close(ctx)
	ui.Wait(ctx)
	ui.Close(ctx)

	ui.DisplayConcurrencyInfo(ctx, 3, 1, 2)
	ui.DisplayUpcomingTestsInfo(ctx, 7)
	ui.DisplayStartingTestInfo(ctx, m.Mutation{ID: "abcd1234567890", Type: mgen.Arithmetic}, 0)
	ui.DisplayStartingTestInfo(ctx, m.Mutation{ID: "efgh5678901234", Type: mgen.Boolean, Source: rpt.Source{Origin: &rpt.File{ShortPath: "a.go", FullPath: "path/a.go"}}}, 0)

	result := m.Result{
		mgen.Arithmetic: []m.MutationOutcome{{MutationID: "abcd1234567890", Status: rpt.Killed}},
		mgen.Boolean:    []m.MutationOutcome{{MutationID: "efgh5678901234", Status: rpt.Survived}},
	}
	ui.DisplayCompletedTestInfo(ctx, m.Mutation{ID: "abcd1234567890", Type: mgen.Arithmetic}, result)
	ui.DisplayCompletedTestInfo(ctx, m.Mutation{ID: "efgh5678901234", Type: mgen.Boolean, Source: rpt.Source{Origin: &rpt.File{FullPath: "path/a.go"}}, DiffCode: []byte("--- original\n+++ mutated\n@@\n")}, result)
	ui.DisplayMutationScore(ctx, domain.MutationScore{Total: 4, Killed: 3, Survived: 1})

	output := buf.String()
	for _, want := range []string{
		"Running with 3 worker(s) (shard 1/2)",
		"Upcoming mutations: 7",
		"Starting mutation abcd (arithmetic)",
		"Starting mutation efgh (boolean) a.go",
		"Completed mutation abcd (arithmetic) -> killed",
		"Completed mutation efgh (boolean) -> survived",
		"File: path/a.go",
		"--- original",
		"Mutation score: 75.00% (3 killed, 1 survived)\n",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output missing %q\noutput:\n%s", want, output)
		}
	}
}

func TestSimpleUI_DisplayCompletedTestInfo_PrintsNoDiffForBuildErrors(t *testing.T) {
	diff := "--- original\n+++ mutated\n@@\n"

	cases := []struct {
		status   rpt.TestStatus
		wantDiff bool
	}{
		{rpt.Error, false},
		{rpt.Survived, true},
		{rpt.Timeout, true},
		{rpt.NotCovered, true},
	}

	for _, tc := range cases {
		t.Run(tc.status.String(), func(t *testing.T) {
			var buf bytes.Buffer

			cmd := &cobra.Command{}
			cmd.SetOut(&buf)

			mutation := m.Mutation{
				ID:       "abcd1234567890",
				Type:     mgen.Arithmetic,
				Source:   rpt.Source{Origin: &rpt.File{FullPath: "path/a.go"}},
				DiffCode: []byte(diff),
			}
			result := m.Result{mgen.Arithmetic: {{MutationID: mutation.ID, Status: tc.status}}}

			NewSimpleUI(cmd).DisplayCompletedTestInfo(context.Background(), mutation, result)

			output := buf.String()
			if !strings.Contains(output, "Completed mutation abcd (arithmetic) -> "+tc.status.String()+"\n") {
				t.Fatalf("output has no status line:\n%s", output)
			}

			if got := strings.Contains(output, diff) && strings.Contains(output, "File: path/a.go"); got != tc.wantDiff {
				t.Fatalf("diff printed = %v, want %v\noutput:\n%s", got, tc.wantDiff, output)
			}
		})
	}
}

func TestSimpleUI_Start_CanceledContextFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ui := NewSimpleUI(&cobra.Command{})
	if err := ui.StartEstimate(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("StartEstimate() = %v, want context.Canceled", err)
	}
	if err := ui.StartTest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("StartTest() = %v, want context.Canceled", err)
	}
}

func TestSimpleUI_DisplayMutationScore_NoHintPrintsOnlyTheScore(t *testing.T) {
	var buf bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	NewSimpleUI(cmd).DisplayMutationScore(context.Background(), domain.MutationScore{})

	if want := "Mutation score: 100.00% (no mutations)\n"; buf.String() != want {
		t.Fatalf("output = %q, want %q", buf.String(), want)
	}
}

func TestSimpleUI_DisplayMutationScore_PrintsTheTiming(t *testing.T) {
	var buf bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	timing := domain.RunTiming{Elapsed: 3 * time.Second, Testing: 2 * time.Second, TestTime: time.Second, Tested: 1, SlowestPackage: ".", SlowestPackageTime: time.Second}
	NewSimpleUI(cmd).DisplayMutationScore(context.Background(), domain.MutationScore{Summary: rpt.Summary{Total: 1, Killed: 1}, Tested: 1, Timing: timing})

	want := "Mutation score: 100.00% (1 killed, 0 survived; 0 cached, 1 tested)\n" +
		"Time: 3s, testing mutants 2s: 1s of tests per mutant; slowest package . (1s of tests)\n"
	if buf.String() != want {
		t.Fatalf("output = %q, want %q", buf.String(), want)
	}
}

func TestSimpleUI_DisplayCompletedTestInfo_NoResultIsUnknown(t *testing.T) {
	for name, result := range map[string]m.Result{
		"no entry":     {},
		"empty result": {mgen.Arithmetic: {}},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer

			cmd := &cobra.Command{}
			cmd.SetOut(&buf)

			NewSimpleUI(cmd).DisplayCompletedTestInfo(context.Background(), m.Mutation{ID: "abcd1234567890", Type: mgen.Arithmetic}, result)

			if want := "Completed mutation abcd (arithmetic) -> unknown\n"; buf.String() != want {
				t.Fatalf("output = %q, want %q", buf.String(), want)
			}
		})
	}
}

func TestSimpleUI_DisplayCompletedTestInfo_DiffWithoutPathHasNoFileLine(t *testing.T) {
	var buf bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	mutation := m.Mutation{ID: "abcd1234567890", Type: mgen.Arithmetic, DiffCode: []byte("--- original\n")}
	result := m.Result{mgen.Arithmetic: {{MutationID: mutation.ID, Status: rpt.Survived}}}

	NewSimpleUI(cmd).DisplayCompletedTestInfo(context.Background(), mutation, result)

	if strings.Contains(buf.String(), "File:") {
		t.Fatalf("no path, no file line:\n%s", buf.String())
	}
}

func TestFormatTestStatus(t *testing.T) {
	cases := map[rpt.TestStatus]string{
		rpt.Killed:         "killed",
		rpt.Survived:       "survived",
		rpt.Skipped:        "skipped",
		rpt.Error:          "error",
		rpt.TestStatus(99): unknownStatusLabel,
	}

	for status, want := range cases {
		if got := formatTestStatus(status); got != want {
			t.Fatalf("formatTestStatus(%v) = %q, want %q", status, got, want)
		}
	}
}

func TestReportedDiff(t *testing.T) {
	diff := []byte("--- original\n+++ mutated\n")

	cases := []struct {
		name   string
		status string
		diff   []byte
		want   []byte
	}{
		{name: "killed hides diff", status: formatTestStatus(rpt.Killed), diff: diff, want: nil},
		{name: "survived shows diff", status: formatTestStatus(rpt.Survived), diff: diff, want: diff},
		{name: "error shows diff", status: formatTestStatus(rpt.Error), diff: diff, want: diff},
		{name: "empty diff", status: formatTestStatus(rpt.Survived), diff: nil, want: nil},
		{name: "zero-length diff", status: formatTestStatus(rpt.Survived), diff: []byte{}, want: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := reportedDiff(tc.status, tc.diff); !bytes.Equal(got, tc.want) || (tc.want == nil) != (got == nil) {
				t.Fatalf("reportedDiff(%q) = %q, want %q", tc.status, got, tc.want)
			}
		})
	}
}

func TestSimpleUI_DisplayEstimation_DiffModeLineComesFirst(t *testing.T) {
	var buf bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	estimation := domain.Estimation{
		Total: 2,
		Files: []domain.FileEstimate{{Path: "calc.go", Count: 2}},
		Diff:  &domain.DiffInfo{Ref: "origin/main", Base: "1a2b3c4d5e", Files: 1},
	}

	if err := NewSimpleUI(cmd).DisplayEstimation(context.Background(), estimation, nil); err != nil {
		t.Fatalf("DisplayEstimation() error = %v", err)
	}

	want := diffEstimateLine(estimation) + "\n\n" + renderEstimationTable(estimation)
	if got := buf.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestSimpleUI_DisplayEstimation_SelectionLineAfterDiffLine(t *testing.T) {
	var buf bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	estimation := domain.Estimation{
		Total: 1,
		Files: []domain.FileEstimate{{Path: "calc.go", Count: 1}},
		Diff:  &domain.DiffInfo{Ref: "main", Base: "abc", Files: 1},
		Run:   "^InRange$",
	}

	if err := NewSimpleUI(cmd).DisplayEstimation(context.Background(), estimation, nil); err != nil {
		t.Fatalf("DisplayEstimation() error = %v", err)
	}

	want := diffEstimateLine(estimation) + "\n" + selectionLine(estimation) + "\n\n" + renderEstimationTable(estimation)
	if got := buf.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestSimpleUI_DisplayMutationScore_NarrowedRunPrintsHint(t *testing.T) {
	var buf bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	score := domain.MutationScore{Summary: rpt.Summary{Total: 1, Killed: 1}, Tested: 1, Selection: "mutagens unary", ReportsDir: ".gooze-reports/run"}
	NewSimpleUI(cmd).DisplayMutationScore(context.Background(), score)

	want := "Mutation score: " + formatMutationScore(score) + "\n" + runReportsHint(score) + "\n"
	if got := buf.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestSimpleUI_DisplayCompletedTestInfo_NamesTheKillingTest(t *testing.T) {
	for name, tt := range map[string]struct {
		outcome m.MutationOutcome
		want    string
	}{
		"killed by a test":     {outcome: m.MutationOutcome{Status: rpt.Killed, KilledBy: "TestSum"}, want: "Completed mutation abcd (arithmetic) -> killed by TestSum\n"},
		"equivalent by a rule": {outcome: m.MutationOutcome{Status: rpt.Equivalent, Rule: "minimum-operand"}, want: "Completed mutation abcd (arithmetic) -> equivalent (minimum-operand)\n"},
		"killed, test unknown": {outcome: m.MutationOutcome{Status: rpt.Killed}, want: "Completed mutation abcd (arithmetic) -> killed\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer

			cmd := &cobra.Command{}
			cmd.SetOut(&buf)

			mutation := m.Mutation{ID: "abcd1234567890", Type: mgen.Arithmetic}
			NewSimpleUI(cmd).DisplayCompletedTestInfo(context.Background(), mutation, m.Result{mgen.Arithmetic: {tt.outcome}})

			if buf.String() != tt.want {
				t.Fatalf("output = %q, want %q", buf.String(), tt.want)
			}
		})
	}
}

func TestSimpleUI_ShortMutationID(t *testing.T) {
	var out bytes.Buffer

	cmd := &cobra.Command{}
	cmd.SetOut(&out)

	ui := NewSimpleUI(cmd)
	ctx := context.Background()

	ui.DisplayStartingTestInfo(ctx, m.Mutation{ID: "m1", Type: mgen.Arithmetic}, 0)
	ui.DisplayCompletedTestInfo(ctx, m.Mutation{ID: "m1", Type: mgen.Arithmetic}, m.Result{mgen.Arithmetic: {{MutationID: "m1", Status: rpt.Killed}}})

	assert.Contains(t, out.String(), "Starting mutation m1 (arithmetic)")
	assert.Contains(t, out.String(), "Completed mutation m1 (arithmetic) -> killed")
}

func TestShortID(t *testing.T) {
	assert.Equal(t, "abcd", shortID("abcd1234"))
	assert.Equal(t, "abcd", shortID("abcd"))
	assert.Equal(t, "m1", shortID("m1"))
	assert.Empty(t, shortID(""))
}
