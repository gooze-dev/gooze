package adapter

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gooze.dev/pkg/gooze/internal/domain"
)

var _ domain.TestCoverageMapper = (*LocalTestRunnerAdapter)(nil)

var _ domain.TestSelectingRunner = (*LocalTestRunnerAdapter)(nil)

// testName matches the names go test -list prints for what -run selects.
var testName = regexp.MustCompile(`^(Test|Example|Fuzz)\w*$`)

// TestCoverage lists the tests of testFile's package and runs each on its own
// with a coverage profile, under the adapter's flags.
func (a *LocalTestRunnerAdapter) TestCoverage(ctx context.Context, workDir, testFile string) (*domain.TestCoverage, error) {
	out, err := a.runGoTest(ctx, workDir, testFile, "", append(cloneFlags(a.flags), "-list", "."))
	if err != nil {
		return nil, fmt.Errorf("list tests: %w: %s", err, out)
	}

	dir, err := os.MkdirTemp("", "gooze-cover-")
	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(dir) //nolint:errcheck // best effort cleanup.

	coverage := domain.NewTestCoverage()

	for i, test := range parseTestList(out) {
		profile := filepath.Join(dir, strconv.Itoa(i)+".out")
		flags := append(cloneFlags(a.flags), "-run", "^"+regexp.QuoteMeta(test)+"$", "-covermode=set", "-coverprofile="+profile)
		// A failing test still covers lines; its profile counts them.
		_, _ = a.runGoTest(ctx, workDir, testFile, "", flags)

		data, err := os.ReadFile(profile) //nolint:gosec // a profile in the run's own temp dir.
		if err != nil {
			continue
		}

		addProfile(coverage, test, string(data))
	}

	return coverage, ctx.Err()
}

// RunSelectedTests is RunMutantTest that runs only tests.
func (a *LocalTestRunnerAdapter) RunSelectedTests(ctx context.Context, workDir, testFile, overlay string, tests []string) (string, error) {
	quoted := make([]string, len(tests))
	for i, test := range tests {
		quoted[i] = regexp.QuoteMeta(test)
	}

	flags := append([]string{"-failfast", "-run", "^(" + strings.Join(quoted, "|") + ")$"}, a.flags...)

	return a.runGoTest(ctx, workDir, testFile, overlay, flags)
}

// cloneFlags returns a copy of flags to append to.
func cloneFlags(flags []string) []string {
	return append([]string(nil), flags...)
}

// addProfile records in coverage the blocks profile counts, and the lines it
// counts as run by test.
func addProfile(coverage *domain.TestCoverage, test, profile string) {
	for _, block := range parseCoverProfile(profile) {
		coverage.Measure(block.file, block.start, block.end)

		if block.run {
			coverage.Add(test, block.file, block.start, block.end)
		}
	}
}

// parseTestList returns the names go test -list printed in out.
func parseTestList(out string) []string {
	var tests []string

	for line := range strings.Lines(out) {
		if name := strings.TrimSpace(line); testName.MatchString(name) {
			tests = append(tests, name)
		}
	}

	return tests
}

// coverBlock is a block of a coverage profile: lines start to end of file,
// and whether the run counted it.
type coverBlock struct {
	file       string
	start, end int
	run        bool
}

// parseCoverProfile returns the blocks of a coverage profile.
func parseCoverProfile(profile string) []coverBlock {
	var blocks []coverBlock

	for line := range strings.Lines(profile) {
		// file:startLine.startCol,endLine.endCol statements count
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}

		// Without : or , a line number is empty and doesn't parse below.
		file, span, _ := strings.Cut(fields[0], ":")
		start, end, _ := strings.Cut(span, ",")

		startLine, err1 := strconv.Atoi(strings.Split(start, ".")[0])
		endLine, err2 := strconv.Atoi(strings.Split(end, ".")[0])

		if err1 != nil || err2 != nil {
			continue
		}

		blocks = append(blocks, coverBlock{file: path.Base(filepath.ToSlash(file)), start: startLine, end: endLine, run: fields[2] != "0"})
	}

	return blocks
}
