package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"sync"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// SchemataEnvVar activates one mutant in a compiled schemata test binary.
const SchemataEnvVar = "GOOZE_ACTIVE_MUTANT"

const (
	schemataIdent = "__goozeActiveMutant"
)

// shortcut: functions whose expanded schemata exceeds 256 KiB fall back to per-mutant overlay; batch per-function if large functions dominate.
var maxSchemataFuncBytes = 256 << 10

var schemataDiagRe = regexp.MustCompile(`([^/\s\\:]+):(\d+):`)

// SchemataTestRunner compiles a package's test binary once with an overlay and
// runs it per mutant with SchemataEnvVar set.
type SchemataTestRunner interface {
	CompileTestBinary(ctx context.Context, workDir, testFile, overlay, outPath string) (output string, err error)
	RunTestBinary(ctx context.Context, workDir, pkgDir, binaryPath, mutantID string, selectedTests []string) (output string, err error)
}

type mutantEdit struct {
	id         string
	start, end int
	repl       []byte
}

type mutantLineRange struct {
	id         string
	start, end int
}

// buildFileSchemata rewrites original so eligible function-body mutants in edits
// are selectable at runtime through schemataIdent.
func buildFileSchemata(original []byte, edits []mutantEdit, excluded map[string]bool) (pkgName string, code []byte, ranges []mutantLineRange, err error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, "", original, 0)
	if err != nil {
		return "", nil, nil, err
	}

	tokFile := fset.File(file.Pos())
	out, cursor := bytes.Buffer{}, 0

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || hasLabeledStmt(fn.Body) {
			continue
		}

		innerStart, innerEnd := tokFile.Offset(fn.Body.Lbrace)+1, tokFile.Offset(fn.Body.Rbrace)
		origBody := original[innerStart:innerEnd]
		matched := matchingEdits(edits, excluded, innerStart, innerEnd)

		if len(matched) == 0 || len(origBody)*len(matched) > maxSchemataFuncBytes {
			continue
		}

		out.Write(original[cursor:innerStart])
		ranges = append(ranges, appendFuncSwitch(&out, origBody, innerStart, matched)...)
		cursor = innerEnd
	}

	if len(ranges) == 0 {
		return file.Name.Name, nil, nil, nil
	}

	out.Write(original[cursor:])

	return file.Name.Name, out.Bytes(), ranges, nil
}

func appendFuncSwitch(out *bytes.Buffer, origBody []byte, innerStart int, edits []mutantEdit) []mutantLineRange {
	nl := []byte{'\n'}
	ranges := make([]mutantLineRange, 0, len(edits))

	out.WriteString("\nswitch " + schemataIdent + " {\n")

	for _, edit := range edits {
		startLine := 1 + bytes.Count(out.Bytes(), nl)
		out.WriteString("case " + strconv.Quote(edit.id) + ":\n")
		out.Write(origBody[:edit.start-innerStart])
		out.Write(edit.repl)
		out.Write(origBody[edit.end-innerStart:])
		out.WriteByte('\n')

		ranges = append(ranges, mutantLineRange{id: edit.id, start: startLine, end: bytes.Count(out.Bytes(), nl)})
	}

	out.WriteString("default:\n")
	out.Write(origBody)
	out.WriteString("\n}\n")

	return ranges
}

func matchingEdits(edits []mutantEdit, excluded map[string]bool, start, end int) []mutantEdit {
	var matched []mutantEdit

	for _, edit := range edits {
		if !excluded[edit.id] && edit.start >= start && edit.end <= end {
			matched = append(matched, edit)
		}
	}

	return matched
}

func hasLabeledStmt(body *ast.BlockStmt) bool {
	found := false

	ast.Inspect(body, func(n ast.Node) bool {
		_, isLabel := n.(*ast.LabeledStmt)
		found = found || isLabel

		return !found
	})

	return found
}

// diffRange returns the minimal byte range [start, end) in original replaced by
// repl to produce mutated.
func diffRange(original, mutated []byte) (start, end int, repl []byte, ok bool) {
	prefix := firstDifference(original, mutated)
	if prefix < 0 {
		return 0, 0, nil, false
	}

	end, mutEnd := len(original), len(mutated)
	// Equivalent: end and mutEnd start >= prefix and decrement by 1, so > is !=.
	for end > prefix && mutEnd > prefix && original[end-1] == mutated[mutEnd-1] { //gooze:ignore comparison
		end--
		mutEnd--
	}

	return prefix, end, slices.Clone(mutated[prefix:mutEnd]), true
}

