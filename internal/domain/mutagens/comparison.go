package mutagens

import (
	"go/ast"
	"go/token"
	"slices"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// GenerateComparisonMutations generates comparison operator mutations for the
// given AST node, leaving out the mutants that are equivalent because one
// operand is a bound of the other (see impossibleOrdering) or because the
// comparison stops a counting loop (see countingLoopMutantOp).
func GenerateComparisonMutations(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	return GenerateComparisonMutationsWith(n, fset, content, source, Facts{})
}

// Facts holds what type information tells about the expressions of a file.
// The zero value knows nothing, which turns off the rules that need it.
type Facts struct {
	// Indexed holds the [start, end) offsets of the expressions a range
	// gives keys in [0, len) over: slices, arrays, pointers to arrays,
	// strings and integers. A map's keys can be negative.
	Indexed map[[2]int]bool
	// NonNegative holds the [start, end) offsets of expressions go/types proves
	// are never negative: unsigned integers and standard-library functions or
	// methods documented as non-negative.
	NonNegative map[[2]int]bool
	// ShadowedLenCap holds the [start, end) offsets of calls named len or cap
	// that go/types does not resolve to Go's predeclared built-in.
	ShadowedLenCap map[[2]int]bool
	// TypeBounds holds, by comparison [start, end) offsets, the ordering ruled
	// out because one operand is a math.Min*/Max* bound of the other's type.
	TypeBounds map[[2]int]Orderings
	// Index holds the per-file AST index built once for comparison rules.
	Index *FileIndex
	// Equivalent generates the mutants the rules hold for equivalent too,
	// each with its Equivalent set, instead of leaving them out.
	Equivalent bool
	// AllReplacements keeps every replacement of a comparison, also the ones
	// another replacement subsumes (see SufficientComparisons).
	AllReplacements bool
	// Zeros holds, by [start, end) offsets, the zero value as code of each
	// result of a return statement that has one (see the return mutagen).
	Zeros map[[2]int]string
	// Calls holds, by [start, end) offsets, the mutants of each call that
	// build (see the call mutagen).
	Calls map[[2]int]CallMutations
}

// The rules that hold a comparison mutant for equivalent, as reports name
// them.
const (
	RuleMinimumOperand = "minimum-operand"
	RuleCountingLoop   = "counting-loop"
)

func (f Facts) span(fset *token.FileSet, e ast.Expr) [2]int {
	return [2]int{fset.Position(e.Pos()).Offset, fset.Position(e.End()).Offset}
}

func (f Facts) isIndexed(fset *token.FileSet, e ast.Expr) bool {
	return f.Indexed[f.span(fset, e)]
}

func (f Facts) isNonNegative(fset *token.FileSet, e ast.Expr) bool {
	return f.NonNegative[f.span(fset, e)]
}

func (f Facts) isShadowedLenCap(fset *token.FileSet, e ast.Expr) bool {
	return f.ShadowedLenCap[f.span(fset, e)]
}

// GenerateComparisonMutationsWith is GenerateComparisonMutations with what
// facts tell about the types: the key of a range over an indexed expression
// is in [0, len), so 0 is its minimum and len(x)-1 its maximum.
func GenerateComparisonMutationsWith(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source, facts Facts) []m.Mutation {
	expr, ok := n.(*ast.BinaryExpr)
	if !ok || !isComparisonOp(expr.Op) {
		return nil
	}

	if facts.Index == nil {
		return generateBinaryExprMutations(n, fset, content, source, mgen.Comparison, isComparisonOp, getComparisonAlternatives)
	}

	// The operator of the equivalent mutant of each rule; the first rule
	// keeps a mutant that two hold for equivalent.
	equivalent := map[token.Token]string{countingLoopMutantOp(expr, fset, facts): RuleCountingLoop}
	equivalent[equivalentOpFor(expr.Op, impossibleOrdering(expr, fset, facts))] = RuleMinimumOperand

	var alts []token.Token

	for _, op := range getComparisonAlternatives(expr.Op) {
		if _, isEquivalent := equivalent[op]; isEquivalent && !facts.Equivalent {
			continue
		}

		alts = append(alts, op)
	}

	kept := viableOps(expr, alts)
	mutations := generateBinaryExprMutations(n, fset, content, source, mgen.Comparison, isComparisonOp, func(token.Token) []token.Token { return kept })

	for i := range mutations {
		if rule, ok := equivalent[kept[i]]; ok {
			mutations[i].Equivalent = &m.Equivalent{Rule: rule}
		}
	}

	return mutations
}

// Orderings is a set of the orders two operands can be in.
type Orderings uint8

// The orders two operands can be in.
const (
	Less Orderings = 1 << iota
	Equal
	Greater
)

// truth returns the orderings in which op holds.
func truth(op token.Token) Orderings {
	switch op {
	case token.LSS:
		return Less
	case token.GTR:
		return Greater
	case token.LEQ:
		return Less | Equal
	case token.GEQ:
		return Equal | Greater
	case token.EQL:
		return Equal
	default:
		return Less | Greater
	}
}

// Differs returns the orderings in which replacing op with alt changes the
// result: the inputs a test needs to tell the mutant from the original.
func Differs(op, alt token.Token) Orderings {
	return truth(op) ^ truth(alt)
}

// SufficientComparisons returns the candidate replacements of op that
// subsume the others. A candidate is left out when another one differs from
// op on a strict subset of its orderings, or on the same ones and comes
// first, since a test telling that one from op tells it apart too. Orderings
// in impossible can't occur and count for none, and a candidate that differs
// on none of the rest is equivalent and left out too.
func SufficientComparisons(op token.Token, candidates []token.Token, impossible Orderings) []token.Token {
	var kept []token.Token

	for i, alt := range candidates {
		// Equivalent: orderings are unsigned, so != 0 is > 0.
		if d := Differs(op, alt) &^ impossible; d != 0 && !subsumed(op, candidates, i, d, impossible) { //gooze:ignore comparison
			kept = append(kept, alt)
		}
	}

	return kept
}

// subsumed reports whether another candidate than the i-th, which differs
// from op on d, differs on a strict subset of d, or on d itself and comes
// first.
func subsumed(op token.Token, candidates []token.Token, i int, d, impossible Orderings) bool {
	for j, other := range candidates {
		if j == i {
			continue
		}

		// Equivalent: orderings are unsigned, so == 0 is <= 0; a subset that
		// isn't d is below it; and j == i is skipped above, so j < i is j <= i.
		od := Differs(op, other) &^ impossible
		if od != 0 && od&^d == 0 && (od != d || j < i) { //gooze:ignore comparison
			return true
		}
	}

	return false
}

func isComparisonOp(op token.Token) bool {
	return op == token.LSS || op == token.GTR || op == token.LEQ ||
		op == token.GEQ || op == token.EQL || op == token.NEQ
}

func getComparisonAlternatives(original token.Token) []token.Token {
	allOps := []token.Token{token.LSS, token.GTR, token.LEQ, token.GEQ, token.EQL, token.NEQ}

	var alternatives []token.Token

	for _, op := range allOps {
		if op != original {
			alternatives = append(alternatives, op)
		}
	}

	return alternatives
}

// equivalentOpFor returns the comparison operator that differs from op only on
// impossible orderings, or token.ILLEGAL when none does.
func equivalentOpFor(op token.Token, impossible Orderings) token.Token {
	for _, alt := range getComparisonAlternatives(op) {
		if Differs(op, alt) == impossible {
			return alt
		}
	}

	return token.ILLEGAL
}

// impossibleOrdering returns the ordering between expr.X and expr.Y that
// cannot occur because one operand is a minimum or maximum of the other, or 0.
func impossibleOrdering(expr *ast.BinaryExpr, fset *token.FileSet, facts Facts) Orderings {
	switch bound := facts.TypeBounds[facts.span(fset, expr)]; bound {
	case Less, Greater:
		return bound
	default:
	}

	switch {
	case isMinimumOf(expr.Y, expr.X, fset, facts),
		isRangeKeyMaximum(expr.X, expr.Y, fset, facts):
		return Less
	case isMinimumOf(expr.X, expr.Y, fset, facts),
		isRangeKeyMaximum(expr.Y, expr.X, fset, facts):
		return Greater
	default:
		return 0
	}
}

// isMinimumOf reports whether minimum is a literal no value of v can be below:
// the empty string, or 0 compared with a value that is never negative (see
// isNonNegative).
func isMinimumOf(minimum, v ast.Expr, fset *token.FileSet, facts Facts) bool {
	lit, ok := minimum.(*ast.BasicLit)
	if !ok {
		return false
	}

	switch lit.Kind {
	case token.STRING:
		return lit.Value == `""` || lit.Value == "``"
	case token.INT:
		// Equivalent mutants: no integer literal sorts before "0".
		return lit.Value == "0" && isNonNegative(v, fset, facts) //gooze:ignore comparison
	default:
		return false
	}
}

// lenCapArg returns the single argument of e when e calls one of names (len or
// cap) and is not shadowed locally or across the package.
func lenCapArg(e ast.Expr, fset *token.FileSet, facts Facts, names ...string) ast.Expr {
	if facts.isShadowedLenCap(fset, e) {
		return nil
	}

	return builtinArg(e, names...)
}

// builtinArg returns the single argument of e when e is a call to one of the
// named predeclared built-ins (not shadowed in the file), or nil.
func builtinArg(e ast.Expr, names ...string) ast.Expr {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return nil
	}

	ident, ok := call.Fun.(*ast.Ident)
	if !ok || ident.Obj != nil || !slices.Contains(names, ident.Name) {
		return nil
	}

	return call.Args[0]
}

