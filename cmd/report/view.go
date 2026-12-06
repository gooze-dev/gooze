package report

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
)

const viewLongDescription = `View previously generated mutation reports from the reports directory (-o).

By default it prints one row per source file (mutations, killed, survived,
not covered, score), then every mutation that counts against the score as
"path:line: status (mutagen): original -> mutated", then the mutation score.

Paths limit the output to matching source files and read like ` + "`gooze run`" + `
arguments, relative to the module root:
  - ./...           every file (the default)
  - ./pkg/...       files under pkg, recursively
  - ./pkg           files directly in pkg
  - ./pkg/file.go   a single file

Use --all to list every mutation with its status and diff instead.

Ahead of the survivors, the text summary lists the pseudo-tested functions:
those whose every body mutant (--mutagens body) survived, so tests run them,
yet none notices them gutted.

--by-line lists the survivors once per line of a file, because one test usually
kills them all, as "path:line: 5 survived (comparison ×4, numbers): original ->
>= 0, == 0, <= 0, < 0, > 1", with what the mutated lines share left out.

--summary keeps the text summary short for a CI log: the per-file table, the
score and the threshold verdict, without the pseudo-tested functions, the
survivors and the build errors.
--top N lists only the N files with the most mutations against the score in the
table; the total and the score still count every file. Under GitLab CI
(GITLAB_CI=true), the table, the survivors and the build errors are collapsible
sections of the job log, and the survivors and build errors start collapsed.

--max-per-file N (report.max_per_file) lists the survivors of at most N lines
per file in the text summary and the github annotations, then "and M more
lines" for the file. The other formats, the --write files, the score and the
thresholds take every survivor.

--format github writes a GitHub workflow annotation for each line with
surviving mutants before the summary, so they show on the pull request's
changed files; --format sarif writes a SARIF 2.1.0 log instead of the summary,
for code scanning; --format codeclimate (or gitlab) writes a Code Climate
JSON report instead of the summary, for GitLab Code Quality. Paths in all of
them are relative to the git repository root. --format metrics writes the score
and counts as a GitLab metrics report (gooze_mutation_score_percent, ...;
gooze_diff_* for the reports of a --diff run).
report.format in gooze.yaml sets the default.

Below a --threshold-* minimum, or with more surviving mutants than
--threshold-max-survivors, view exits with code 3. For the reports of a gooze
run --diff (view -o .gooze-reports/run), the --threshold-diff-* minimums apply
instead, as they do for the run, and only the survivors on the changed lines
count. --gate (report.gate) picks the scope whose thresholds decide the exit
code: auto (the reports' own scope), diff, total or none.`

func newViewCmd(deps Deps) *cobra.Command {
	var (
		flags                      viewFlags
		thresholds, diffThresholds ThresholdFlags
	)

	cmd := &cobra.Command{
		Use:   "view [paths...]",
		Short: "Summarize previously generated mutation reports",
		Long:  viewLongDescription,
		Example: `  gooze report view                      # per-file scores and survivors
  gooze report view ./internal/domain/... # only files under internal/domain
  gooze report view --all ./cmd/run.go    # every mutation of one file
  gooze report view --by-line             # one entry per line with survivors
  gooze report view --summary --top 10    # the 10 files with the most survivors, no list
  gooze report view --max-per-file 7      # at most 7 lines with survivors per file`,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := make([]m.Path, 0, len(args))
			for _, arg := range args {
				paths = append(paths, m.Path(arg))
			}

			minimums, diffMinimums, err := ReadGates(cmd, thresholds, diffThresholds)
			if err != nil {
				return err
			}

			view, closeWrites, err := flags.viewArgs(cmd)
			if err != nil {
				return err
			}

			view.Reports = m.Path(viper.GetString(deps.OutputKey))
			view.Paths = paths
			view.Thresholds = minimums
			view.DiffThresholds = diffMinimums

			return errors.Join(deps.Workflow.View(cmd.Context(), view), closeWrites())
		},
	}

	cmd.Flags().BoolVar(&flags.all, "all", false, "list every mutation with its status and diff instead of a per-file summary")
	flags.register(cmd)
	addFormatFlag(cmd)
	thresholds = AddThresholdFlags(cmd, "threshold", "threshold")
	diffThresholds = AddThresholdFlags(cmd, "threshold.diff", "threshold-diff")

	return cmd
}

