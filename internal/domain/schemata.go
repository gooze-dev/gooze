package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// SchemataEnvVar is the environment variable that activates one mutant in a
// compiled schemata test binary.
const SchemataEnvVar = "GOOZE_ACTIVE_MUTANT"

// schemataIdent is the package-level variable generated into
// gooze_schemata_active.go and checked at each rewritten function body.
const schemataIdent = "__goozeActiveMutant"

// maxSchemataFuncBytes caps the expanded source size of a single function body
// inside a schemata build; larger functions fall back to per-mutant overlay.
// shortcut: functions whose expanded schemata exceeds 256 KiB fall back to per-mutant overlay; batch per-function if large functions dominate.
const maxSchemataFuncBytes = 256 << 10

// SchemataTestRunner compiles a package's test binary once with an overlay and
// runs that binary for each mutant with SchemataEnvVar set.
type SchemataTestRunner interface {
	CompileTestBinary(ctx context.Context, workDir, testFile, overlay, outPath string) (output string, err error)
	RunTestBinary(ctx context.Context, workDir, pkgDir, binaryPath, mutantID string, selectedTests []string) (output string, err error)
}

// schemataRunnerProvider is implemented by an Orchestrator backed by a
// SchemataTestRunner.
type schemataRunnerProvider interface {
	schemataRunner() SchemataTestRunner
}

type funcBodySpan struct {
	innerStart int
	innerEnd   int
}

type mutantEdit struct {
	id          string
	origStart   int
	origEnd     int
	replacement []byte
}

type mutantLineRange struct {
	id        string
	startLine int
	endLine   int
}

type fileSchemata struct {
	pkgName  string
	code     []byte
	included map[string]bool
	ranges   []mutantLineRange
}

// buildFileSchemata rewrites original so every eligible function-body mutant
// in edits is selectable at runtime through schemataIdent. Mutants outside
// eligible function bodies (or in excluded) are left out of included and fall
// back to per-mutant overlay execution.
func buildFileSchemata(original []byte, edits []mutantEdit, excluded map[string]bool) (fileSchemata, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, "", original, 0)
	if err != nil {
		return fileSchemata{}, err
	}

	tokFile := fset.File(file.Pos())
	if tokFile == nil {
		return fileSchemata{}, fmt.Errorf("missing token file")
	}

	funcs := eligibleFuncBodies(file, tokFile)
	if len(funcs) == 0 {
		return fileSchemata{pkgName: file.Name.Name}, nil
	}

	byFunc := groupEditsByFunc(funcs, edits, excluded)

	return renderFileSchemata(file.Name.Name, original, funcs, byFunc), nil
}

func groupEditsByFunc(funcs []funcBodySpan, edits []mutantEdit, excluded map[string]bool) [][]mutantEdit {
	byFunc := make([][]mutantEdit, len(funcs))

	for _, edit := range edits {
		if excluded[edit.id] {
			continue
		}

		if idx := enclosingFunc(funcs, edit.origStart, edit.origEnd); idx >= 0 {
			byFunc[idx] = append(byFunc[idx], edit)
		}
	}

	return byFunc
}

type schemataWriter struct {
	buf  bytes.Buffer
	line int
}

func (w *schemataWriter) writeBytes(b []byte) {
	w.buf.Write(b)
	w.line += bytes.Count(b, []byte{'\n'})
}

func (w *schemataWriter) writeString(s string) {
	w.buf.WriteString(s)
	w.line += strings.Count(s, "\n")
}

func renderFileSchemata(pkgName string, original []byte, funcs []funcBodySpan, byFunc [][]mutantEdit) fileSchemata {
	var (
		w        = schemataWriter{line: 1}
		included = map[string]bool{}
		ranges   []mutantLineRange
		cursor   int
	)

	for i, fn := range funcs {
		edits := byFunc[i]
		origBody := original[fn.innerStart:fn.innerEnd]

		if len(edits) == 0 || len(origBody)*len(edits) > maxSchemataFuncBytes {
			continue
		}

		w.writeBytes(original[cursor:fn.innerStart])
		ranges = appendFuncSwitch(&w, origBody, fn.innerStart, edits, included, ranges)
		cursor = fn.innerEnd
	}

	if len(included) == 0 {
		return fileSchemata{pkgName: pkgName}
	}

	w.writeBytes(original[cursor:])

	return fileSchemata{
		pkgName:  pkgName,
		code:     w.buf.Bytes(),
		included: included,
		ranges:   ranges,
	}
}

