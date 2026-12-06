// Package main is the gooze command: it wires the adapters into the domain
// and runs the CLI on them.
package main

import (
	"os"

	"gooze.dev/pkg/gooze/internal/adapter"
	"gooze.dev/pkg/gooze/internal/adapter/gocache"
	"gooze.dev/pkg/gooze/internal/adapter/gocache/cacheprog"
	"gooze.dev/pkg/gooze/internal/controller/cli"
	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
)

func main() {
	// Equivalent mutant: exit codes are never negative, so != is >.
	if code := cli.Execute(wire(cli.UI())); code != int(m.ExitOK) { //gooze:ignore comparison
		os.Exit(code)
	}
}

// wire builds the adapters and the domain's services on them, reporting to
// reporter.
func wire(reporter domain.Reporter) cli.Deps {
	goFiles := adapter.NewLocalGoFileAdapter()
	sources := adapter.NewLocalSourceFSAdapter()
	reports := adapter.NewReportStore()
	tests := adapter.NewLocalTestRunnerAdapter()
	exprTypes := adapter.NewExprTypes()

	workflow := domain.NewWorkflow(
		sources,
		reports,
		reporter,
		domain.NewOrchestrator(sources, tests),
		domain.NewMutagen(goFiles, sources, adapter.NewUnifiedDiffer(), domain.WithExprTypes(exprTypes)),
		domain.WithChangeDetector(adapter.NewGitChangeDetector()),
		domain.WithBuildCache(gocache.New(), adapter.BuildEnvs{tests, exprTypes}),
		domain.WithTestFlags(tests),
	)

	return cli.Deps{
		Workflow:            workflow,
		Publisher:           domain.NewReportPublisher(adapter.NewORASRegistry(), reports),
		ReleaseChecker:      adapter.NewModuleProxyReleaseChecker(),
		GoFlags:             adapter.GoFlags,
		MemoryLimitEnforced: adapter.MemoryLimitEnforced,
		ServeCacheProg:      cacheprog.Serve,
	}
}