// offendingMutants maps Go compiler "file:line:" errors back to mutant IDs.
func offendingMutants(compileOutput string, byBase map[string][]mutantLineRange) map[string]bool {
	offending := map[string]bool{}

	for _, match := range schemataDiagRe.FindAllStringSubmatch(compileOutput, -1) {
		lineNum, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}

		for _, r := range byBase[match[1]] {
			if lineNum >= r.start && lineNum <= r.end {
				offending[r.id] = true
			}
		}
	}

	return offending
}

// schemataCache compiles one schemata test binary per package on demand. pkgs
// is populated before workers start and never mutated while workers read it;
// entry.once synchronizes each package build.
type schemataCache struct {
	fs     SourceFSAdapter
	runner SchemataTestRunner
	pkgs   map[string]*pkgSchemata
}

type pkgSchemata struct {
	once      sync.Once
	tmpDir    m.Path
	workDir   string
	pkgDir    string
	binPath   string
	included  map[string]bool
	byFile    map[string][]mutantEdit
	originals map[string][]byte
}

func newSchemataCache(ctx context.Context, workspace WorkspaceMode, fs SourceFSAdapter, testCmd TestCommand, mutations pkg.FileSpill[m.Mutation], gate *CoverageIndex) *schemataCache {
	runner, ok := testCmd.(SchemataTestRunner)
	if workspace == WorkspaceDeepCopy || !ok {
		return nil
	}

	pkgs := map[string]*pkgSchemata{}

	if err := mutations.Range(func(_ uint64, mut m.Mutation) error {
		indexMutation(ctx, fs, pkgs, mut, gate)
		return nil
	}); err != nil {
		return nil
	}

	return &schemataCache{fs: fs, runner: runner, pkgs: pkgs}
}

func indexMutation(ctx context.Context, fs SourceFSAdapter, pkgs map[string]*pkgSchemata, mut m.Mutation, gate *CoverageIndex) {
	if mut.Source.Origin == nil || mut.Source.Test == nil || len(mut.MutatedCode) == 0 {
		return
	}

	if _, skip := resultWithoutRun(mut, gate); skip {
		return
	}

	dir, filePath := packageDir(mut), mut.Source.Origin.FullPath

	entry := pkgs[dir]
	if entry == nil {
		entry = &pkgSchemata{pkgDir: dir, byFile: map[string][]mutantEdit{}, originals: map[string][]byte{}}
		pkgs[dir] = entry
	}

	original, loaded := entry.originals[filePath]
	if !loaded {
		original, _ = fs.ReadFile(ctx, m.Path(filePath))
		entry.originals[filePath] = original
	}

	if original != nil {
		if start, end, repl, ok := diffRange(original, mut.MutatedCode); ok {
			entry.byFile[filePath] = append(entry.byFile[filePath], mutantEdit{id: mut.ID, start: start, end: end, repl: repl})
		}
	}
}

func (c *schemataCache) pkg(mutation m.Mutation) *pkgSchemata {
	if c == nil || mutation.Source.Origin == nil || mutation.Source.Test == nil {
		return nil
	}

	return c.pkgs[packageDir(mutation)]
}

// prepare lazily compiles the schemata test binary for mutation's package.
func (c *schemataCache) prepare(ctx context.Context, mutation m.Mutation) {
	if entry := c.pkg(mutation); entry != nil {
		entry.once.Do(func() { c.buildPackage(ctx, mutation, entry) })
	}
}