// isNonNegative reports whether e is never negative, judged from facts
// (unsigned integers and non-negative standard-library calls), built-in len or
// cap, local counters (see isNonNegativeVar), or a range key (see rangeKey).
func isNonNegative(e ast.Expr, fset *token.FileSet, facts Facts) bool {
	if facts.isNonNegative(fset, e) {
		return true
	}

	switch v := e.(type) {
	case *ast.CallExpr:
		return lenCapArg(v, fset, facts, "len", "cap") != nil
	case *ast.Ident:
		_, key := rangeKey(v, fset, facts)

		return key || isNonNegativeVar(v, fset, facts)
	default:
		return false
	}
}

type writeKey struct {
	decl ast.Node
	name string
}

// FileIndex holds per-file information built in one pass over an *ast.File so
// comparison checks run without re-parsing or repeated full-file walks.
type FileIndex struct {
	packageLevel map[*ast.ValueSpec]bool
	writes       map[writeKey][]ast.Node
	loops        map[*ast.BinaryExpr]*ast.ForStmt
}

// NewFileIndex indexes file's package-level specs, variable writes, and
// for-loop condition conjuncts in a single pass.
func NewFileIndex(file *ast.File) *FileIndex {
	idx := &FileIndex{
		packageLevel: map[*ast.ValueSpec]bool{},
		writes:       map[writeKey][]ast.Node{},
		loops:        map[*ast.BinaryExpr]*ast.ForStmt{},
	}

	for _, decl := range file.Decls {
		if gen, ok := decl.(*ast.GenDecl); ok {
			for _, spec := range gen.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					idx.packageLevel[vs] = true
				}
			}
		}
	}

	ast.Inspect(file, idx.visit)

	return idx
}