// viewFlags are the flags that shape how report view and merge show the
// reports. Only view has --all.
type viewFlags struct {
	all, byLine, brief bool
	top                int
	slowest            int
	stats              bool
	writes             []string
}

func (f *viewFlags) register(cmd *cobra.Command) {
	addGateFlag(cmd)
	addMaxPerFileFlag(cmd)
	cmd.Flags().StringArrayVar(&f.writes, writeFlagName, nil,
		"also write the report as <format>=<path>, repeatable: "+strings.Join(writeFormats(), ", ")+"; files hold the whole report")
	cmd.Flags().BoolVar(&f.byLine, "by-line", false, "list the summary's survivors once per line of a file, with the changes folded")
	cmd.Flags().BoolVar(&f.brief, "summary", false, "print only the per-file table, the score and the threshold verdict, without the survivors")
	cmd.Flags().IntVar(&f.top, "top", 0, "list only the N files with the most mutations against the score in the table (0: every file)")
	cmd.Flags().BoolVar(&f.stats, "stats", false, "add statistics per package (median and lowest function score) and the weakest functions to the summary")
	cmd.Flags().IntVar(&f.slowest, "slowest", 0, "list the N mutants whose tests took the longest, from the time each report records (0: none)")
}

// viewArgs checks the flags together with the format, creates the --write
// files and returns the output settings with a function that closes the
// files. Under GitLab CI, the text summary uses collapsible sections.
func (f *viewFlags) viewArgs(cmd *cobra.Command) (domain.ViewArgs, func() error, error) {
	view, err := viewFormatArgs(cmd, f.all, f.byLine)
	if err != nil {
		return domain.ViewArgs{}, nil, err
	}

	gate, err := f.check(cmd)
	if err != nil {
		return domain.ViewArgs{}, nil, err
	}

	view.MaxPerFile, err = readMaxPerFile(cmd)
	if err != nil {
		return domain.ViewArgs{}, nil, err
	}

	writes, closeWrites, err := openWrites(f.writes)
	if err != nil {
		return domain.ViewArgs{}, nil, err
	}

	view.All, view.ByLine, view.Summary, view.Top, view.Writes, view.Gate = f.all, f.byLine, f.brief, f.top, writes, gate
	view.Slowest, view.Stats = f.slowest, f.stats
	view.Sections = os.Getenv("GITLAB_CI") == "true"

	if len(writes) > 0 && view.Output == nil {
		view.PathPrefix, view.ToolVersion = repoPathPrefix(cmd.Context()), toolVersion()
	}

	return view, closeWrites, nil
}

// check rejects flags that don't go together and returns the gate.
func (f *viewFlags) check(cmd *cobra.Command) (domain.Gate, error) {
	format, err := readFormat(cmd)
	if err != nil {
		return "", err
	}

	if err := checkTop(f.top, f.all); err != nil {
		return "", err
	}

	if err := checkSummary(f.brief, f.all, f.byLine, format); err != nil {
		return "", err
	}

	if err := checkSlowest(f.slowest, f.all, format); err != nil {
		return "", err
	}

	if err := checkStats(f.stats, f.all, format); err != nil {
		return "", err
	}

	if len(f.writes) > 0 && f.all {
		return "", domain.WithExitCode(m.ExitUsage, errors.New("--write writes the summary; --all lists every mutation"))
	}

	return readGate(cmd)
}

// checkTop rejects a negative --top, and --top with --all, which has no table.
func checkTop(top int, all bool) error {
	switch {
	case top < 0:
		return domain.WithExitCode(m.ExitUsage, fmt.Errorf("--top must be 0 (every file) or more, got %d", top))
	// Equivalent mutant: a negative top is rejected by the case above.
	case top > 0 && all: //gooze:ignore comparison
		return domain.WithExitCode(m.ExitUsage, errors.New("--top limits the per-file summary; --all lists every mutation"))
	default:
		return nil
	}
}