func appendFuncSwitch(
	w *schemataWriter,
	origBody []byte,
	innerStart int,
	edits []mutantEdit,
	included map[string]bool,
	ranges []mutantLineRange,
) []mutantLineRange {
	w.writeString("\nswitch " + schemataIdent + " {\n")

	for _, edit := range edits {
		relStart := edit.origStart - innerStart
		relEnd := edit.origEnd - innerStart
		startLine := w.line

		w.writeString("case " + strconv.Quote(edit.id) + ":\n")
		w.writeBytes(origBody[:relStart])
		w.writeBytes(edit.replacement)
		w.writeBytes(origBody[relEnd:])
		w.writeString("\n")

		included[edit.id] = true
		ranges = append(ranges, mutantLineRange{id: edit.id, startLine: startLine, endLine: w.line - 1})
	}

	w.writeString("default:\n")
	w.writeBytes(origBody)
	w.writeString("\n}\n")

	return ranges
}

// eligibleFuncBodies returns the sorted inner byte ranges of top-level function
// declarations whose body can be safely switched without duplicating labels.
func eligibleFuncBodies(file *ast.File, tokFile *token.File) []funcBodySpan {
	var funcs []funcBodySpan

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || hasLabeledStmt(fn.Body) {
			continue
		}

		innerStart := tokFile.Offset(fn.Body.Lbrace) + 1
		innerEnd := tokFile.Offset(fn.Body.Rbrace)

		if innerStart <= innerEnd {
			funcs = append(funcs, funcBodySpan{innerStart: innerStart, innerEnd: innerEnd})
		}
	}

	return funcs
}

func hasLabeledStmt(body *ast.BlockStmt) bool {
	found := false

	ast.Inspect(body, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}

		if _, ok := n.(*ast.LabeledStmt); ok {
			found = true
			return false
		}

		return true
	})

	return found
}

func enclosingFunc(funcs []funcBodySpan, start, end int) int {
	for i, fn := range funcs {
		if start >= fn.innerStart && end <= fn.innerEnd {
			return i
		}
	}

	return -1
}

// diffRange returns the minimal byte range [origStart, origEnd) in original
// that was replaced by replacement to produce mutated.
func diffRange(original, mutated []byte) (origStart, origEnd int, replacement []byte, ok bool) {
	prefix := firstDifference(original, mutated)
	if prefix < 0 {
		return 0, 0, nil, false
	}

	origEnd = len(original)
	mutEnd := len(mutated)

	for origEnd > prefix && mutEnd > prefix && original[origEnd-1] == mutated[mutEnd-1] {
		origEnd--
		mutEnd--
	}

	return prefix, origEnd, slices.Clone(mutated[prefix:mutEnd]), true
}

// schemataHelperSource returns the synthetic package file that reads
// SchemataEnvVar once at package initialization.
func schemataHelperSource(pkgName string) []byte {
	return fmt.Appendf(nil, "package %s\n\nimport __gooze_os \"os\"\n\nvar %s = __gooze_os.Getenv(%q)\n", pkgName, schemataIdent, SchemataEnvVar)
}

// offendingMutants parses Go compiler diagnostics ("file.go:123:...") and
// returns the mutant IDs whose case blocks contain a reported error line.
func offendingMutants(compileOutput string, byBase map[string][]mutantLineRange) map[string]bool {
	offending := map[string]bool{}

	for line := range strings.Lines(compileOutput) {
		trimmed := strings.TrimSpace(line)
		for base, ranges := range byBase {
			lineNum, ok := diagnosticLine(trimmed, base)
			if !ok {
				continue
			}

			for _, r := range ranges {
				if lineNum >= r.startLine && lineNum <= r.endLine {
					offending[r.id] = true
				}
			}
		}
	}

	return offending
}