func (idx *FileIndex) visit(n ast.Node) bool {
	if f, ok := n.(*ast.ForStmt); ok {
		for _, c := range conjuncts(f.Cond) {
			idx.loops[c] = f
		}
	}

	for _, target := range writeTargets(n) {
		ident, ok := target.(*ast.Ident)
		if !ok || ident.Obj == nil {
			continue
		}

		if decl, ok := ident.Obj.Decl.(ast.Node); ok && n != decl {
			k := writeKey{decl: decl, name: ident.Name}
			idx.writes[k] = append(idx.writes[k], n)
		}
	}

	return true
}

func (idx *FileIndex) writesOf(ident *ast.Ident) []ast.Node {
	decl, _ := ident.Obj.Decl.(ast.Node)

	return idx.writes[writeKey{decl: decl, name: ident.Name}]
}

// rangeKey returns the expression ident ranges over when ident is the key a
// range clause defines over an indexed expression (see Facts) and nothing else
// writes it: the key is then in [0, len).
func rangeKey(ident *ast.Ident, fset *token.FileSet, facts Facts) (ast.Expr, bool) {
	over, ok := rangeClause(ident)
	if !ok || !facts.isIndexed(fset, over) {
		return nil, false
	}

	for _, write := range facts.Index.writesOf(ident) {
		if r, ok := write.(*ast.RangeStmt); !ok || !definesKey(r) {
			return nil, false
		}
	}

	return over, true
}

// definesKey reports whether r is the range clause that declares its key, not
// one that assigns a key declared before (for i = range x).
func definesKey(r *ast.RangeStmt) bool {
	key, ok := r.Key.(*ast.Ident)
	if !ok || key.Obj == nil {
		return false
	}

	decl, ok := key.Obj.Decl.(*ast.AssignStmt)

	return ok && decl.Lhs[0] == r.Key
}

