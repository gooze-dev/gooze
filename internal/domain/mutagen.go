// Package domain contains the core mutation testing workflow and logic.
package domain

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/scanner"
	"go/token"
	"sync"

	"gooze.dev/pkg/gooze/internal/domain/mutagens"
	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// Mutagen defines the interface for mutation generation.
type Mutagen interface {
	// GenerateMutation returns every mutation for a source as a slice.
	GenerateMutation(ctx context.Context, source rpt.Source, mutationTypes ...mgen.Type) ([]m.Mutation, error)
	// StreamMutations invokes fn for each generated mutation without retaining
	// them, so callers can process mutations one at a time. If fn returns an
	// error, streaming stops and that error is returned.
	StreamMutations(ctx context.Context, source rpt.Source, fn func(m.Mutation) error, mutationTypes ...mgen.Type) error
}

// MutagenWithOptions is a Mutagen that also streams with MutationOptions;
// StreamMutations is StreamMutationsWith the zero options.
type MutagenWithOptions interface {
	Mutagen
	StreamMutationsWith(ctx context.Context, source rpt.Source, opts MutationOptions, fn func(m.Mutation) error, mutationTypes ...mgen.Type) error
}

// MutationOptions tune which mutations StreamMutationsWith generates. The
// zero value generates them all but the subsumed comparison replacements.
type MutationOptions struct {
	// AllReplacements generates the comparison replacements that others
	// subsume too (mutagen.comparison.subsumption: false).
	AllReplacements bool
	// EnumBounds skips the comparison mutants that are equivalent when an
	// enum's lowest and highest constants bound its type (mutagen.comparison.enum_bounds,
	// see enumBoundMutants).
	EnumBounds bool
	// Ignored streams the mutations that the //gooze:ignore directives keep
	// from being tested, each with its Ignored set, instead of the others.
	Ignored bool
	// Arid leaves out the mutants of arid code (see findArid); with Ignored
	// they are streamed, with AridReason as their reason.
	Arid AridOptions
	// Equivalent streams the mutants the built-in rules hold for equivalent
	// too, each with its Equivalent set, instead of leaving them out.
	Equivalent bool
}

// mutagen handles pure mutation generation logic.
type mutagen struct {
	GoFileAdapter
	SourceFSAdapter
	differ Differ
	types  ExprTypes // nil: no type information

	// enumsMu guards enums, the enums of each package by its files (see
	// cachedEnums).
	enumsMu sync.Mutex
	enums   map[string]enums
}

// MutagenOption configures a Mutagen.
type MutagenOption func(*mutagen)

// WithExprTypes gives the mutagen the types of expressions, so it can leave
// out mutants that can't build: an operator other than + on strings.
func WithExprTypes(types ExprTypes) MutagenOption {
	return func(mg *mutagen) {
		mg.types = types
	}
}

// NewMutagen creates a new Mutagen instance.
func NewMutagen(goFileAdapter GoFileAdapter, sourceFSAdapter SourceFSAdapter, differ Differ, opts ...MutagenOption) Mutagen {
	mg := &mutagen{
		GoFileAdapter:   goFileAdapter,
		SourceFSAdapter: sourceFSAdapter,
		differ:          differ,
	}

	for _, opt := range opts {
		opt(mg)
	}

	return mg
}

func (mg *mutagen) GenerateMutation(ctx context.Context, source rpt.Source, mutationTypes ...mgen.Type) ([]m.Mutation, error) {
	mutations := make([]m.Mutation, 0)

	err := mg.StreamMutations(ctx, source, func(mutation m.Mutation) error {
		mutations = append(mutations, mutation)
		return nil
	}, mutationTypes...)
	if err != nil {
		return nil, err
	}

	return mutations, nil
}

func (mg *mutagen) StreamMutations(ctx context.Context, source rpt.Source, fn func(m.Mutation) error, mutationTypes ...mgen.Type) error {
	return mg.StreamMutationsWith(ctx, source, MutationOptions{}, fn, mutationTypes...)
}

