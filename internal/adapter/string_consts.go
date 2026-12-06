package adapter

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"

	"gooze.dev/pkg/gooze/internal/domain"
)

// constIndex finds, for a package's files, the string literals a mutant can't
// change without breaking a constant expression, and the values of the named
// constants that are case values or composite keys.
type constIndex struct {
	fset  *token.FileSet
	info  *types.Info
	exprs map[string]fileExprs
	// decls are the value expressions of the package's constants.
	decls map[*types.Const]ast.Expr
	// fixed and lensFixed are the constants whose literals fix and fixLens
	// followed already: fixing is the same the second time, and following a
	// constant once keeps a chain of them that each use the one before more
	// than once from taking exponential time.
	fixed, lensFixed map[*types.Const]bool
}

// addStringConsts adds to exprs the string literals of files that no mutant
// may change: those of a constant indexed or sliced with a constant, which
// may then be out of range, and those of a constant whose len is, or is in a
// constant that is, an array's length or a divisor. It adds the values of
// the named constants that are case values or composite keys, which a
// mutant mustn't duplicate either.
func addStringConsts(fset *token.FileSet, files []*ast.File, info *types.Info, exprs map[string]fileExprs) {
	ix := constIndex{
		fset: fset, info: info, exprs: exprs, decls: constDecls(files, info),
		fixed: map[*types.Const]bool{}, lensFixed: map[*types.Const]bool{},
	}

	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			ix.visit(n)

			return true
		})
	}
}

// visit indexes the constants n uses where a mutant would break the build.
func (ix constIndex) visit(n ast.Node) {
	switch node := n.(type) {
	case *ast.IndexExpr:
		ix.fixIndexed(node.X, node.Index)
	case *ast.SliceExpr:
		ix.fixIndexed(node.X, node.Low, node.High, node.Max)
	case *ast.ArrayType:
		ix.fixLens(node.Len)
	case *ast.BinaryExpr:
		ix.fixDivisorLens(node)
	case *ast.SwitchStmt:
		ix.addCases(node)
	case *ast.CompositeLit:
		ix.addKeys(node)
	}
}

// addCases records the values of the case values of sw that are named
// constants, and fixes the literal of each that a mutant would make equal to
// another case.
func (ix constIndex) addCases(sw *ast.SwitchStmt) {
	if sw.Tag == nil {
		return
	}

	var values []ast.Expr

	for _, stmt := range sw.Body.List {
		if clause, ok := stmt.(*ast.CaseClause); ok {
			values = append(values, clause.List...)
		}
	}

	ix.addList(values, ix.holdsInterfaces(ix.info.Types[sw.Tag].Type))
}

// addKeys does for the keys of lit what addCases does for case values.
func (ix constIndex) addKeys(lit *ast.CompositeLit) {
	m, ok := types.Unalias(ix.info.Types[lit].Type).Underlying().(*types.Map)
	iface := ok && ix.holdsInterfaces(m.Key())

	var keys []ast.Expr

	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			keys = append(keys, kv.Key)
		}
	}

	ix.addList(keys, iface)
}

// holdsInterfaces reports whether values of t are interfaces, where 1 and
// 1.0 are different values: a type parameter's are of one type.
func (ix constIndex) holdsInterfaces(t types.Type) bool {
	if t == nil {
		// Equivalent mutant: a switch's tag and a map literal always have a
		// type once they check; true only keeps them out when they don't.
		return true //gooze:ignore boolean
	}

	_, param := types.Unalias(t).(*types.TypeParam)

	return !param && types.IsInterface(t)
}

// addList records the values of the named constants of values, which no two
// may share, and fixes the literal of each declared by one that a strings
// mutant would make equal to another of values. In a list of interfaces only
// plain strings are compared: two values there are equal only with the same
// dynamic type, which 1 and 1.0, or a defined string type and string, are
// not.
func (ix constIndex) addList(values []ast.Expr, iface bool) {
	if iface {
		values = slices.DeleteFunc(slices.Clone(values), func(value ast.Expr) bool { return !ix.plainString(value) })
	}

	for i, value := range values {
		ix.addValue(value)
		ix.fixDuplicating(value, slices.Delete(slices.Clone(values), i, i+1))
	}
}

// plainString reports whether e is of type string: in a list of interfaces
// a constant has its default type, never an untyped one.
func (ix constIndex) plainString(e ast.Expr) bool {
	basic, ok := ix.info.Types[e].Type.(*types.Basic)

	// Equivalent mutant: after String come only unsafe.Pointer and the
	// untyped kinds, none of them a value's type in an interface list.
	return ok && basic.Kind() == types.String //gooze:ignore comparison
}

// fixDuplicating fixes the literal that declares the constant value names
// when "" or "gooze", what the strings mutagen makes of it, is the value of
// one of others.
func (ix constIndex) fixDuplicating(value ast.Expr, others []ast.Expr) {
	id, ok := ast.Unparen(value).(*ast.Ident)
	if !ok {
		return
	}

	c, _ := ix.info.Uses[id].(*types.Const)

	lit, ok := ix.decls[c].(*ast.BasicLit)
	// Equivalent mutant: a constant in a list of strings is declared by a
	// string literal, so != is < and >.
	if !ok || lit.Kind != token.STRING { //gooze:ignore comparison
		return
	}

	for _, other := range others {
		v := ix.info.Types[other].Value
		// Equivalent mutant: the other values of a list of strings are
		// strings, so == is <= and >=.
		if v != nil && v.Kind() == constant.String && (constant.StringVal(v) == "" || constant.StringVal(v) == "gooze") { //gooze:ignore comparison
			ix.file(lit).fixed[ix.span(lit)] = true
		}
	}
}

