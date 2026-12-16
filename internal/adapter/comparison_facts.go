package adapter

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"gooze.dev/pkg/gooze/internal/domain"
)

// Standard-library names used in the non-negative allowlists below.
const (
	pkgBytes   = "bytes"
	pkgFlag    = "flag"
	pkgStrings = "strings"

	typeBuffer  = pkgBytes + ".Buffer"
	typeFlagSet = pkgFlag + ".FlagSet"

	methodLen = "Len"
	methodCap = "Cap"
)

// nonNegativeFuncs are the standard-library functions, by import path and
// name, that never return a negative number.
var nonNegativeFuncs = map[[2]string]bool{
	{pkgStrings, "Count"}:                 true,
	{pkgBytes, "Count"}:                   true,
	{"unicode/utf8", "RuneCount"}:         true,
	{"unicode/utf8", "RuneCountInString"}: true,
	{pkgFlag, "NArg"}:                     true,
	{pkgFlag, "NFlag"}:                    true,
	{"runtime", "NumGoroutine"}:           true,
	{"runtime", "NumCPU"}:                 true,
}

// nonNegativeMethods are the standard-library methods, by receiver type and
// name, that never return a negative number.
var nonNegativeMethods = map[[2]string]bool{
	{pkgStrings + ".Builder", methodLen}: true,
	{pkgStrings + ".Builder", methodCap}: true,
	{pkgStrings + ".Reader", methodLen}:  true,
	{typeBuffer, methodLen}:              true,
	{typeBuffer, methodCap}:              true,
	{pkgBytes + ".Reader", methodLen}:    true,
	{typeFlagSet, "NArg"}:                true,
	{typeFlagSet, "NFlag"}:               true,
}

// unsignedKinds are the predeclared unsigned integer basic kinds.
var unsignedKinds = []types.BasicKind{
	types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uint64, types.Uintptr,
}

// mathBounds maps each predeclared integer type name to its math.Min* and
// math.Max* constant names.
var mathBounds = map[string][2]string{
	"int":    {"MinInt", "MaxInt"},
	"int8":   {"MinInt8", "MaxInt8"},
	"int16":  {"MinInt16", "MaxInt16"},
	"int32":  {"MinInt32", "MaxInt32"},
	"int64":  {"MinInt64", "MaxInt64"},
	"uint":   {"", "MaxUint"},
	"uint8":  {"", "MaxUint8"},
	"uint16": {"", "MaxUint16"},
	"uint32": {"", "MaxUint32"},
	"uint64": {"", "MaxUint64"},
}

// addComparisonFacts records what go/types proves about expressions in files
// for the comparison mutagen: unsigned integers, shadowed len/cap calls,
// non-negative standard-library calls, and math.Min*/Max* type bounds.
func addComparisonFacts(fset *token.FileSet, files []*ast.File, info *types.Info, exprs map[string]fileExprs) {
	for expr, tv := range info.Types {
		if basic, ok := tv.Type.Underlying().(*types.Basic); ok && slices.Contains(unsignedKinds, basic.Kind()) {
			pos, span := nodeSpan(fset, expr)
			fileOf(exprs, pos).comparison.NonNegative[span] = true
		}
	}

	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				recordCallFact(fset, node, info, exprs)
			case *ast.BinaryExpr:
				switch kind := typeBoundKind(node, info); kind {
				case domain.BoundLess, domain.BoundGreater:
					pos, span := nodeSpan(fset, node)
					fileOf(exprs, pos).comparison.TypeBounds[span] = kind
				default:
				}
			}

			return true
		})
	}
}

func nodeSpan(fset *token.FileSet, n ast.Node) (string, domain.Span) {
	start, end := fset.Position(n.Pos()), fset.Position(n.End())

	return start.Filename, domain.Span{Start: start.Offset, End: end.Offset}
}

func recordCallFact(fset *token.FileSet, call *ast.CallExpr, info *types.Info, exprs map[string]fileExprs) {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		switch fun.Name {
		case "len", "cap":
			if _, builtin := info.Uses[fun].(*types.Builtin); !builtin {
				pos, span := nodeSpan(fset, call)
				fileOf(exprs, pos).comparison.ShadowedLenCap[span] = true
			}
		}
	case *ast.SelectorExpr:
		if isNonNegativeStdlibCall(fun, info) {
			pos, span := nodeSpan(fset, call)
			fileOf(exprs, pos).comparison.NonNegative[span] = true
		}
	}
}

func isNonNegativeStdlibCall(sel *ast.SelectorExpr, info *types.Info) bool {
	fn, ok := info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil {
		return false
	}

	sig := fn.Signature()
	if sig.Recv() == nil {
		return nonNegativeFuncs[[2]string{fn.Pkg().Path(), fn.Name()}]
	}

	recv := sig.Recv().Type()
	if ptr, ok := recv.(*types.Pointer); ok {
		recv = ptr.Elem()
	}

	named, ok := recv.(*types.Named)
	if !ok {
		return false
	}

	return nonNegativeMethods[[2]string{named.Obj().Pkg().Path() + "." + named.Obj().Name(), fn.Name()}]
}

func typeBoundKind(bin *ast.BinaryExpr, info *types.Info) domain.BoundKind {
	switch {
	case isMathBound(bin.Y, bin.X, 0, info), isMathBound(bin.X, bin.Y, 1, info):
		return domain.BoundLess
	case isMathBound(bin.X, bin.Y, 0, info), isMathBound(bin.Y, bin.X, 1, info):
		return domain.BoundGreater
	default:
		return domain.BoundNone
	}
}

func isMathBound(bound, other ast.Expr, side int, info *types.Info) bool {
	sel, ok := bound.(*ast.SelectorExpr)
	if !ok {
		return false
	}

	c, ok := info.Uses[sel.Sel].(*types.Const)
	if !ok {
		return false
	}

	switch c.Pkg().Path() {
	case "math":
	default:
		return false
	}

	basic, ok := info.Types[other].Type.(*types.Basic)
	if !ok {
		return false
	}

	return mathBounds[basic.Name()][side] == c.Name()
}
