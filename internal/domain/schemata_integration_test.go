package domain_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gooze.dev/pkg/gooze/internal/adapter"
	domain "gooze.dev/pkg/gooze/internal/domain"
	domainmocks "gooze.dev/pkg/gooze/internal/domain/mocks"
	m "gooze.dev/pkg/gooze/internal/model"
)

func TestSchemata_LineDirectivesEndToEnd(t *testing.T) {
	root := t.TempDir()
	reports := filepath.Join(t.TempDir(), "reports")
	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o600))
	}

	write("go.mod", "module trace\n\ngo 1.26\n")
	write("trace.go", "//go:build !ignore_me\n\npackage trace\n\nimport \"runtime\"\n\nfunc Before() (string, int) {\n\t_, file, line, _ := runtime.Caller(0)\n\treturn file, line\n}\n\nfunc Mutated(x int) (int, string, int) {\n\t_, file, line, _ := runtime.Caller(0)\n\treturn x + 1, file, line\n}\n\nfunc After() (string, int) {\n\t_, file, line, _ := runtime.Caller(0)\n\treturn file, line\n}\n")
	write("trace_test.go", "package trace\n\nimport (\n\t\"path/filepath\"\n\t\"testing\"\n)\n\nfunc TestCallerLines(t *testing.T) {\n\tf0, l0 := Before()\n\t_, f1, l1 := Mutated(1)\n\tf2, l2 := After()\n\tif filepath.Base(f0) != \"trace.go\" || l0 != 8 {\n\t\tt.Fatalf(\"Before: %s:%d\", f0, l0)\n\t}\n\tif filepath.Base(f1) != \"trace.go\" || l1 != 13 {\n\t\tt.Fatalf(\"Mutated: %s:%d\", f1, l1)\n\t}\n\tif filepath.Base(f2) != \"trace.go\" || l2 != 18 {\n\t\tt.Fatalf(\"After: %s:%d\", f2, l2)\n\t}\n}\n")

	var score domain.MutationScore

	reporter := domainmocks.NewMockReporter(t)
	reporter.EXPECT().StartTest(mock.Anything).Return(nil).Maybe()
	reporter.EXPECT().Wait(mock.Anything).Return().Maybe()
	reporter.EXPECT().Close(mock.Anything).Return().Maybe()
	reporter.EXPECT().DisplayConcurrencyInfo(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	reporter.EXPECT().DisplayUpcomingTestsInfo(mock.Anything, mock.Anything).Return().Maybe()
	reporter.EXPECT().DisplayStartingTestInfo(mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	reporter.EXPECT().DisplayCompletedTestInfo(mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	reporter.EXPECT().DisplayMutationScore(mock.Anything, mock.Anything).
		Run(func(_ context.Context, s domain.MutationScore) { score = s }).Maybe()

	fs := adapter.NewLocalSourceFSAdapter()
	runner := adapter.NewLocalTestRunnerAdapter()
	wf := domain.NewWorkflow(fs, adapter.NewReportStore(), reporter, domain.NewOrchestrator(fs, runner), newTestMutagen())

	err := wf.Test(context.Background(), domain.TestArgs{
		EstimateArgs:    domain.EstimateArgs{Paths: []m.Path{m.Path(root)}, Mutagens: []string{"arithmetic"}},
		Reports:         m.Path(reports),
		Threads:         1,
		TotalShardCount: 1,
		Workspace:       domain.WorkspaceOverlay,
	})
	require.NoError(t, err)
	assert.Equal(t, 4, score.Survived, "all mutants should survive when test only asserts original caller file and line numbers")
	assert.Zero(t, score.Killed)
}