func (c *schemataCache) buildPackage(ctx context.Context, sample m.Mutation, entry *pkgSchemata) {
	defer func() { entry.byFile, entry.originals = nil, nil }()

	root, err := c.fs.FindProjectRoot(ctx, m.Path(sample.Source.Origin.FullPath))
	if err != nil {
		return
	}

	tmpDir, err := c.fs.CreateTempDir(ctx, "gooze-schemata-*")
	if err != nil {
		return
	}

	excluded := map[string]bool{}
	for {
		binPath, included, byBase, output, ok := c.compilePackage(ctx, root, sample.Source.Origin.FullPath, tmpDir, entry, excluded)
		if ok {
			entry.tmpDir, entry.workDir, entry.binPath, entry.included = tmpDir, string(root), binPath, included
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

	_ = c.fs.RemoveAll(context.WithoutCancel(ctx), tmpDir)
}

func (c *schemataCache) compilePackage(ctx context.Context, root m.Path, samplePath string, tmpDir m.Path, entry *pkgSchemata, excluded map[string]bool) (string, map[string]bool, map[string][]mutantLineRange, string, bool) {
	replace, pkgName, byBase, included := c.writeRewrittenFiles(ctx, tmpDir, entry, excluded)
	if len(included) < 2 {
		return "", nil, nil, "", false
	}

	// Leading underscores are ignored by the go build tool, so use a plain name.
	const helperFile = "gooze_schemata_active.go"

	helperSrc := fmt.Appendf(nil, "package %s\n\nimport __gooze_os \"os\"\n\nvar %s = __gooze_os.Getenv(%q)\n", pkgName, schemataIdent, SchemataEnvVar)
	helperPath := c.fs.JoinPath(ctx, string(tmpDir), helperFile)
	replace[filepath.Join(entry.pkgDir, helperFile)] = string(helperPath)

	overlayBytes, _ := json.Marshal(overlay{Replace: replace})
	overlayPath := c.fs.JoinPath(ctx, string(tmpDir), "overlay.json")

	if writeFile(ctx, c.fs, helperPath, helperSrc) != nil || writeFile(ctx, c.fs, overlayPath, overlayBytes) != nil {
		return "", nil, nil, "", false
	}

	binPath := string(c.fs.JoinPath(ctx, string(tmpDir), schemataBinaryName(runtime.GOOS)))
	output, compileErr := c.runner.CompileTestBinary(ctx, string(root), samplePath, string(overlayPath), binPath)
	_, statErr := c.fs.FileInfo(ctx, m.Path(binPath))

	if compileErr != nil || statErr != nil {
		return "", nil, byBase, output, false
	}

	return binPath, included, byBase, output, true
}

func schemataBinaryName(goos string) string {
	if goos == "windows" {
		return "pkg.test.exe"
	}

	return "pkg.test"
}

func (c *schemataCache) writeRewrittenFiles(ctx context.Context, tmpDir m.Path, entry *pkgSchemata, excluded map[string]bool) (map[string]string, string, map[string][]mutantLineRange, map[string]bool) {
	replace, byBase, included := map[string]string{}, map[string][]mutantLineRange{}, map[string]bool{}
	pkgName := ""

	for i, filePath := range slices.Sorted(maps.Keys(entry.byFile)) {
		name, code, ranges, err := buildFileSchemata(entry.originals[filePath], entry.byFile[filePath], excluded)
		if err != nil || len(ranges) == 0 {
			continue
		}

		if pkgName != "" && name != pkgName {
			return nil, "", nil, nil
		}

		pkgName = name
		outFile := c.fs.JoinPath(ctx, string(tmpDir), fmt.Sprintf("m%d_%s", i, filepath.Base(filePath)))

		if err := writeFile(ctx, c.fs, outFile, code); err != nil {
			return nil, "", nil, nil
		}

		replace[filePath] = string(outFile)
		byBase[filepath.Base(string(outFile))] = ranges

		for _, r := range ranges {
			included[r.id] = true
		}
	}

	return replace, pkgName, byBase, included
}

// run executes mutation through its package's compiled schemata binary when
// available; handled is false when the caller should fall back to ws.Run.
func (c *schemataCache) run(ctx context.Context, mutation m.Mutation) (m.Result, bool) {
	entry := c.pkg(mutation)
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

// Close removes every compiled schemata binary and temp directory.
func (c *schemataCache) Close(ctx context.Context) {
	if c == nil {
		return
	}

	cleanupCtx := context.WithoutCancel(ctx)

	for _, entry := range c.pkgs {
		if entry.tmpDir != "" {
			_ = c.fs.RemoveAll(cleanupCtx, entry.tmpDir)
			entry.tmpDir, entry.binPath = "", ""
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
