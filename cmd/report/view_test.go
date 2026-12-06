package report

import (
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gooze.dev/pkg/gooze/internal/domain"
	domainmocks "gooze.dev/pkg/gooze/internal/domain/mocks"
	m "gooze.dev/pkg/gooze/internal/model"
	"gooze.dev/pkg/gooze/pkg/config"
)

func TestReportView_ByLine(t *testing.T) {
	assert.True(t, viewArgsFor(t, "--by-line").ByLine)
	assert.False(t, viewArgsFor(t).ByLine, "the flat list stays the default")
}

func TestReportView_ByLineGroupsTheGitHubFormatsSummary(t *testing.T) {
	stubShowPrefix(t, "", nil)

	args := viewArgsFor(t, "--by-line", "--format", "github")

	assert.True(t, args.ByLine)
	assert.Equal(t, domain.FormatGitHub, args.Format)
}

func TestReportView_ByLineUsageErrors(t *testing.T) {
	for name, tt := range map[string]struct {
		args   []string
		config string
		want   string
	}{
		"all":                 {args: []string{"--all"}, want: "--by-line groups the summary's survivors; --all lists every mutation"},
		"sarif":               {args: []string{"--format", "sarif"}, want: "--by-line groups the text summary; --format sarif writes none"},
		"codeclimate":         {args: []string{"--format", "codeclimate"}, want: "--by-line groups the text summary; --format codeclimate writes none"},
		"gitlab":              {args: []string{"--format", "gitlab"}, want: "--by-line groups the text summary; --format gitlab writes none"},
		"metrics":             {args: []string{"--format", "metrics"}, want: "--by-line groups the text summary; --format metrics writes none"},
		"configured format":   {config: "sarif", want: "--by-line groups the text summary; --format sarif writes none"},
		"all over the format": {args: []string{"--all"}, config: "sarif", want: "--by-line groups the summary's survivors; --all lists every mutation"},
	} {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()

			stubShowPrefix(t, "", nil)

			if tt.config != "" {
				viper.Set(config.KeyReportFormat, tt.config)
			}

			deps := Deps{Workflow: domainmocks.NewMockWorkflow(t), Publisher: domainmocks.NewMockReportPublisher(t), OutputKey: testOutputKey}
			err := execReport(t, deps, append([]string{"view", "--by-line"}, tt.args...)...)

			require.EqualError(t, err, tt.want)
			assert.Equal(t, m.ExitUsage, codeOf(err))
		})
	}
}

func TestReportView_SummaryTopAndSections(t *testing.T) {
	t.Setenv("GITLAB_CI", "")

	args := viewArgsFor(t, "--summary", "--top", "5")
	assert.True(t, args.Summary)
	assert.Equal(t, 5, args.Top)
	assert.False(t, args.Sections)

	plain := viewArgsFor(t)
	assert.False(t, plain.Summary)
	assert.Zero(t, plain.Top)

	t.Setenv("GITLAB_CI", "true")
	assert.True(t, viewArgsFor(t).Sections, "GitLab CI folds the long sections")

	t.Setenv("GITLAB_CI", "yes")
	assert.False(t, viewArgsFor(t).Sections, "only GITLAB_CI=true")
}

func TestReportView_SummaryUsageErrors(t *testing.T) {
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"all":                  {args: []string{"--summary", "--all"}, want: "--summary shortens the per-file summary; --all lists every mutation"},
		"by-line":              {args: []string{"--summary", "--by-line"}, want: "--summary lists no survivors to group by line"},
		"sarif":                {args: []string{"--summary", "--format", "sarif"}, want: "--summary shortens the text summary; --format sarif writes none"},
		"top":                  {args: []string{"--top", "-1"}, want: "--top must be 0 (every file) or more, got -1"},
		"top, all":             {args: []string{"--top", "3", "--all"}, want: "--top limits the per-file summary; --all lists every mutation"},
		"top 1, all":           {args: []string{"--top", "1", "--all"}, want: "--top limits the per-file summary; --all lists every mutation"},
		"codeclimate":          {args: []string{"--summary", "--format", "codeclimate"}, want: "--summary shortens the text summary; --format codeclimate writes none"},
		"slowest":              {args: []string{"--slowest", "-1"}, want: "--slowest must be 0 (none) or more, got -1"},
		"slowest, all":         {args: []string{"--slowest", "1", "--all"}, want: "--slowest adds to the per-file summary; --all lists every mutation"},
		"slowest, sarif":       {args: []string{"--slowest", "1", "--format", "sarif"}, want: "--slowest adds to the text summary; --format sarif writes none"},
		"slowest, codeclimate": {args: []string{"--slowest", "1", "--format", "codeclimate"}, want: "--slowest adds to the text summary; --format codeclimate writes none"},
		"stats, all":           {args: []string{"--stats", "--all"}, want: "--stats adds to the per-file summary; --all lists every mutation"},
		"stats, sarif":         {args: []string{"--stats", "--format", "sarif"}, want: "--stats adds to the text summary; --format sarif writes none"},
		"stats, codeclimate":   {args: []string{"--stats", "--format", "codeclimate"}, want: "--stats adds to the text summary; --format codeclimate writes none"},
	} {
		t.Run(name, func(t *testing.T) {
			stubShowPrefix(t, "", nil)

			deps := Deps{Workflow: domainmocks.NewMockWorkflow(t), Publisher: domainmocks.NewMockReportPublisher(t), OutputKey: testOutputKey}
			err := execReport(t, deps, append([]string{"view"}, tt.args...)...)

			require.EqualError(t, err, tt.want)
			assert.Equal(t, m.ExitUsage, codeOf(err))
		})
	}
}

func TestReportView_Gate(t *testing.T) {
	defer viper.Reset()

	assert.Equal(t, domain.GateAuto, viewArgsFor(t).Gate)
	assert.Equal(t, domain.GateDiff, viewArgsFor(t, "--gate", "diff").Gate)

	viper.Set(config.KeyReportGate, "none")
	assert.Equal(t, domain.GateNone, viewArgsFor(t).Gate, "report.gate sets the default")
	assert.Equal(t, domain.GateTotal, viewArgsFor(t, "--gate", "total").Gate, "the flag wins")

	deps := Deps{Workflow: domainmocks.NewMockWorkflow(t), Publisher: domainmocks.NewMockReportPublisher(t), OutputKey: testOutputKey}
	err := execReport(t, deps, "view", "--gate", "changed")
	require.EqualError(t, err, `invalid --gate "changed": must be one of auto, diff, total, none`)
	assert.Equal(t, m.ExitUsage, codeOf(err))
}

func TestReportView_Slowest(t *testing.T) {
	stubShowPrefix(t, "", nil)

	assert.Equal(t, 3, viewArgsFor(t, "--slowest", "3").Slowest)
	assert.Equal(t, 1, viewArgsFor(t, "--slowest", "1", "--format", "github").Slowest, "the GitHub format holds the text summary")
	assert.Zero(t, viewArgsFor(t).Slowest)
}

func TestReportView_Stats(t *testing.T) {
	stubShowPrefix(t, "", nil)

	assert.True(t, viewArgsFor(t, "--stats").Stats)
	assert.True(t, viewArgsFor(t, "--stats", "--format", "github").Stats, "the GitHub format holds the text summary")
	assert.False(t, viewArgsFor(t).Stats)
}
