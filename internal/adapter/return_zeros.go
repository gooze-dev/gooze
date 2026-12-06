package adapter

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"

	"gooze.dev/pkg/gooze/internal/domain"
)

// returnZeros finds the zero value, as code, of each result of the return
// statements of a package's files that the return mutagen may replace: one
// that builds, isn't zero already and isn't another mutagen's.
type returnZeros struct {
	fset    *token.FileSet
	info    *types.Info
	written map[*ast.Ident]bool // the targets of = (see writtenIdents)
	dots    map[dotImport]bool
	reads   map[any]int // reads of local variables and imports (see readKey)
	exprs   map[string]fileExprs
}

// addReturnZeros records the zero values of the results of the return
// statements of files in exprs.
func addReturnZeros(fset *token.FileSet, files []*ast.File, info *types.Info, exprs map[string]fileExprs) {
	z := returnZeros{fset: fset, info: info, written: writtenIdents(files), dots: dotImports(fset, files), exprs: exprs}
	z.reads = z.countReads()

	for _, file := range files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if obj, ok := info.Defs[d.Name].(*types.Func); ok && d.Body != nil {
					z.function(d.Body, obj.Signature(), obj)
				}
			case *ast.GenDecl:
				z.literals(d)
			}
		}
	}
}

// literals records the results of the return statements of the function
// literals of a package-level declaration, as var handler = func() error.
func (z returnZeros) literals(decl *ast.GenDecl) {
	ast.Inspect(decl, func(n ast.Node) bool {
		lit, ok := n.(*ast.FuncLit)
		if !ok {
			return true
		}

		if sig, ok := z.info.Types[lit].Type.(*types.Signature); ok {
			z.function(lit.Body, sig, nil)
		}

		// Equivalent mutant: function records the literals inside, and
		// recording them again changes nothing.
		return false //gooze:ignore boolean
	})
}

// function records the results of the return statements of body, a function
// of signature sig, and of the function literals in it. self is the function
// declared, whose recursive calls the loop mutagen replaces already.
func (z returnZeros) function(body *ast.BlockStmt, sig *types.Signature, self types.Object) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncLit:
			if litSig, ok := z.info.Types[node].Type.(*types.Signature); ok {
				z.function(node.Body, litSig, nil)
			}

			return false
		case *ast.ReturnStmt:
			z.results(node, sig, self)
		}

		return true
	})
}

// results records the zero values of the results of ret.
func (z returnZeros) results(ret *ast.ReturnStmt, sig *types.Signature, self types.Object) {
	// Equivalent mutant: a return never has more results than its function.
	if len(ret.Results) != sig.Results().Len() { //gooze:ignore comparison
		return // a bare return, or a call returning several results
	}

	for i, result := range ret.Results {
		zero := zeroOf(sig.Results().At(i).Type())
		if zero == "" || z.zeroAlready(result) || z.otherMutagens(result, self) || z.holdsLastRead(result) {
			continue
		}

		start, end := z.fset.Position(result.Pos()), z.fset.Position(result.End())
		fileOf(z.exprs, start.Filename).zeros[domain.Span{Start: start.Offset, End: end.Offset}] = zero
	}
}

// zeroAlready reports whether expr is a zero value: nil, a conversion of nil,
// or a constant 0, "" or false.
func (z returnZeros) zeroAlready(expr ast.Expr) bool {
	tv := z.info.Types[expr]
	if tv.IsNil() {
		return true
	}

	// Equivalent mutant: a conversion has exactly one argument.
	if call, ok := expr.(*ast.CallExpr); ok && z.info.Types[call.Fun].IsType() && len(call.Args) == 1 { //gooze:ignore comparison
		return z.zeroAlready(call.Args[0])
	}

	if tv.Value == nil {
		return false
	}

	switch tv.Value.Kind() {
	case constant.String:
		return constant.StringVal(tv.Value) == ""
	case constant.Bool:
		return !constant.BoolVal(tv.Value)
	case constant.Int, constant.Float, constant.Complex:
		return constant.Sign(tv.Value) == 0
	default:
		// Equivalent mutant: only an unknown constant gets here, and its
		// expression has no type to take a zero of.
		return false //gooze:ignore boolean
	}
}

// otherMutagens reports whether another mutagen changes expr the same way: a
// numeric literal (numbers), true or false (boolean), a recursive call
// (loop).
func (z returnZeros) otherMutagens(expr ast.Expr, self types.Object) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		// Equivalent mutant: STRING is the last literal kind, so != is <.
		return e.Kind != token.STRING //gooze:ignore comparison
	case *ast.Ident:
		return z.info.Uses[e] == types.Universe.Lookup("true") || z.info.Uses[e] == types.Universe.Lookup("false")
	case *ast.CallExpr:
		id, ok := e.Fun.(*ast.Ident)
		return ok && self != nil && z.info.Uses[id] == self && loopMutates(self)
	default:
		return false
	}
}

// loopMutates reports whether the loop mutagen replaces the recursive calls
// of fn, a function called by name, so not a method, with a result: when it
// returns a predeclared number.
func loopMutates(fn types.Object) bool {
	basic, ok := fn.Type().(*types.Signature).Results().At(0).Type().(*types.Basic)

	return ok && has(basic, types.IsNumeric)
}