// fixDivisorLens fixes the literals of the constant strings that len is
// called on in the divisor of a division or remainder.
func (ix constIndex) fixDivisorLens(node *ast.BinaryExpr) {
	if node.Op == token.QUO || node.Op == token.REM {
		ix.fixLens(node.Y)
	}
}

// fixIndexed fixes the literals of x, a constant string indexed or sliced,
// when one of bounds is constant too: only a constant index may be out of
// a constant string's range at build time.
func (ix constIndex) fixIndexed(x ast.Expr, bounds ...ast.Expr) {
	if slices.ContainsFunc(bounds, func(bound ast.Expr) bool { return bound != nil && ix.isConstant(bound) }) {
		ix.fixConstant(x)
	}
}

// isConstant reports whether e has a constant value.
func (ix constIndex) isConstant(e ast.Expr) bool {
	return ix.info.Types[e].Value != nil
}

// fixConstant fixes the string literals of e when it is a constant string.
func (ix constIndex) fixConstant(e ast.Expr) {
	if ix.isConstant(e) && isString(ix.info.Types[e].Type) {
		ix.fix(e)
	}
}

// fixLens fixes the literals of the constant strings that len is called on
// in e, and in the constants e names.
func (ix constIndex) fixLens(e ast.Expr) {
	if e == nil {
		return
	}

	ast.Inspect(e, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if ix.isLen(node) {
				ix.fixConstant(node.Args[0])
			}
		case *ast.Ident:
			if c, ok := ix.info.Uses[node].(*types.Const); ok {
				ix.fixConstLens(c)
			}
		}

		return true
	})
}

// isLen reports whether call calls the builtin len.
func (ix constIndex) isLen(call *ast.CallExpr) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return false
	}

	builtin, ok := ix.info.Uses[id].(*types.Builtin)

	// Equivalent mutant: no other builtin takes a constant string alone, so
	// == is <= and >=; a call that type-checks has len's one argument.
	return ok && builtin.Name() == "len" //gooze:ignore comparison
}

// fix fixes the string literals of e, and of the constants it names.
func (ix constIndex) fix(e ast.Expr) {
	ast.Inspect(e, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BasicLit:
			// Equivalent mutant: STRING is the last literal kind, and a constant
			// string holds no other literal but a rune's code, which is as fixed.
			if node.Kind == token.STRING { //gooze:ignore comparison
				ix.file(node).fixed[ix.span(node)] = true
			}
		case *ast.Ident:
			if c, ok := ix.info.Uses[node].(*types.Const); ok {
				ix.fixConst(c)
			}
		}

		return true
	})
}

// fixConst fixes the string literals of the declaration of c, once.
func (ix constIndex) fixConst(c *types.Const) {
	if ix.fixed[c] {
		return
	}

	// Equivalent mutant: fixing again is the same; marking the constant only
	// saves the walk.
	ix.fixed[c] = true //gooze:ignore boolean

	if decl, ok := ix.decls[c]; ok {
		ix.fix(decl)
	}
}

// fixConstLens does what fixLens does for the declaration of c, once.
func (ix constIndex) fixConstLens(c *types.Const) {
	if ix.lensFixed[c] {
		return
	}

	// Equivalent mutant: as in fixConst.
	ix.lensFixed[c] = true //gooze:ignore boolean

	if decl, ok := ix.decls[c]; ok {
		ix.fixLens(decl)
	}
}

// addValue records the value of e when it is a named constant: a literal's
// value is read from its text.
func (ix constIndex) addValue(e ast.Expr) {
	if _, literal := ast.Unparen(e).(*ast.BasicLit); !literal && ix.isConstant(e) {
		ix.file(e).constants[ix.span(e)] = ix.info.Types[e].Value
	}
}

// file returns the expressions of the file of n.
func (ix constIndex) file(n ast.Node) fileExprs {
	return fileOf(ix.exprs, ix.fset.Position(n.Pos()).Filename)
}

// span returns the span of n.
func (ix constIndex) span(n ast.Node) domain.Span {
	return domain.Span{Start: ix.fset.Position(n.Pos()).Offset, End: ix.fset.Position(n.End()).Offset}
}

// constDecls returns the value expression of each constant of files: its
// own, or the one it repeats from the spec above it.
func constDecls(files []*ast.File, info *types.Info) map[*types.Const]ast.Expr {
	decls := map[*types.Const]ast.Expr{}

	for _, file := range files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}

			// A constant without a value repeats those of the spec above.
			var last []ast.Expr

			for _, spec := range gen.Specs {
				if values, ok := spec.(*ast.ValueSpec); ok {
					if len(values.Values) > 0 {
						last = values.Values
					}

					addConstDecls(values.Names, last, info, decls)
				}
			}
		}
	}

	return decls
}

// addConstDecls adds the value expression of each constant of names, from
// values.
func addConstDecls(names []*ast.Ident, values []ast.Expr, info *types.Info, decls map[*types.Const]ast.Expr) {
	for i, name := range names {
		// Every name of a constant spec, _ too, defines a constant.
		c, _ := info.Defs[name].(*types.Const)

		// Equivalent mutant: a constant spec that checks has as many values
		// as names, or repeats a spec that does, so < is <= and !=.
		if i < len(values) { //gooze:ignore comparison
			decls[c] = values[i]
		}
	}
}