func (mg *mutagen) StreamMutationsWith(ctx context.Context, source rpt.Source, opts MutationOptions, fn func(m.Mutation) error, mutationTypes ...mgen.Type) error {
	if err := validateSource(source); err != nil {
		return err
	}

	mutationTypes, err := resolveMutationTypes(mutationTypes)
	if err != nil {
		return err
	}

	if err := validateAdapters(mg); err != nil {
		return err
	}

	content, fset, file, err := mg.loadSourceAST(ctx, source)
	if err != nil {
		return err
	}

	ignore := mg.ignoreIndex(ctx, source, fset, file, content, opts)

	funcs := buildFuncIndex(file, fset)
	fn = findGuards(file, fset.File(file.Pos())).mark(content, fn)
	typed := typeInfo{
		strings:    mg.stringExprs(ctx, source, mutationTypes),
		integers:   mg.integerExprs(ctx, source, mutationTypes),
		unordered:  mg.unorderedExprs(ctx, source, mutationTypes),
		comparison: mg.comparisonFacts(ctx, source, mutationTypes),
	}
	typed.comparison.Index = mutagens.NewFileIndex(file)
	typed.comparison.Zeros = mg.returnZeros(ctx, source, mutationTypes)
	typed.comparison.Calls = mg.callFacts(ctx, source, mutationTypes)
	typed.fixed, typed.constants = mg.stringConsts(ctx, source, mutationTypes)
	typed.comparison.Equivalent = opts.Equivalent
	typed.comparison.AllReplacements = opts.AllReplacements
	checks := newBuildChecks(file, fset, typed)

	walk := walkMutations
	if opts.Ignored {
		walk = walkIgnored
	}

	for _, mutationType := range mutationTypes {
		if err := walk(mutationType, file, fset, content, source, ignore, funcs, checks, mg.differ, fn); err != nil {
			return err
		}
	}

	checks.logSkipped(source.Origin.FullPath)

	return nil
}

// ignoreIndex returns what opts and the directives of file leave out of its
// mutations.
func (mg *mutagen) ignoreIndex(ctx context.Context, source rpt.Source, fset *token.FileSet, file *ast.File, content []byte, opts MutationOptions) ignoreIndex {
	ignore := buildIgnoreIndex(file, fset, content)
	ignore.arid = findArid(file, fset.File(file.Pos()), opts.Arid)
	ignore.equivalent = opts.Equivalent

	if opts.EnumBounds {
		ignore.enumBounds = mg.enumBoundMutants(ctx, source, fset, file)
	}

	return ignore
}

func validateSource(source rpt.Source) error {
	if source.Origin == nil || source.Origin.FullPath == "" {
		return fmt.Errorf("missing source origin")
	}

	return nil
}

func validateAdapters(mg *mutagen) error {
	if mg.SourceFSAdapter == nil || mg.GoFileAdapter == nil || mg.differ == nil {
		return fmt.Errorf("missing adapters")
	}

	return nil
}

func resolveMutationTypes(mutationTypes []mgen.Type) ([]mgen.Type, error) {
	if len(mutationTypes) == 0 {
		return DefaultMutations, nil
	}

	for _, mutationType := range mutationTypes {
		if _, ok := mutationGenerators[mutationType]; !ok {
			return nil, fmt.Errorf("unsupported mutation type: %s", mutationType.Name)
		}
	}

	return mutationTypes, nil
}

func (mg *mutagen) loadSourceAST(ctx context.Context, source rpt.Source) ([]byte, *token.FileSet, *ast.File, error) {
	content, err := mg.ReadFile(ctx, m.Path(source.Origin.FullPath))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to read %s: %w", source.Origin.FullPath, err)
	}

	fset := token.NewFileSet()

	file, err := mg.Parse(ctx, fset, source.Origin.FullPath, content)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to parse %s: %w", source.Origin.FullPath, err)
	}

	return content, fset, file, nil
}

