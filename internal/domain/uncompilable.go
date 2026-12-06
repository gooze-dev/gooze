package domain

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"log/slog"
	"path"
	"slices"
	"strings"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

// buildChecks finds the mutants of a file that can't build, so they aren't
// tested: an operator other than + on strings (see dropStringOps), a
// constant divisor of an integer division made zero, a case value made equal
// to another constant case of its switch, and an ordering comparison of
// operands without an order. It counts the mutants it skips by mutagen.
type buildChecks struct {
	typed typeInfo
	fset  *token.FileSet
	// divisors are the divisors of the integer divisions and remainders.
	divisors []Span
	// cases are the case values of each switch with a tag, and the keys of
	// each composite literal: none may equal another.
	cases [][]Span
	// fixed are the string literals no mutant may change: import paths and
	// struct tags, which must stay as they are, and a literal indexed or
	// sliced, whose constant index may then be out of range.
	fixed []Span
	// unordered are the offsets of the operators of the binary expressions
	// with an operand whose type has no order: no ordering operator builds
	// there.
	unordered map[int]bool
	skipped   map[string]int
	// selectors counts the uses of each import's name as x in x.f (see
	// importNames). dotImport is set when the file imports a package with
	// ".", whose uses can't be counted.
	selectors map[string]int
	imports   map[string]bool
	// reads indexes the reads of local variables and imports, which a
	// branch mutant mustn't remove the last of.
	reads     readIndex
	dotImport bool
	// subsumed counts the comparison mutants subsumption left out.
	subsumed int
}

// newBuildChecks indexes the divisions, switches and comparisons of file.
// Without type information (typed is empty) only the divisions of constants
// are known to be integer ones, and no operand is known to have no order.
func newBuildChecks(file *ast.File, fset *token.FileSet, typed typeInfo) *buildChecks {
	checks := &buildChecks{typed: typed, fset: fset, unordered: map[int]bool{}, skipped: map[string]int{}}
	checks.imports, checks.dotImport = fileImportNames(file), hasDotImport(file)
	checks.selectors = selectorNames(file, checks.imports)
	checks.reads = newReadIndex(file, fset, checks.imports)

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BinaryExpr:
			checks.indexBinary(node)
		case *ast.AssignStmt:
			if (node.Tok == token.QUO_ASSIGN || node.Tok == token.REM_ASSIGN) && checks.isInteger(node.Lhs[0]) {
				checks.divisors = append(checks.divisors, checks.spanOf(node.Rhs[0]))
			}
		case *ast.SwitchStmt:
			if node.Tag != nil {
				checks.cases = append(checks.cases, caseValues(node, checks.spanOf))
			}
		case *ast.CompositeLit:
			checks.cases = append(checks.cases, literalKeys(node, checks.spanOf))
		default:
			checks.fixed = append(checks.fixed, fixedLiterals(n, checks.spanOf)...)
		}

		return true
	})

	return checks
}

// indexBinary records the divisor of an integer division or remainder, and
// the operator of a binary expression with an operand without an order.
func (c *buildChecks) indexBinary(node *ast.BinaryExpr) {
	if (node.Op == token.QUO || node.Op == token.REM) && c.isInteger(node.X) {
		c.divisors = append(c.divisors, c.spanOf(node.Y))
	}

	if c.typed.unordered[c.spanOf(node.X)] || c.typed.unordered[c.spanOf(node.Y)] {
		c.unordered[c.fset.Position(node.OpPos).Offset] = true
	}
}

// spanOf returns the span of n.
func (c *buildChecks) spanOf(n ast.Node) Span {
	return Span{Start: c.fset.Position(n.Pos()).Offset, End: c.fset.Position(n.End()).Offset}
}

// isInteger reports whether e is known to be an integer: type information
// says so, or e is a constant, whose division by zero doesn't build either.
func (c *buildChecks) isInteger(e ast.Expr) bool {
	_, known := constValue(e)

	return known || c.typed.integers[c.spanOf(e)]
}

// caseValues returns the spans of the case values of sw.
func caseValues(sw *ast.SwitchStmt, spanOf func(ast.Node) Span) []Span {
	var spans []Span

	for _, stmt := range sw.Body.List {
		if clause, ok := stmt.(*ast.CaseClause); ok {
			for _, value := range clause.List {
				spans = append(spans, spanOf(value))
			}
		}
	}

	return spans
}