func diagnosticLine(trimmed, base string) (int, bool) {
	idx := strings.Index(trimmed, base+":")
	if idx < 0 {
		return 0, false
	}

	rest := trimmed[idx+len(base)+1:]
	lineStr, _, _ := strings.Cut(rest, ":")

	lineNum, err := strconv.Atoi(lineStr)
	if err != nil {
		return 0, false
	}

	return lineNum, true
}

// schemataCache compiles one schemata test binary per package on demand and
// executes mutants against it, falling back to the underlying overlay workspace
// for any mutant or package that cannot use schemata.
type schemataCache struct {
	fs     SourceFSAdapter
	runner SchemataTestRunner

	mu   sync.Mutex
	pkgs map[string]*pkgSchemata
}

type pkgSchemata struct {
	once     sync.Once
	tmpDir   m.Path
	workDir  string
	pkgDir   string
	binPath  string
	included map[string]bool
	byFile   map[string][]mutantEdit
	count    int
}

func newSchemataCache(ctx context.Context, workspace WorkspaceMode, fs SourceFSAdapter, orch Orchestrator, mutations pkg.FileSpill[m.Mutation], gate *CoverageIndex) *schemataCache {
	if workspace == WorkspaceDeepCopy {
		return nil
	}

	provider, ok := orch.(schemataRunnerProvider)
	if !ok {
		return nil
	}

	runner := provider.schemataRunner()
	if runner == nil {
		return nil
	}

	pkgs, err := indexSchemataMutations(ctx, fs, mutations, gate)
	if err != nil {
		return nil
	}

	return &schemataCache{
		fs:     fs,
		runner: runner,
		pkgs:   pkgs,
	}
}

func indexSchemataMutations(ctx context.Context, fs SourceFSAdapter, mutations pkg.FileSpill[m.Mutation], gate *CoverageIndex) (map[string]*pkgSchemata, error) {
	pkgs := map[string]*pkgSchemata{}
	originals := map[string][]byte{}

	err := mutations.Range(func(_ uint64, mut m.Mutation) error {
		if !eligibleSchemataMutation(mut, gate) {
			return nil
		}

		filePath := mut.Source.Origin.FullPath
		original := loadOriginalCached(ctx, fs, originals, filePath)

		origStart, origEnd, replacement, ok := diffRange(original, mut.MutatedCode)
		if original == nil || !ok {
			return nil
		}

		addSchemataEdit(pkgs, packageDir(mut), filePath, mutantEdit{
			id:          mut.ID,
			origStart:   origStart,
			origEnd:     origEnd,
			replacement: replacement,
		})

		return nil
	})

	return pkgs, err
}

func eligibleSchemataMutation(mut m.Mutation, gate *CoverageIndex) bool {
	if mut.Source.Origin == nil || mut.Source.Test == nil || mut.Equivalent != nil || len(mut.MutatedCode) == 0 {
		return false
	}

	return gate == nil || !gate.NotCovered(mut)
}

func loadOriginalCached(ctx context.Context, fs SourceFSAdapter, originals map[string][]byte, filePath string) []byte {
	if original, loaded := originals[filePath]; loaded {
		return original
	}

	content, err := fs.ReadFile(ctx, m.Path(filePath))
	if err != nil {
		originals[filePath] = nil
		return nil
	}

	originals[filePath] = content

	return content
}

func addSchemataEdit(pkgs map[string]*pkgSchemata, dir, filePath string, edit mutantEdit) {
	entry, exists := pkgs[dir]
	if !exists {
		entry = &pkgSchemata{pkgDir: dir, byFile: map[string][]mutantEdit{}}
		pkgs[dir] = entry
	}

	entry.byFile[filePath] = append(entry.byFile[filePath], edit)
	entry.count++
}

// prepare lazily compiles the schemata test binary for mutation's package.
func (c *schemataCache) prepare(ctx context.Context, mutation m.Mutation) {
	if c == nil || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return
	}

	dir := packageDir(mutation)

	c.mu.Lock()
	entry := c.pkgs[dir]
	c.mu.Unlock()

	if entry == nil || entry.count < 2 {
		return
	}

	entry.once.Do(func() {
		c.buildPackage(ctx, dir, mutation, entry)
	})
}