// visit decides, from the ignore directives, whether n is mutated for
// mutationType and whether its children are visited.
func (ix ignoreIndex) visit(n ast.Node, fset *token.FileSet, mutationType mgen.Type) (mutate, descend bool) {
	if fd, ok := n.(*ast.FuncDecl); ok {
		if rule, ok := ix.funcByPos[fd.Pos()]; ok && rule.ignores(mutationType) {
			// Equivalent mutant: keepChanged drops the mutants of an ignored function again; skipping it here only saves the walk.
			return false, false //gooze:ignore boolean
		}
	}

	// Equivalent mutant: keepChanged checks the changed line again, so a //line directive changes only which pass drops the mutant.
	line := fset.PositionFor(n.Pos(), true).Line //gooze:ignore boolean
	if rule, ok := ix.line[line]; ok && rule.ignores(mutationType) {
		// Equivalent mutant: keepChanged drops the mutants of an ignored line again.
		return false, true //gooze:ignore boolean
	}

	return true, true
}

// keepChanged drops the enum bound mutants (see isEnumBoundMutant), the
// mutants of arid code (see findArid) and the
// mutations that a directive ignores where they change the file: a line
// directive of the changed line, counted like the directives (honoring //line
// comments), or a file or function directive that lists the mutant's
// replacement (see replacementOf). Block mutagens (increment, assignment)
// visit a block but change one of its statements, so the ignore of the
// visited node's own line isn't enough.
func (ix ignoreIndex) keepChanged(
	mutations []m.Mutation,
	fset *token.FileSet,
	file *ast.File,
	content []byte,
	mutationType mgen.Type,
) []m.Mutation {
	tokenFile := fset.File(file.Pos())
	if tokenFile == nil {
		return mutations
	}

	kept := mutations[:0]

	for _, mutation := range mutations {
		// An unchanged mutation (offset -1) has no position, so no rule.
		offset := firstDifference(content, mutation.MutatedCode)
		line := fset.PositionFor(tokenFile.Pos(offset), true).Line
		replacement := func() string { return replacementOf(content, mutation.MutatedCode) }

		if ix.arid.contains(offset) ||
			ix.line[line].ignoresMutant(mutationType, replacement) ||
			ix.funcRule(line).ignoresMutant(mutationType, replacement) ||
			ix.file.ignoresMutant(mutationType, replacement) {
			continue
		}

		if ix.isEnumBoundMutant(mutationType, offset, mutation.MutatedCode) {
			if !ix.equivalent {
				continue
			}

			mutation.Equivalent = &m.Equivalent{Rule: RuleEnumBound}
		}

		kept = append(kept, mutation)
	}

	return kept
}

// replacementOf returns the token mutated writes where it differs from
// original: the last Go token of mutated that starts at or before the first
// difference, such as <=, --, false or 0.5, or "" when they don't differ.
func replacementOf(original, mutated []byte) string {
	return tokenAt(mutated, firstDifference(original, mutated))
}

// tokenAt returns the last Go token of src that starts at or before offset,
// or "" when none does (offset -1).
func tokenAt(src []byte, offset int) string {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))

	var s scanner.Scanner

	// Equivalent: the first difference is never inside a comment, so scanning
	// comments (mode 1) finds the same token.
	s.Init(file, src, nil, 0) //gooze:ignore numbers

	found := ""

	// Every token takes at least one byte but EOF and the semicolon Go
	// inserts at the end of the file, so the scan ends within len(src)+1
	// tokens even when offset is at the end of the file.
	for range len(src) + 1 {
		pos, tok, lit := s.Scan()
		if tok == token.EOF || file.Offset(pos) > offset {
			break
		}

		found = tokenText(tok, lit)
	}

	return found
}