// literalKeys returns the spans of the keys of a composite literal.
func literalKeys(lit *ast.CompositeLit, spanOf func(ast.Node) Span) []Span {
	var spans []Span

	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			spans = append(spans, spanOf(kv.Key))
		}
	}

	return spans
}

// fixedLiterals returns the spans of the string literals of n that no mutant
// may change: an import path, a struct tag, a literal indexed or sliced.
func fixedLiterals(n ast.Node, spanOf func(ast.Node) Span) []Span {
	var lit *ast.BasicLit

	switch node := n.(type) {
	case *ast.ImportSpec:
		lit = node.Path
	case *ast.Field:
		lit = node.Tag
	case *ast.IndexExpr:
		lit = stringLit(node.X)
	case *ast.SliceExpr:
		lit = stringLit(node.X)
	}

	if lit == nil {
		return nil
	}

	return []Span{spanOf(lit)}
}

// stringLit returns expr when it is a string literal, else nil.
func stringLit(expr ast.Expr) *ast.BasicLit {
	// Equivalent mutant: STRING is the last literal kind, and no other kind
	// of literal is indexed, so == is <= and >=.
	if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING { //gooze:ignore comparison
		return lit
	}

	return nil
}

// keepBuilding drops the mutants of n that can't build and counts them.
func (c *buildChecks) keepBuilding(mutationType mgen.Type, mutations []m.Mutation, n ast.Node, fset *token.FileSet, content []byte) []m.Mutation {
	before := len(mutations)

	if fn, ok := n.(*ast.FuncDecl); ok && mutationType == mgen.Body && fn.Body != nil && c.bodyHoldsLastUse(fn) {
		mutations = nil
	}

	mutations = dropStringOps(mutationType, mutations, n, fset, content, c.typed.strings)
	mutations = slices.DeleteFunc(mutations, func(mutation m.Mutation) bool {
		return c.breaksBuild(content, mutation.MutatedCode) || mutationType == mgen.Branch && c.removesLastRead(n, fset, content, mutation.MutatedCode)
	})
	c.skipped[mutationType.Name] += before - len(mutations)

	return mutations
}

// fixedByType reports whether at is in a string literal type information
// says no mutant may change.
func (c *buildChecks) fixedByType(at int) bool {
	for lit := range c.typed.fixed {
		if lit.contains(at) {
			return true
		}
	}

	return false
}

// removesLastRead reports whether mutated, a branch mutant of n, removes the
// last read of a variable, label or import (see readIndex.removesLastRead).
func (c *buildChecks) removesLastRead(n ast.Node, fset *token.FileSet, content, mutated []byte) bool {
	return n != nil && c.reads.removesLastRead(fset.Position(n.Pos()).Offset, fset.Position(n.End()).Offset, content, mutated)
}

// breaksBuild reports whether mutated, a change of content, makes a divisor
// constant zero, a case value equal to another of its switch, or orders
// operands without an order.
func (c *buildChecks) breaksBuild(content, mutated []byte) bool {
	at := firstDifference(content, mutated)
	if at < 0 {
		return false
	}

	if c.unordered[at] && slices.Contains([]string{"<", "<=", ">", ">="}, replacementOf(content, mutated)) {
		return true
	}

	for _, divisor := range c.divisors {
		if divisor.contains(at) && isZero(mutatedValue(divisor, content, mutated)) {
			return true
		}
	}

	if slices.ContainsFunc(c.fixed, func(lit Span) bool { return lit.contains(at) }) || c.fixedByType(at) {
		return true
	}

	return slices.ContainsFunc(c.cases, func(values []Span) bool {
		return duplicatesCase(values, at, content, mutated, c.typed.constants)
	})
}

// duplicatesCase reports whether mutated, changed at offset at, gives one of
// the case values the value of another.
func duplicatesCase(values []Span, at int, content, mutated []byte, constants map[Span]constant.Value) bool {
	i := slices.IndexFunc(values, func(value Span) bool { return value.contains(at) })
	if i < 0 {
		return false
	}

	changed, known := mutatedValue(values[i], content, mutated)
	if !known {
		return false
	}

	for j, value := range values {
		if other, ok := valueOf(value, content, constants); ok && j != i && equalValues(changed, other) {
			return true
		}
	}

	return false
}

