package adapter

import (
	"go/ast"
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
}

// addStringConsts adds to exprs the string literals of files that no mutant
// may change: those of a constant indexed or sliced with a constant, which
// may then be out of range, and those of a constant whose len is, or is in a
// constant that is, an array's length or a divisor. It adds the values of
// the named constants that are case values or composite keys, which a
// mutant mustn't duplicate either.
func addStringConsts(fset *token.FileSet, files []*ast.File, info *types.Info, exprs map[string]fileExprs) {
	ix := constIndex{fset: fset, info: info, exprs: exprs, decls: constDecls(files, info)}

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
	case *ast.CaseClause:
		for _, value := range node.List {
			ix.addValue(value)
		}
	case *ast.KeyValueExpr:
		ix.addValue(node.Key)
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
			c, _ := ix.info.Uses[node].(*types.Const)
			if decl, ok := ix.decls[c]; ok {
				ix.fixLens(decl)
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
			c, _ := ix.info.Uses[node].(*types.Const)
			if decl, ok := ix.decls[c]; ok {
				ix.fix(decl)
			}
		}

		return true
	})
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

// constDecls returns the value expression of each constant of files that has
// one written: a constant repeating the one above it has none. Constants
// can't refer to themselves, so following them ends.
func constDecls(files []*ast.File, info *types.Info) map[*types.Const]ast.Expr {
	decls := map[*types.Const]ast.Expr{}

	for _, file := range files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}

			for _, spec := range gen.Specs {
				if values, ok := spec.(*ast.ValueSpec); ok {
					addConstDecls(values, info, decls)
				}
			}
		}
	}

	return decls
}

// addConstDecls adds the value expression of each constant spec declares.
func addConstDecls(spec *ast.ValueSpec, info *types.Info, decls map[*types.Const]ast.Expr) {
	for i, name := range spec.Names {
		if c, ok := info.Defs[name].(*types.Const); ok && i < len(spec.Values) {
			decls[c] = spec.Values[i]
		}
	}
}