// zeroOf returns the zero value, as code, of a result of type t: nil for an
// interface, pointer, slice, map, channel or func, 0, "" or false for a
// number, string or bool; "" for a type without a zero literal, such as a
// struct, an array or a type parameter.
func zeroOf(t types.Type) string {
	if _, ok := types.Unalias(t).(*types.TypeParam); ok {
		return ""
	}

	switch u := t.Underlying().(type) {
	case *types.Basic:
		return basicZero(u)
	case *types.Pointer, *types.Slice, *types.Map, *types.Chan, *types.Signature, *types.Interface:
		return "nil"
	default:
		return ""
	}
}

// basicZero is zeroOf for a basic type.
func basicZero(t *types.Basic) string {
	switch {
	case has(t, types.IsString):
		return strconv.Quote("")
	case has(t, types.IsBoolean):
		return "false"
	case has(t, types.IsNumeric):
		return "0"
	default:
		return unsafeZero(t)
	}
}

// unsafeZero returns nil for unsafe.Pointer, "" for any other basic type.
func unsafeZero(t *types.Basic) string {
	switch t.Kind() {
	case types.UnsafePointer:
		return "nil"
	default:
		return ""
	}
}

// has reports whether t has the property info.
func has(t *types.Basic, info types.BasicInfo) bool {
	// Equivalent mutant: a bit mask is never negative, so != 0 is > 0.
	return t.Info()&info != 0 //gooze:ignore comparison
}

// dotImport names a package that a file imports with ".": its uses are of the
// package's objects, never of its name, but they keep the import used.
type dotImport struct {
	file, path string
}

// readKey returns what a use of obj by id reads, for counting the reads the
// compiler needs: a local variable, an import's name, or a dot import of id's
// file; nil for anything else.
func readKey(fset *token.FileSet, id *ast.Ident, obj types.Object, dots map[dotImport]bool) any {
	switch o := obj.(type) {
	case *types.PkgName:
		return o
	case *types.Var:
		if o.Kind() == types.LocalVar {
			return o
		}
	}

	// Only a package-level name uses a dot import, not a method or field.
	if obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return nil
	}

	key := dotImport{file: fset.Position(id.Pos()).Filename, path: obj.Pkg().Path()}
	if dots[key] {
		return key
	}

	return nil
}

// countReads counts the reads of each local variable, import name and dot
// import of the package (see readKey). The targets of = and of a range with
// = aren't reads, while x += y and x++ read x.
func (z returnZeros) countReads() map[any]int {
	reads := map[any]int{}

	for id, obj := range z.info.Uses {
		if key := readKey(z.fset, id, obj, z.dots); key != nil && !z.written[id] {
			reads[key]++
		}
	}

	return reads
}

// dotImports returns the packages each of files imports with ".".
func dotImports(fset *token.FileSet, files []*ast.File) map[dotImport]bool {
	dots := map[dotImport]bool{}

	for _, file := range files {
		for _, spec := range file.Imports {
			// Equivalent mutant: an alias import's uses also read its name,
			// so taking it for a dot import only skips what is skipped anyway.
			if spec.Name == nil || spec.Name.Name != "." { //gooze:ignore comparison
				continue
			}

			if path, err := strconv.Unquote(spec.Path.Value); err == nil {
				dots[dotImport{file: fset.Position(file.Pos()).Filename, path: path}] = true
			}
		}
	}

	return dots
}

// writtenIdents returns the identifiers that files assign to with = or :=,
// in an assignment or a range.
func writtenIdents(files []*ast.File) map[*ast.Ident]bool {
	written := map[*ast.Ident]bool{}
	write := func(exprs ...ast.Expr) {
		for _, expr := range exprs {
			if id, ok := expr.(*ast.Ident); ok {
				written[id] = true
			}
		}
	}

	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch stmt := n.(type) {
			case *ast.AssignStmt:
				switch stmt.Tok { //nolint:exhaustive // the other tokens read their target
				// := redeclaring a name doesn't read it either.
				case token.ASSIGN, token.DEFINE:
					write(stmt.Lhs...)
				}
			case *ast.RangeStmt:
				// Equivalent mutant: a range's other tokens, := and none,
				// define or have no key, which no use counts.
				if stmt.Tok == token.ASSIGN { //gooze:ignore comparison
					write(stmt.Key, stmt.Value)
				}
			}

			return true
		})
	}

	return written
}

// holdsLastRead reports whether expr holds every read of a local variable,
// import name or dot import, so the package wouldn't build without expr.
func (z returnZeros) holdsLastRead(expr ast.Expr) bool {
	inExpr := map[any]int{}

	ast.Inspect(expr, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && !z.written[id] {
			if key := readKey(z.fset, id, z.info.Uses[id], z.dots); key != nil {
				inExpr[key]++
			}
		}

		return true
	})

	for key, count := range inExpr {
		// Equivalent mutant: expr's reads are among all of them, so == is >=.
		if count == z.reads[key] { //gooze:ignore comparison
			return true
		}
	}

	return false
}