// contains reports whether offset is inside s.
func (s Span) contains(offset int) bool {
	return s.Start <= offset && offset < s.End
}

// mutatedValue returns the constant value of the expression at s of content
// once mutated, which changes it, has changed it, and whether it is known.
func mutatedValue(s Span, content, mutated []byte) (constant.Value, bool) {
	return exprValue(mutated[s.Start : s.End+len(mutated)-len(content)])
}

// valueOf returns the constant value of the expression of content at span:
// from its text, or from constants when it names one.
func valueOf(span Span, content []byte, constants map[Span]constant.Value) (constant.Value, bool) {
	if value, ok := exprValue(content[span.Start:span.End]); ok {
		return value, true
	}

	value, ok := constants[span]

	return value, ok
}

// exprValue returns the constant value of the Go expression src, and whether
// it is known: src only has literals and operators.
func exprValue(src []byte) (constant.Value, bool) {
	expr, err := parser.ParseExpr(string(src))
	if err != nil {
		return nil, false
	}

	return constValue(expr)
}

// isZero reports whether a known value is zero.
func isZero(v constant.Value, known bool) bool {
	return known && constant.Sign(v) == 0
}

// equalValues reports whether a and b are equal: two numbers or two strings
// with the same value.
func equalValues(a, b constant.Value) bool {
	sameKind := isNumber(a) && isNumber(b) || isString(a) && isString(b)

	return sameKind && constant.Compare(a, token.EQL, b)
}

// kindIs reports whether v is of one of kinds.
func kindIs(v constant.Value, kinds ...constant.Kind) bool {
	return slices.Contains(kinds, v.Kind())
}

func isNumber(v constant.Value) bool {
	return kindIs(v, constant.Int, constant.Float, constant.Complex)
}
func isInt(v constant.Value) bool    { return kindIs(v, constant.Int) }
func isString(v constant.Value) bool { return kindIs(v, constant.String) }

func bothNumbers(x, y constant.Value) bool { return isNumber(x) && isNumber(y) }
func bothInts(x, y constant.Value) bool    { return isInt(x) && isInt(y) }

// constValue returns the value of e and whether it is known: e is built of
// literals, parentheses and arithmetic operators. A name, a call, a shift or
// a division by zero is unknown.
func constValue(e ast.Expr) (constant.Value, bool) {
	switch node := e.(type) {
	case *ast.BasicLit:
		// A literal of a file that parsed is valid.
		return constant.MakeFromLiteral(node.Value, node.Kind, 0), true
	case *ast.ParenExpr:
		return constValue(node.X)
	case *ast.UnaryExpr:
		return unaryValue(node)
	case *ast.BinaryExpr:
		return binaryValue(node)
	default:
		return nil, false
	}
}

// unaryOperands are the unary operators constValue knows, with the operands
// each takes.
var unaryOperands = map[token.Token]func(constant.Value) bool{
	token.ADD: isNumber,
	token.SUB: isNumber,
	token.XOR: isInt,
}

// unaryValue is constValue for +x, -x and ^x.
func unaryValue(node *ast.UnaryExpr) (constant.Value, bool) {
	x, ok := constValue(node.X)
	takes, known := unaryOperands[node.Op]

	if !ok || !known || !takes(x) {
		return nil, false
	}

	return constant.UnaryOp(node.Op, x, 0), true
}

// binaryOperands are the binary operators constValue knows, with the
// operands each takes.
var binaryOperands = map[token.Token]func(x, y constant.Value) bool{
	token.ADD:     func(x, y constant.Value) bool { return bothNumbers(x, y) || isString(x) && isString(y) },
	token.SUB:     bothNumbers,
	token.MUL:     bothNumbers,
	token.QUO:     bothNumbers,
	token.REM:     bothInts,
	token.AND:     bothInts,
	token.OR:      bothInts,
	token.XOR:     bothInts,
	token.AND_NOT: bothInts,
}