func (c *schemataCache) buildPackage(ctx context.Context, dir string, sample m.Mutation, entry *pkgSchemata) {
	byFile := entry.byFile
	defer func() { entry.byFile = nil }()

	root, originals, tmpDir, ok := c.preparePackageInputs(ctx, sample.Source.Origin.FullPath, byFile)
	if !ok {
		return
	}

	excluded := map[string]bool{}
	for attempt := range 2 {
		built, byBase, compiled := c.compileAttempt(ctx, root, dir, sample.Source.Origin.FullPath, tmpDir, originals, byFile, excluded)
		if compiled {
			entry.tmpDir, entry.workDir, entry.binPath, entry.included = tmpDir, string(root), built.binPath, built.included
			slog.Info("Compiled package mutant schemata", "package", packageOf(sample.Source.Origin.ShortPath), "mutants", len(built.included), "attempts", attempt+1)

			return
		}

		bad := offendingMutants(built.output, byBase)
		if len(bad) == 0 {
			slog.Info("Falling back to per-mutant overlay", "package", packageOf(sample.Source.Origin.ShortPath), "output", built.output)
			break
		}

		for id := range bad {
			excluded[id] = true
		}
	}

	_ = c.fs.RemoveAll(context.WithoutCancel(ctx), tmpDir)
}

func (c *schemataCache) preparePackageInputs(
	ctx context.Context,
	samplePath string,
	byFile map[string][]mutantEdit,
) (m.Path, map[string][]byte, m.Path, bool) {
	root, err := c.fs.FindProjectRoot(ctx, m.Path(samplePath))
	if err != nil {
		return "", nil, "", false
	}

	originals := make(map[string][]byte, len(byFile))
	for filePath := range byFile {
		content, readErr := c.fs.ReadFile(ctx, m.Path(filePath))
		if readErr != nil {
			return "", nil, "", false
		}

		originals[filePath] = content
	}

	tmpDir, err := c.fs.CreateTempDir(ctx, "gooze-schemata-*")
	if err != nil {
		return "", nil, "", false
	}

	return root, originals, tmpDir, true
}

type compileResult struct {
	binPath  string
	included map[string]bool
	output   string
}

type schemataOverlay struct {
	replace  map[string]string
	included map[string]bool
	byBase   map[string][]mutantLineRange
	pkgName  string
}

func (c *schemataCache) writeOverlaySources(
	ctx context.Context,
	tmpDir m.Path,
	originals map[string][]byte,
	byFile map[string][]mutantEdit,
	excluded map[string]bool,
) (schemataOverlay, bool) {
	ov := schemataOverlay{
		replace:  map[string]string{},
		included: map[string]bool{},
		byBase:   map[string][]mutantLineRange{},
	}

	filePaths := make([]string, 0, len(byFile))
	for p := range byFile {
		filePaths = append(filePaths, p)
	}

	slices.Sort(filePaths)

	for i, filePath := range filePaths {
		fs, err := buildFileSchemata(originals[filePath], byFile[filePath], excluded)
		if err != nil || len(fs.included) == 0 {
			continue
		}

		if ov.pkgName != "" && fs.pkgName != ov.pkgName {
			return schemataOverlay{}, false
		}

		ov.pkgName = fs.pkgName
		outFile := c.fs.JoinPath(ctx, string(tmpDir), fmt.Sprintf("m%d_%s", i, filepath.Base(filePath)))

		if err := writeFile(ctx, c.fs, outFile, fs.code); err != nil {
			return schemataOverlay{}, false
		}

		ov.replace[filePath] = string(outFile)
		ov.byBase[filepath.Base(string(outFile))] = fs.ranges

		for id := range fs.included {
			ov.included[id] = true
		}
	}

	return ov, len(ov.included) >= 2 && ov.pkgName != ""
}

func (c *schemataCache) writeOverlayManifest(ctx context.Context, pkgDir string, tmpDir m.Path, ov schemataOverlay) (m.Path, bool) {
	// Leading underscores are ignored by the go build tool, so use a plain name.
	const helperFileName = "gooze_schemata_active.go"

	helperPath := c.fs.JoinPath(ctx, string(tmpDir), helperFileName)
	if err := writeFile(ctx, c.fs, helperPath, schemataHelperSource(ov.pkgName)); err != nil {
		return "", false
	}

	ov.replace[filepath.Join(pkgDir, helperFileName)] = string(helperPath)

	overlayBytes, err := json.Marshal(overlay{Replace: ov.replace})
	if err != nil {
		return "", false
	}

	overlayPath := c.fs.JoinPath(ctx, string(tmpDir), "overlay.json")
	if err := writeFile(ctx, c.fs, overlayPath, overlayBytes); err != nil {
		return "", false
	}

	return overlayPath, true
}