// rangeClause returns the expression ident ranges over when ident is the key of
// a range clause. The parser declares range keys with an assignment from
// "range x".
func rangeClause(ident *ast.Ident) (ast.Expr, bool) {
	if ident.Obj == nil {
		return nil, false
	}

	decl, ok := ident.Obj.Decl.(*ast.AssignStmt)
	if !ok {
		return nil, false
	}

	over, ok := decl.Rhs[0].(*ast.UnaryExpr)
	if !ok {
		return nil, false
	}

	// A switch, not over.Op != token.RANGE, which would add equivalent < and >
	// mutants: RANGE sorts after every unary operator.
	switch over.Op {
	case token.RANGE:
	default:
		return nil, false
	}

	key, ok := decl.Lhs[0].(*ast.Ident)

	return over.X, ok && key.Name == ident.Name
}

// isRangeKeyMaximum reports whether bound is len(x)-1 for a range key v over
// x (see rangeKey), the largest key, and nothing writes x after it is
// declared, so its length stays the one the range started with.
func isRangeKeyMaximum(bound, v ast.Expr, fset *token.FileSet, facts Facts) bool {
	key, ok := v.(*ast.Ident)
	if !ok {
		return false
	}

	over, ok := rangeKey(key, fset, facts)
	if !ok {
		return false
	}

	x, ok := over.(*ast.Ident)
	if !ok || x.Obj == nil || !isLenOf(bound, x, fset, facts) {
		return false
	}

	return len(facts.Index.writesOf(x)) == 0
}

// isLenOf reports whether bound is len(x)-1. A cap can be more than the
// length, so cap(x)-1 is not the largest key.
func isLenOf(bound ast.Expr, x *ast.Ident, fset *token.FileSet, facts Facts) bool {
	minus, ok := bound.(*ast.BinaryExpr)
	if !ok || minus.Op != token.SUB || !isLiteral(minus.Y, "1") {
		return false
	}

	arg, ok := lenCapArg(minus.X, fset, facts, "len").(*ast.Ident)

	return ok && arg.Obj == x.Obj
}

// isNonNegativeVar reports whether ident is a local variable that starts
// non-negative and is only ever increased (see isOnlyIncreased).
func isNonNegativeVar(ident *ast.Ident, fset *token.FileSet, facts Facts) bool {
	if ident.Obj == nil {
		return false
	}

	switch decl := ident.Obj.Decl.(type) {
	case *ast.ValueSpec:
		return isNonNegativeLocalVar(decl, ident, fset, facts)
	case *ast.AssignStmt:
		value := definedValue(decl, ident.Name)

		return value != nil && isNonNegativeStart(value, fset, facts) && isOnlyIncreased(ident, facts.Index)
	default:
		return false
	}
}

// isNonNegativeLocalVar reports whether the variable ident that the var spec
// declares inside a function starts non-negative (its zero value, or a value
// isNonNegativeStart accepts) and is only ever increased.
func isNonNegativeLocalVar(spec *ast.ValueSpec, ident *ast.Ident, fset *token.FileSet, facts Facts) bool {
	value, ok := specValue(spec, ident.Name)

	return ok && (value == nil || isNonNegativeStart(value, fset, facts)) &&
		!facts.Index.packageLevel[spec] && isOnlyIncreased(ident, facts.Index)
}

// isNonNegativeStart reports whether value is a non-negative starting value
// for a counter: a basic literal (a literal is never negative; a sign is a
// unary expression), a non-negative expression known to facts, or built-in
// len/cap.
func isNonNegativeStart(value ast.Expr, fset *token.FileSet, facts Facts) bool {
	if facts.isNonNegative(fset, value) {
		return true
	}

	switch v := value.(type) {
	case *ast.BasicLit:
		return true
	case *ast.CallExpr:
		return lenCapArg(v, fset, facts, "len", "cap") != nil
	default:
		return false
	}
}

// specValue returns the value the var spec gives name: nil when it has no
// values (the zero value), and false when name isn't in spec or one call
// gives several names their values.
func specValue(spec *ast.ValueSpec, name string) (ast.Expr, bool) {
	for i, n := range spec.Names {
		if n.Name != name {
			continue
		}

		switch len(spec.Values) {
		case 0:
			return nil, true
		case len(spec.Names):
			return spec.Values[i], true
		}
	}

	return nil, false
}