// tokenText returns how tok is written: lit for a literal or identifier,
// the token itself, such as <= or ;, otherwise.
func tokenText(tok token.Token, lit string) string {
	if tok.IsLiteral() {
		return lit
	}

	return tok.String()
}

// walkMutations visits the file once for mutationType and hands each mutation
// to fn as soon as it is generated, completing its line and diff only then.
// The walk stops at the first error fn returns.
func walkMutations(
	mutationType mgen.Type,
	file *ast.File,
	fset *token.FileSet,
	content []byte,
	source rpt.Source,
	ignore ignoreIndex,
	funcs funcIndex,
	checks *buildChecks,
	differ Differ,
	fn func(m.Mutation) error,
) error {
	if ignore.file.ignores(mutationType) {
		return nil
	}

	// The type constraints, which the walk skips, and the subtrees whose
	// every mutant is equivalent, by their rule.
	constraints := map[ast.Node]bool{}
	equivalent := map[ast.Node]string{}
	mark := func(n ast.Node, rule string) { equivalent[n] = rule }

	markEquivalentSubtrees(file, mark)

	walk := &mutationWalk{
		mutationType: mutationType, file: file, fset: fset, content: content, source: source,
		ignore: ignore, funcs: funcs, checks: checks, differ: differ, fn: fn,
		partlyEquivalent: markPartlyEquivalent(file, mark),
	}

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil || walk.err != nil {
			// Equivalent mutant: Inspect ignores the result for nil, and the
			// first error is kept whatever is walked after it.
			return false //gooze:ignore boolean
		}

		if markTypeParams(n, constraints); constraints[n] {
			return false
		}

		rule, whole := equivalent[n]
		if !whole {
			return walk.visit(n, "")
		}

		if ignore.equivalent {
			ast.Inspect(n, func(inner ast.Node) bool { return inner != nil && walk.visit(inner, rule) })
		}

		return false
	})

	return walk.err
}

// mutationWalk hands the mutations of one mutagen in a file to fn, node by
// node, until fn fails with err.
type mutationWalk struct {
	mutationType     mgen.Type
	file             *ast.File
	fset             *token.FileSet
	content          []byte
	source           rpt.Source
	ignore           ignoreIndex
	funcs            funcIndex
	checks           *buildChecks
	differ           Differ
	fn               func(m.Mutation) error
	partlyEquivalent map[ast.Node]string
	err              error
}

// visit hands over the mutations of n, as equivalent by rule if it has one,
// and reports whether the walk goes on inside n.
func (w *mutationWalk) visit(n ast.Node, rule string) bool {
	mutate, descend := w.ignore.visit(n, w.fset, w.mutationType)
	if !mutate {
		return descend
	}

	mutations := generateMutationsForNode(w.mutationType, n, w.fset, w.content, w.source, w.checks.typed.comparison)
	mutations = sortEquivalent(mutations, n, w.fset, w.partlyEquivalent, w.ignore.equivalent)
	mutations = w.checks.keepBuilding(w.mutationType, mutations, n, w.fset, w.content)

	mutations = w.ignore.keepChanged(mutations, w.fset, w.file, w.content, w.mutationType)
	if w.mutationType == mgen.Comparison && !w.checks.typed.comparison.AllReplacements && w.checks.orderedOperands(n) {
		mutations = w.checks.subsume(n, mutations, w.content)
	}

	for _, mutation := range mutations {
		if rule != "" {
			mutation.Equivalent = &m.Equivalent{Rule: rule}
		}

		offset := firstDifference(w.content, mutation.MutatedCode)
		mutation.Line = lineForOffset(w.content, offset)
		mutation.Column = columnForOffset(w.content, offset)
		mutation.Funcs = w.funcs.at(mutation.Line)
		mutation.DiffCode = w.differ.Diff(w.content, mutation.MutatedCode)

		if w.err = w.fn(mutation); w.err != nil {
			return false
		}
	}

	return descend
}