func (c *schemataCache) compileAttempt(
	ctx context.Context,
	root m.Path,
	pkgDir, samplePath string,
	tmpDir m.Path,
	originals map[string][]byte,
	byFile map[string][]mutantEdit,
	excluded map[string]bool,
) (compileResult, map[string][]mutantLineRange, bool) {
	ov, ok := c.writeOverlaySources(ctx, tmpDir, originals, byFile, excluded)
	if !ok {
		return compileResult{}, nil, false
	}

	overlayPath, ok := c.writeOverlayManifest(ctx, pkgDir, tmpDir, ov)
	if !ok {
		return compileResult{}, nil, false
	}

	binPath := string(c.fs.JoinPath(ctx, string(tmpDir), "pkg.test"))

	output, err := c.runner.CompileTestBinary(ctx, string(root), samplePath, string(overlayPath), binPath)
	if err != nil {
		return compileResult{output: output}, ov.byBase, false
	}

	if _, statErr := os.Stat(binPath); statErr != nil {
		return compileResult{output: output}, ov.byBase, false
	}

	return compileResult{binPath: binPath, included: ov.included}, ov.byBase, true
}

// run executes mutation through its package's compiled schemata binary when
// available; handled is false when the caller should fall back to ws.Run.
func (c *schemataCache) run(ctx context.Context, mutation m.Mutation) (result m.Result, handled bool) {
	if c == nil || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return nil, false
	}

	c.mu.Lock()
	entry := c.pkgs[packageDir(mutation)]
	c.mu.Unlock()

	if entry == nil || entry.binPath == "" || !entry.included[mutation.ID] {
		return nil, false
	}

	if err := ctx.Err(); err != nil {
		return resultForStatus(mutation, rpt.Timeout), true
	}

	output, testErr := c.runner.RunTestBinary(ctx, entry.workDir, entry.pkgDir, entry.binPath, mutation.ID, selectedTests(ctx))
	status, killedBy := classifyMutantOutput(ctx, output, testErr, m.Path(mutation.Source.Origin.FullPath))

	return resultForOutcome(mutation, status, killedBy), true
}

func (c *schemataCache) wrap(ws Workspace) Workspace {
	if c == nil {
		return ws
	}

	return &schemataWorkspace{Workspace: ws, schemata: c}
}

// Close removes every compiled schemata binary and temp directory.
func (c *schemataCache) Close(ctx context.Context) {
	if c == nil {
		return
	}

	cleanupCtx := context.WithoutCancel(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()

	for _, entry := range c.pkgs {
		if entry.tmpDir != "" {
			_ = c.fs.RemoveAll(cleanupCtx, entry.tmpDir)
			entry.tmpDir = ""
			entry.binPath = ""
		}
	}
}

type schemataWorkspace struct {
	Workspace
	schemata *schemataCache
}

func (w *schemataWorkspace) Run(ctx context.Context, mutation m.Mutation) (m.Result, error) {
	if result, ok := w.schemata.run(ctx, mutation); ok {
		return result, nil
	}

	return w.Workspace.Run(ctx, mutation)
}

func classifyMutantOutput(ctx context.Context, output string, testErr error, testPath m.Path) (rpt.TestStatus, string) {
	if testErr != nil {
		if ctx.Err() != nil || errors.Is(testErr, ErrMemoryLimit) || errors.Is(testErr, ErrDiskLimit) {
			return rpt.Timeout, ""
		}

		if isBuildFailure(output) {
			slog.Debug("Mutation did not compile", "test", testPath)
			return rpt.Error, ""
		}

		return rpt.Killed, killingTest(output)
	}

	if strings.Contains(output, "[no test files]") {
		return rpt.NotCovered, ""
	}

	return rpt.Survived, ""
}