// definedValue returns the value the := statement assign gives name, or nil
// when one call defines several names.
func definedValue(assign *ast.AssignStmt, name string) ast.Expr {
	// Equivalent: := never has more values than names, so != is >.
	if len(assign.Lhs) != len(assign.Rhs) { //gooze:ignore comparison
		return nil
	}

	for i, lhs := range assign.Lhs {
		if ident, ok := lhs.(*ast.Ident); ok && ident.Name == name {
			return assign.Rhs[i]
		}
	}

	return nil
}

// increases are the writes that can only make a variable larger: name++ and
// name += a literal.
var increases = map[token.Token]bool{token.INC: true, token.ADD_ASSIGN: true}

// isOnlyIncreased reports whether every write to ident after its definition
// increases it: name++ or name += a literal (never negative, see
// isNonNegativeStart).
func isOnlyIncreased(ident *ast.Ident, idx *FileIndex) bool {
	for _, write := range idx.writesOf(ident) {
		switch w := write.(type) {
		case *ast.IncDecStmt:
			if !increases[w.Tok] {
				return false
			}
		case *ast.AssignStmt:
			if _, lit := w.Rhs[0].(*ast.BasicLit); !increases[w.Tok] || !lit {
				return false
			}
		default:
			return false
		}
	}

	return true
}

// writeTargets returns the expressions n writes to. A range clause's key and
// value count even when it defines them: new variables never match def.
func writeTargets(n ast.Node) []ast.Expr {
	switch stmt := n.(type) {
	case *ast.AssignStmt:
		return stmt.Lhs
	case *ast.IncDecStmt:
		return []ast.Expr{stmt.X}
	case *ast.UnaryExpr:
		if stmt.Op == token.AND {
			return []ast.Expr{stmt.X}
		}
	case *ast.RangeStmt:
		return []ast.Expr{stmt.Key, stmt.Value}
	}

	return nil
}

// countingLoopMutantOp returns token.NEQ when expr stops a counting loop, so
// its != mutant is equivalent, and token.ILLEGAL otherwise. A counter that
// starts at or below its bound and steps by one can't jump past the bound, so
// "i < bound" behaves as "i != bound" (see countsUpTo); counting down to 0,
// "i > 0" behaves as "i != 0" (see countsDownTo0).
func countingLoopMutantOp(expr *ast.BinaryExpr, fset *token.FileSet, facts Facts) token.Token {
	loop := facts.Index.loops[expr]
	if loop == nil || !countsToBound(loop, expr, fset, facts) {
		return token.ILLEGAL
	}

	return token.NEQ
}

// conjuncts returns the comparisons cond requires together: cond itself, or
// the operands of its top-level && chain.
func conjuncts(cond ast.Expr) []*ast.BinaryExpr {
	if paren, ok := cond.(*ast.ParenExpr); ok {
		return conjuncts(paren.X)
	}

	bin, ok := cond.(*ast.BinaryExpr)
	if !ok {
		return nil
	}

	// A switch, not ==, which would add the equivalent <= mutant: no boolean
	// operator sorts below &&.
	switch bin.Op {
	case token.LAND:
		return append(conjuncts(bin.X), conjuncts(bin.Y)...)
	default:
		return []*ast.BinaryExpr{bin}
	}
}

// countsToBound reports whether cond, a conjunct of loop's condition, compares
// a counter of loop with its bound: "v < bound" or "bound > v" counting up
// from 0 (see countsUpTo), or "v > 0" or "0 < v" counting down (see
// countsDownTo0).
func countsToBound(loop *ast.ForStmt, cond *ast.BinaryExpr, fset *token.FileSet, facts Facts) bool {
	switch cond.Op {
	case token.LSS:
		return countsUpTo(loop, cond.X, cond.Y, fset, facts) || countsDownTo0(loop, cond.Y, cond.X, fset, facts)
	case token.GTR:
		return countsUpTo(loop, cond.Y, cond.X, fset, facts) || countsDownTo0(loop, cond.X, cond.Y, fset, facts)
	default:
		return false
	}
}