// binaryValue is constValue for the arithmetic operators. Dividing two
// integers truncates, as Go does; dividing by zero is unknown.
func binaryValue(node *ast.BinaryExpr) (constant.Value, bool) {
	x, okX := constValue(node.X)
	y, okY := constValue(node.Y)
	takes, known := binaryOperands[node.Op]

	switch {
	case !okX || !okY || !known || !takes(x, y):
		return nil, false
	case slices.Contains([]token.Token{token.QUO, token.REM}, node.Op) && constant.Sign(y) == 0:
		return nil, false
	case node.Op == token.QUO && bothInts(x, y):
		return constant.BinaryOp(x, token.QUO_ASSIGN, y), true
	default:
		return constant.BinaryOp(x, node.Op, y), true
	}
}

// logSkipped logs, at debug level, how many mutants of file each mutagen
// skipped because they can't build.
func (c *buildChecks) logSkipped(file string) {
	for name, count := range c.skipped {
		// Equivalent mutant: a count is never negative.
		if count > 0 { //gooze:ignore comparison
			slog.Debug("Skipped mutants that can't build", "file", file, "mutagen", name, "count", count)
		}
	}

	// Equivalent mutant: a count is never negative.
	if c.subsumed > 0 { //gooze:ignore comparison
		slog.Debug("Left out comparison mutants that others subsume", "file", file, "count", c.subsumed)
	}
}

// bodyHoldsLastUse reports whether fn's body holds every use of an import's
// name, so the file wouldn't build without it, or the file has a dot
// import, whose uses can't be told.
func (c *buildChecks) bodyHoldsLastUse(fn *ast.FuncDecl) bool {
	if c.dotImport {
		return true
	}

	for name, uses := range selectorNames(fn.Body, c.imports) {
		// Equivalent mutant: the body's uses are among the file's, so == is >=.
		if uses == c.selectors[name] { //gooze:ignore comparison
			return true
		}
	}

	return false
}

// selectorNames counts the uses of each identifier x of node in x.f that
// resolves to nothing in its file and, unless imports is nil, is one of
// imports.
func selectorNames(node ast.Node, imports map[string]bool) map[string]int {
	names := map[string]int{}

	ast.Inspect(node, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Obj == nil && (imports == nil || imports[id.Name]) {
				// Equivalent mutant: counting down counts both the body and
				// the file down alike.
				names[id.Name]++ //gooze:ignore increment
			}
		}

		return true
	})

	return names
}

// fileImportNames returns the names file's imports give their packages: the name
// an import states, else its path's last element (see pathPackageName). When a
// name taken from a path isn't used in the file, the package name differs
// from it, and nil makes every name that resolves to nothing count.
func fileImportNames(file *ast.File) map[string]bool {
	names := map[string]bool{}
	used := selectorNames(file, nil)

	for _, spec := range file.Imports {
		switch {
		case spec.Name != nil:
			names[spec.Name.Name] = true
		// Equivalent mutant: a count is never negative, so > 0 is != 0.
		case used[pathPackageName(spec.Path.Value)] > 0: //gooze:ignore comparison
			names[pathPackageName(spec.Path.Value)] = true
		default:
			return nil
		}
	}

	return names
}

// pathPackageName returns the package name an import path most likely has: its
// last element, without a version, as yaml for "gopkg.in/yaml.v3" or y for
// "github.com/x/y/v2".
func pathPackageName(importPath string) string {
	importPath = strings.Trim(importPath, `"`)
	name := path.Base(importPath)

	if isVersion(name) && path.Dir(importPath) != "." {
		name = path.Base(path.Dir(importPath))
	}

	name, _, _ = strings.Cut(name, ".")

	return name
}

// isVersion reports whether element is a major version, as v2.
func isVersion(element string) bool {
	// Equivalent mutant: path.Base never returns "", so > 1 is != 1.
	return len(element) > 1 && element[0] == 'v' && strings.Trim(element[1:], "0123456789") == "" //gooze:ignore comparison
}

// hasDotImport reports whether file imports a package with ".".
func hasDotImport(file *ast.File) bool {
	return slices.ContainsFunc(file.Imports, func(spec *ast.ImportSpec) bool {
		// Equivalent mutant: no identifier sorts before ".", so == is <=;
		// a test pins >= with an alias.
		return spec.Name != nil && spec.Name.Name == "." //gooze:ignore comparison
	})
}