// checkSlowest rejects a negative --slowest, and --slowest where no text
// summary lists the slowest mutants: --all, and the formats that write
// something else.
func checkSlowest(slowest int, all bool, format domain.ViewFormat) error {
	switch {
	case slowest < 0:
		return domain.WithExitCode(m.ExitUsage, fmt.Errorf("--slowest must be 0 (none) or more, got %d", slowest))
	// Equivalent mutant: a negative value is rejected by the case above.
	case slowest == 0: //gooze:ignore comparison
		return nil
	case all:
		return domain.WithExitCode(m.ExitUsage, errors.New("--slowest adds to the per-file summary; --all lists every mutation"))
	case writesOutput[format] && format != domain.FormatGitHub:
		return domain.WithExitCode(m.ExitUsage, fmt.Errorf("--slowest adds to the text summary; --format %s writes none", format))
	default:
		return nil
	}
}

// checkStats rejects --stats where no text summary shows them: --all, and
// the formats that write something else.
func checkStats(stats, all bool, format domain.ViewFormat) error {
	switch {
	case !stats:
		return nil
	case all:
		return domain.WithExitCode(m.ExitUsage, errors.New("--stats adds to the per-file summary; --all lists every mutation"))
	case writesOutput[format] && format != domain.FormatGitHub:
		return domain.WithExitCode(m.ExitUsage, fmt.Errorf("--stats adds to the text summary; --format %s writes none", format))
	default:
		return nil
	}
}

// checkByLine rejects --by-line where no text summary lists survivors: --all,
// and the formats that write something else instead of the summary.
func checkByLine(byLine, all bool, format domain.ViewFormat) error {
	switch {
	case !byLine:
		return nil
	case all:
		return domain.WithExitCode(m.ExitUsage, errors.New("--by-line groups the summary's survivors; --all lists every mutation"))
	case !writesOutput[format] || format == domain.FormatGitHub:
		return nil
	default:
		return domain.WithExitCode(m.ExitUsage, fmt.Errorf("--by-line groups the text summary; --format %s writes none", format))
	}
}

// checkSummary rejects --summary where there is no text summary of
// survivors to shorten.
func checkSummary(brief, all, byLine bool, format domain.ViewFormat) error {
	switch {
	case !brief:
		return nil
	case all:
		return domain.WithExitCode(m.ExitUsage, errors.New("--summary shortens the per-file summary; --all lists every mutation"))
	case byLine:
		return domain.WithExitCode(m.ExitUsage, errors.New("--summary lists no survivors to group by line"))
	case writesOutput[format] && format != domain.FormatGitHub:
		return domain.WithExitCode(m.ExitUsage, fmt.Errorf("--summary shortens the text summary; --format %s writes none", format))
	default:
		return nil
	}
}

// viewFormatArgs returns the view's format settings. Text leaves them empty,
// so the view prints as it always has. --all lists mutations as text, so it
// ignores report.format and rejects --format.
func viewFormatArgs(cmd *cobra.Command, all, byLine bool) (domain.ViewArgs, error) {
	format, err := readFormat(cmd)
	if err != nil {
		return domain.ViewArgs{}, err
	}

	if err := checkByLine(byLine, all, format); err != nil {
		return domain.ViewArgs{}, err
	}

	if !writesOutput[format] {
		return domain.ViewArgs{}, nil
	}

	if all {
		if cmd.Flags().Changed(formatFlagName) {
			return domain.ViewArgs{}, domain.WithExitCode(m.ExitUsage,
				fmt.Errorf("--all lists every mutation as text; it can't be combined with --format %s", format))
		}

		return domain.ViewArgs{}, nil
	}

	return domain.ViewArgs{
		Format:      format,
		Output:      cmd.OutOrStdout(),
		PathPrefix:  repoPathPrefix(cmd.Context()),
		ToolVersion: toolVersion(),
	}, nil
}