// markTypeParams adds the type parameter list of a generic function or type
// to constraints, so the walk skips it: a constraint such as int | string is
// a type, and no mutation of it compiles. Interfaces are skipped for the same
// reason.
func markTypeParams(n ast.Node, constraints map[ast.Node]bool) {
	switch node := n.(type) {
	case *ast.FuncType:
		if node.TypeParams != nil {
			constraints[node.TypeParams] = true
		}
	case *ast.TypeSpec:
		if node.TypeParams != nil {
			constraints[node.TypeParams] = true
		}
	case *ast.InterfaceType:
		constraints[node] = true
	}
}

// firstDifference returns the index of the first byte that differs between a and
// b, or -1 if one is a prefix of the other. This locates where a mutation begins,
// since MutatedCode shares an identical prefix with the original up to that point.
func firstDifference(a, b []byte) int {
	n := min(len(b), len(a))

	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}

	if len(a) != len(b) {
		return n
	}

	return -1
}

// lineForOffset maps a byte offset in content to its 1-based line number,
// clamping out-of-range offsets.
func lineForOffset(content []byte, offset int) int {
	// Equivalent mutant: at 0 the offset is set to what it is.
	if offset < 0 { //gooze:ignore comparison,numbers
		offset = 0
	}

	// Equivalent mutant: at len(content) the offset is set to what it is.
	if offset > len(content) { //gooze:ignore comparison
		offset = len(content)
	}

	return 1 + bytes.Count(content[:offset], []byte{'\n'})
}

// columnForOffset returns the 1-based byte column of offset in content, or 0
// for no offset (-1).
func columnForOffset(content []byte, offset int) int {
	if offset < 0 || offset > len(content) {
		return 0
	}

	return offset - bytes.LastIndexByte(content[:offset], '\n')
}

var mutationGenerators = map[mgen.Type]func(ast.Node, *token.FileSet, []byte, rpt.Source) []m.Mutation{
	mgen.Arithmetic:  mutagens.GenerateArithmeticMutations,
	mgen.Boolean:     mutagens.GenerateBooleanMutations,
	mgen.Numbers:     mutagens.GenerateNumberMutations,
	mgen.Comparison:  mutagens.GenerateComparisonMutations,
	mgen.Logical:     mutagens.GenerateLogicalMutations,
	mgen.Unary:       mutagens.GenerateUnaryMutations,
	mgen.Bitwise:     mutagens.GenerateBitwiseMutations,
	mgen.Increment:   mutagens.GenerateIncrementMutations,
	mgen.Assignment:  mutagens.GenerateAssignmentMutations,
	mgen.Branch:      mutagens.GenerateBranchMutations,
	mgen.Statement:   mutagens.GenerateStatementMutations,
	mgen.Loop:        mutagens.GenerateLoopMutations,
	mgen.Return:      mutagens.GenerateReturnMutations,
	mgen.Concurrency: mutagens.GenerateConcurrencyMutations,
	mgen.Call:        mutagens.GenerateCallMutations,
	mgen.Strings:     mutagens.GenerateStringMutations,
	mgen.Body:        mutagens.GenerateBodyMutations,
}

func generateMutationsForNode(
	mutationType mgen.Type,
	n ast.Node,
	fset *token.FileSet,
	content []byte,
	source rpt.Source,
	facts mutagens.Facts,
) []m.Mutation {
	switch mutationType {
	case mgen.Comparison:
		return mutagens.GenerateComparisonMutationsWith(n, fset, content, source, facts)
	case mgen.Return:
		return mutagens.GenerateReturnMutationsWith(n, fset, content, source, facts)
	case mgen.Call:
		return mutagens.GenerateCallMutationsWith(n, fset, content, source, facts)
	}

	gen, ok := mutationGenerators[mutationType]
	if !ok {
		return nil
	}

	return gen(n, fset, content, source)
}
