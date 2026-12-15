package domain

import (
	"context"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// SchemataEnvVar activates one mutant in a compiled schemata test binary,
// SchemataIdent is the generated variable reading it, and SchemataFilePrefix
// marks rewritten overlay files so compiler diagnostics match only them.
const (
	SchemataEnvVar     = "GOOZE_ACTIVE_MUTANT"
	SchemataIdent      = "__goozeActiveMutant"
	SchemataFilePrefix = "gooze_m_"
)

// CompiledPackage is a compiled schemata test binary owned by the runner.
type CompiledPackage interface {
	Run(ctx context.Context, mutantID string, selectedTests []string) (output string, err error)
	Close() error
}

// SchemataTestRunner compiles a package's test binary once with rewritten
// overlay sources.
type SchemataTestRunner interface {
	CompilePackage(ctx context.Context, workDir, pkgDir, pkgName string, files map[string][]byte) (CompiledPackage, string, error)
}

type schemataRunnerProvider interface {
	schemataRunner() SchemataTestRunner
}

// schemataCache compiles one schemata test binary per package on demand. pkgs
// is populated before workers start and never mutated while workers read it;
// entry.once synchronizes each package build.
type schemataCache struct {
	fs     SourceFSAdapter
	runner SchemataTestRunner
	pkgs   map[string]*pkgSchemata
}

// schemataState tracks the lifecycle of one package's schemata test binary.
type schemataState int

const (
	schemataPending schemataState = iota // indexed; byFile holds pending edits
	schemataReady                        // compiled; compiled and included are set
	schemataClosed                       // skipped, failed, or closed; mutants fall back to overlay
)

type pkgSchemata struct {
	once     sync.Once
	state    schemataState
	pkgDir   string
	compiled CompiledPackage
	included map[string]bool
	byFile   map[string][]mutantEdit
}

func newSchemataCache(ctx context.Context, workspace WorkspaceMode, fs SourceFSAdapter, orch Orchestrator, mutations pkg.FileSpill[m.Mutation], gate *CoverageIndex) *schemataCache {
	provider, ok := orch.(schemataRunnerProvider)
	if workspace == WorkspaceDeepCopy || !ok {
		return nil
	}

	runner := provider.schemataRunner()
	if runner == nil {
		return nil
	}

	var (
		lastFile     string
		lastOriginal []byte
	)

	readOriginal := func(filePath string) []byte {
		if filePath != lastFile {
			var err error

			lastFile = filePath

			lastOriginal, err = fs.ReadFile(ctx, m.Path(filePath))
			if err != nil {
				slog.Debug("Skipping schemata file on read error", "path", filePath, "error", err)

				lastOriginal = nil
			}
		}

		return lastOriginal
	}

	pkgs := map[string]*pkgSchemata{}

	if err := mutations.Range(func(_ uint64, mut m.Mutation) error {
		indexMutation(pkgs, mut, gate, readOriginal)
		return nil
	}); err != nil {
		slog.Debug("Disabling mutant schemata after spill read error", "error", err)
		return nil
	}

	return &schemataCache{fs: fs, runner: runner, pkgs: pkgs}
}

func indexMutation(pkgs map[string]*pkgSchemata, mut m.Mutation, gate *CoverageIndex, readOriginal func(string) []byte) {
	if mut.Source.Origin == nil || mut.Source.Test == nil || len(mut.MutatedCode) == 0 {
		return
	}

	if _, skip := resultWithoutRun(mut, gate); skip {
		return
	}

	filePath := mut.Source.Origin.FullPath

	original := readOriginal(filePath)
	if original == nil {
		return
	}

	start, end, repl, ok := diffRange(original, mut.MutatedCode)
	if !ok {
		return
	}

	dir := packageDir(mut)

	entry := pkgs[dir]
	if entry == nil {
		entry = &pkgSchemata{pkgDir: dir, byFile: map[string][]mutantEdit{}}
		pkgs[dir] = entry
	}

	entry.byFile[filePath] = append(entry.byFile[filePath], mutantEdit{id: mut.ID, start: start, end: end, repl: repl})
}

// prepare lazily compiles the schemata test binary for mutation's package.
func (c *schemataCache) prepare(ctx context.Context, mutation m.Mutation, timeout time.Duration) {
	if c == nil || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return
	}

	if entry := c.pkgs[packageDir(mutation)]; entry != nil {
		entry.once.Do(func() {
			buildCtx, cancel := ctx, func() {}
			if timeout > 0 {
				buildCtx, cancel = context.WithTimeout(ctx, timeout)
			}

			defer cancel()

			c.buildPackage(buildCtx, mutation, entry)
		})
	}
}

