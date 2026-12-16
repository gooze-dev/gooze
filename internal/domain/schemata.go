package domain

import (
	"context"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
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
// entry.once serializes each package build and entry.mu guards its lifecycle.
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
	once      sync.Once
	mu        sync.RWMutex
	state     schemataState
	pkgDir    string
	compiled  CompiledPackage
	included  map[string]bool
	byFile    map[string][]mutantEdit
	tracked   map[string]bool
	remaining atomic.Int64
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
		entry = &pkgSchemata{pkgDir: dir, byFile: map[string][]mutantEdit{}, tracked: map[string]bool{}}
		pkgs[dir] = entry
	}

	if !entry.tracked[mut.ID] {
		entry.byFile[filePath] = append(entry.byFile[filePath], mutantEdit{id: mut.ID, start: start, end: end, repl: repl})
		entry.tracked[mut.ID] = true
	}

	entry.remaining.Add(1)
}

func (c *schemataCache) entry(mutation m.Mutation) *pkgSchemata {
	if c == nil || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return nil
	}

	return c.pkgs[packageDir(mutation)]
}

// prepare lazily compiles the schemata test binary for mutation's package.
func (c *schemataCache) prepare(ctx context.Context, mutation m.Mutation, timeout time.Duration) {
	if entry := c.entry(mutation); entry != nil {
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
	root, err := c.fs.FindProjectRoot(ctx, m.Path(sample.Source.Origin.FullPath))
	if err != nil {
		slog.Debug("Falling back to per-mutant overlay", "package", packageOf(sample.Source.Origin.ShortPath), "error", err)
		entry.close()

		return
	}

	originals := readPackageFiles(ctx, c.fs, entry.byFile)
	excluded, withLines := map[string]bool{}, true

	for {
		files, pkgName, byBase, included := rewritePackageFiles(entry, originals, excluded, withLines)
		if len(included) < 2 {
			break
		}

		compiled, output, compileErr := c.runner.CompilePackage(ctx, string(root), entry.pkgDir, pkgName, files)
		if compileErr == nil {
			entry.mu.Lock()
			entry.compiled, entry.included, entry.byFile, entry.state = compiled, included, nil, schemataReady
			entry.mu.Unlock()

			slog.Info("Compiled package mutant schemata", "package", packageOf(sample.Source.Origin.ShortPath), "mutants", len(included))

			return
		}

		offending := offendingMutants(output, byBase)
		if len(offending) == 0 {
			// //line rewrites compiler error filenames to original paths; retry once without //line to pinpoint offending mutants via gooze_m_*.
			if withLines {
				withLines = false
				continue
			}

			slog.Info("Falling back to per-mutant overlay", "package", packageOf(sample.Source.Origin.ShortPath), "output", output)

			break
		}

		maps.Copy(excluded, offending)

		withLines = true
	}

	entry.close()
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

func rewritePackageFiles(entry *pkgSchemata, originals map[string][]byte, excluded map[string]bool, withLines bool) (map[string][]byte, string, map[string][]mutantLineRange, map[string]bool) {
	files, byBase, included := map[string][]byte{}, map[string][]mutantLineRange{}, map[string]bool{}
	pkgName := ""

	for _, filePath := range slices.Sorted(maps.Keys(entry.byFile)) {
		lineFile := ""
		if withLines {
			lineFile = filepath.ToSlash(filePath)
		}

		name, code, ranges, err := buildFileSchemata(lineFile, originals[filePath], entry.byFile[filePath], excluded)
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
	entry := c.entry(mutation)
	if entry == nil || !entry.tracked[mutation.ID] {
		return nil, false
	}

	output, handled, testErr := entry.exec(ctx, mutation.ID, selectedTests(ctx))
	if !handled {
		return nil, false
	}

	status, killedBy := classifyMutantOutput(ctx, output, testErr, m.Path(mutation.Source.Origin.FullPath))

	return resultForOutcome(mutation, status, killedBy), true
}

func (e *pkgSchemata) exec(ctx context.Context, mutantID string, tests []string) (string, bool, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	switch e.state {
	case schemataReady:
		if mutantID != "" && !e.included[mutantID] {
			return "", false, nil
		}

		if err := ctx.Err(); err != nil {
			return "", true, err
		}

		output, err := e.compiled.Run(ctx, mutantID, tests)

		return output, true, err
	default:
		return "", false, nil
	}
}

// finish releases a package's compiled binary once its last indexed mutant
// completes, so large multi-package runs don't accumulate binaries in /tmp.
func (c *schemataCache) finish(mutation m.Mutation) {
	entry := c.entry(mutation)
	if entry == nil || !entry.tracked[mutation.ID] {
		return
	}

	if entry.remaining.Add(-1) == 0 {
		entry.close()
	}
}

// Close removes every compiled schemata binary and temp directory.
func (c *schemataCache) Close() {
	if c == nil {
		return
	}

	for _, entry := range c.pkgs {
		entry.close()
	}
}

func (e *pkgSchemata) close() {
	e.mu.Lock()
	defer e.mu.Unlock()

	switch e.state {
	case schemataReady:
		_ = e.compiled.Close()
	default:
	}

	e.compiled = nil
	e.byFile = nil
	e.state = schemataClosed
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

// checkTests compiles the package's schemata binary once and runs the baseline
// against it with GOOZE_ACTIVE_MUTANT="", falling back when schemata is unavailable.
func (c *schemataCache) checkTests(ctx context.Context, mutation m.Mutation, fallback TestChecker) error {
	if entry := c.entry(mutation); entry != nil {
		entry.once.Do(func() { c.buildPackage(ctx, mutation, entry) })

		if err := ctx.Err(); err != nil {
			return failingTestsError(ctx, mutation, "", err)
		}

		if output, handled, err := entry.exec(ctx, "", nil); handled {
			return failingTestsError(ctx, mutation, output, err)
		}
	}

	return fallback.CheckTests(ctx, mutation)
}