// countsUpTo reports whether counter starts at 0 and its only write is one
// step of +1 per iteration of loop (see stepsOnce), and bound never drops
// below the counter: a literal, len or cap of a variable that is never
// written, or a variable isNonNegativeVar accepts, which only grows.
func countsUpTo(loop *ast.ForStmt, counter, bound ast.Expr, fset *token.FileSet, facts Facts) bool {
	v, ok := counter.(*ast.Ident)
	if !ok || v.Obj == nil {
		return false
	}

	start, ok := counterStart(v)
	if !ok || !isZero(start) || !stepsOnce(loop, v, token.INC, token.ADD_ASSIGN, facts.Index) {
		return false
	}

	return isStableBound(bound, fset, facts)
}

// countsDownTo0 reports whether zero is 0 and counter starts non-negative and
// its only write is one step of -1 per iteration of loop (see stepsOnce).
func countsDownTo0(loop *ast.ForStmt, counter, zero ast.Expr, fset *token.FileSet, facts Facts) bool {
	v, ok := counter.(*ast.Ident)
	if !ok || v.Obj == nil || !isZero(zero) {
		return false
	}

	start, ok := counterStart(v)

	return ok && start != nil && isNonNegativeStart(start, fset, facts) && stepsOnce(loop, v, token.DEC, token.SUB_ASSIGN, facts.Index)
}

// counterStart returns the value the counter v is defined with by := or a
// local var: nil for a var without a value (the zero value), and false for
// any other declaration.
func counterStart(v *ast.Ident) (ast.Expr, bool) {
	switch decl := v.Obj.Decl.(type) {
	case *ast.AssignStmt:
		value := definedValue(decl, v.Name)

		return value, value != nil
	case *ast.ValueSpec:
		return specValue(decl, v.Name)
	default:
		return nil, false
	}
}

// isZero reports whether e is the integer literal 0; a var's zero value is
// passed as nil and counts too.
func isZero(e ast.Expr) bool {
	return e == nil || isLiteral(e, "0")
}

// isLiteral reports whether e is the basic literal written as value. A switch,
// not ==, keeps the ordering mutants of string comparison away: no literal
// sorts below "0" but strings and floats such as .5, which are not 0.
func isLiteral(e ast.Expr, value string) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok {
		return false
	}

	switch lit.Value {
	case value:
		return true
	default:
		return false
	}
}

// stepsOnce reports whether the counter v has exactly one write besides its
// declaration, and it is v++ (or v--, per inc) or v += 1 (v -= 1, per add):
// either loop's post statement or a statement in loop's body that no nested
// loop or function literal repeats.
func stepsOnce(loop *ast.ForStmt, v *ast.Ident, inc, add token.Token, idx *FileIndex) bool {
	writes := idx.writesOf(v)

	if len(writes) != 1 || !isStep(writes[0], inc, add) {
		return false
	}

	return writes[0] == loop.Post || isOncePerIteration(loop.Body, writes[0])
}

// isStep reports whether write is a ++/-- of token inc, or a +=/-= of token
// add with the literal 1. Tokens are matched by switch, so no ordering mutant
// of a token comparison is generated.
func isStep(write ast.Node, inc, add token.Token) bool {
	switch w := write.(type) {
	case *ast.IncDecStmt:
		switch w.Tok {
		case inc:
			return true
		default:
			return false
		}
	case *ast.AssignStmt:
		switch w.Tok {
		case add:
			return isLiteral(w.Rhs[0], "1")
		default:
			return false
		}
	default:
		return false
	}
}

// isOncePerIteration reports whether stmt is in body outside any nested loop
// or function literal, so it runs at most once per iteration.
func isOncePerIteration(body *ast.BlockStmt, stmt ast.Node) bool {
	found := false

	ast.Inspect(body, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.ForStmt, *ast.RangeStmt, *ast.FuncLit:
			return false
		}

		if n == stmt {
			found = true
		}

		return !found
	})

	return found
}

// isStableBound reports whether bound never drops below a counter that
// started at 0: a literal, len or cap of a variable that is never written, or
// a variable isNonNegativeVar accepts.
func isStableBound(bound ast.Expr, fset *token.FileSet, facts Facts) bool {
	switch b := bound.(type) {
	case *ast.BasicLit:
		return true
	case *ast.CallExpr:
		arg, ok := lenCapArg(b, fset, facts, "len", "cap").(*ast.Ident)
		if !ok || arg.Obj == nil {
			return false
		}

		return len(facts.Index.writesOf(arg)) == 0
	case *ast.Ident:
		return isNonNegativeVar(b, fset, facts)
	default:
		return false
	}
}