func (c *schemataCache) buildPackage(ctx context.Context, sample m.Mutation, entry *pkgSchemata) {
	defer func() { entry.byFile = nil }()

	root, err := c.fs.FindProjectRoot(ctx, m.Path(sample.Source.Origin.FullPath))
	if err != nil {
		slog.Debug("Falling back to per-mutant overlay", "package", packageOf(sample.Source.Origin.ShortPath), "error", err)

		entry.state = schemataClosed

		return
	}

	originals := readPackageFiles(ctx, c.fs, entry.byFile)

	excluded := map[string]bool{}
	for {
		files, pkgName, byBase, included := rewritePackageFiles(entry, originals, excluded)
		if len(included) < 2 {
			break
		}

		compiled, output, compileErr := c.runner.CompilePackage(ctx, string(root), entry.pkgDir, pkgName, files)
		if compileErr == nil {
			entry.compiled, entry.included = compiled, included
			entry.state = schemataReady

			slog.Info("Compiled package mutant schemata", "package", packageOf(sample.Source.Origin.ShortPath), "mutants", len(included))

			return
		}

		prev := len(excluded)
		for id := range offendingMutants(output, byBase) {
			excluded[id] = true
		}

		// Equivalent: excluded only grows, so == is <=.
		if len(excluded) == prev { //gooze:ignore comparison
			slog.Info("Falling back to per-mutant overlay", "package", packageOf(sample.Source.Origin.ShortPath), "output", output)
			break
		}
	}

	entry.state = schemataClosed
}

func readPackageFiles(ctx context.Context, fs SourceFSAdapter, byFile map[string][]mutantEdit) map[string][]byte {
	originals := make(map[string][]byte, len(byFile))

	for filePath := range byFile {
		data, err := fs.ReadFile(ctx, m.Path(filePath))
		if err != nil {
			slog.Debug("Skipping schemata file on read error", "path", filePath, "error", err)
			continue
		}

		originals[filePath] = data
	}

	return originals
}

func rewritePackageFiles(entry *pkgSchemata, originals map[string][]byte, excluded map[string]bool) (map[string][]byte, string, map[string][]mutantLineRange, map[string]bool) {
	files, byBase, included := map[string][]byte{}, map[string][]mutantLineRange{}, map[string]bool{}
	pkgName := ""

	for _, filePath := range slices.Sorted(maps.Keys(entry.byFile)) {
		name, code, ranges, err := buildFileSchemata(originals[filePath], entry.byFile[filePath], excluded)
		if err != nil || len(ranges) == 0 {
			continue
		}

		if pkgName != "" && name != pkgName {
			return nil, "", nil, nil
		}

		pkgName = name
		files[filePath] = code
		byBase[filepath.Base(filePath)] = ranges

		for _, r := range ranges {
			included[r.id] = true
		}
	}

	return files, pkgName, byBase, included
}

// run executes mutation through its package's compiled schemata binary when
// available; handled is false when the caller should fall back to ws.Run.
func (c *schemataCache) run(ctx context.Context, mutation m.Mutation) (m.Result, bool) {
	if c == nil || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return nil, false
	}

	entry := c.pkgs[packageDir(mutation)]
	if entry == nil {
		return nil, false
	}

	switch entry.state {
	case schemataReady:
	default:
		return nil, false
	}

	if !entry.included[mutation.ID] {
		return nil, false
	}

	if err := ctx.Err(); err != nil {
		return resultForStatus(mutation, rpt.Timeout), true
	}

	output, testErr := entry.compiled.Run(ctx, mutation.ID, selectedTests(ctx))
	status, killedBy := classifyMutantOutput(ctx, output, testErr, m.Path(mutation.Source.Origin.FullPath))

	return resultForOutcome(mutation, status, killedBy), true
}

// Close removes every compiled schemata binary and temp directory.
func (c *schemataCache) Close() {
	if c == nil {
		return
	}

	for _, entry := range c.pkgs {
		switch entry.state {
		case schemataReady:
			_ = entry.compiled.Close()
		default:
		}

		entry.byFile = nil
		entry.state = schemataClosed
	}
}

type schemataWorkspace struct {
	Workspace
	schemata *schemataCache
}

func (c *schemataCache) wrap(ws Workspace) *schemataWorkspace {
	return &schemataWorkspace{Workspace: ws, schemata: c}
}

func (w *schemataWorkspace) Run(ctx context.Context, mutation m.Mutation) (m.Result, error) {
	if result, ok := w.schemata.run(ctx, mutation); ok {
		return result, nil
	}

	return w.Workspace.Run(ctx, mutation)
}
