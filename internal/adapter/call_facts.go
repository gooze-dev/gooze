package adapter

import (
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"gooze.dev/pkg/gooze/internal/domain"
)

// addCallFacts records, for each call of files, the mutants of the call
// mutagen that build (see domain.CallFact): two arguments of the same type
// swapped, an argument made its zero value, and the result of a call
// assigned with = made its zero value.
func addCallFacts(fset *token.FileSet, files []*ast.File, info *types.Info, exprs map[string]fileExprs) {
	z := returnZeros{fset: fset, info: info, written: writtenIdents(files), dots: dotImports(fset, files), exprs: exprs}
	z.reads = z.countReads()

	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				z.addCall(node)
			case *ast.AssignStmt:
				z.addResult(node)
			}

			return true
		})
	}
}

// callSignature returns the signature of the function call calls, or nil
// for a conversion or a call of a builtin.
func (z returnZeros) callSignature(call *ast.CallExpr) *types.Signature {
	tv := z.info.Types[call.Fun]
	if tv.IsType() || tv.IsBuiltin() || tv.Type == nil {
		return nil
	}

	sig, _ := tv.Type.Underlying().(*types.Signature)

	return sig
}

// paramType returns the type of the parameter that argument i of a call of
// sig is passed to.
func paramType(sig *types.Signature, i int) types.Type {
	params := sig.Params()
	if sig.Variadic() && i >= params.Len()-1 {
		slice, _ := params.At(params.Len() - 1).Type().(*types.Slice)
		return slice.Elem()
	}

	return params.At(i).Type()
}

// addCall records the swap and the zero argument of call, if any.
func (z returnZeros) addCall(call *ast.CallExpr) {
	sig := z.callSignature(call)
	// A spread variadic argument, f(xs...), is passed as is, and a call's
	// several results, f(g()), as several arguments.
	if sig == nil || call.Ellipsis.IsValid() || z.passesResults(call) || !fits(sig, len(call.Args)) {
		return
	}

	fact := domain.CallFact{}
	if !symmetric[calleeName(call)] {
		fact.Swap, fact.HasSwap = z.swap(call, sig, z.genericSignature(call))
	}

	// A zero value may leave a generic function's type arguments to infer.
	if !z.generic(call) {
		fact.Zero, fact.ZeroCode = z.zeroArg(call, sig)
	}

	if fact.HasSwap || fact.ZeroCode != "" {
		z.record(call, func(f *domain.CallFact) {
			f.Swap, f.HasSwap, f.Zero, f.ZeroCode = fact.Swap, fact.HasSwap, fact.Zero, fact.ZeroCode
		})
	}
}

// swap returns the first two arguments of call that can trade places: their
// types and their parameters' types are identical, in generic, the
// uninstantiated signature of a generic function too, so the swap infers the
// same type arguments, and their code differs.
func (z returnZeros) swap(call *ast.CallExpr, sig, generic *types.Signature) ([2]domain.Span, bool) {
	sameParams := func(i, j int) bool {
		return types.Identical(paramType(sig, i), paramType(sig, j)) && (generic == nil || types.Identical(paramType(generic, i), paramType(generic, j)))
	}

	for i, a := range call.Args {
		// Equivalent mutant: an argument and itself have the same code, so
		// starting at i, or before it, finds the same first pair.
		for j := i + 1; j < len(call.Args); j++ { //gooze:ignore arithmetic,numbers,comparison
			b := call.Args[j]
			if !sameParams(i, j) || !types.Identical(z.info.TypeOf(a), z.info.TypeOf(b)) {
				continue
			}

			if z.code(a) != z.code(b) {
				return [2]domain.Span{z.span(a), z.span(b)}, true
			}
		}
	}

	return [2]domain.Span{}, false
}

// code returns expr as gofmt prints it.
func (z returnZeros) code(expr ast.Expr) string {
	var out strings.Builder

	_ = printer.Fprint(&out, z.fset, expr)

	return out.String()
}

// zeroArg returns the first argument of call that can be its parameter's
// zero value: one that isn't zero already, passed on (see passedOn), a
// literal (numbers, boolean and strings change those), or the last read of a
// variable or import.
func (z returnZeros) zeroArg(call *ast.CallExpr, sig *types.Signature) (domain.Span, string) {
	for i, arg := range call.Args {
		param := paramType(sig, i)

		zero := zeroOf(param)
		// Equivalent mutant: no zero sorts before "", so == is <=.
		if zero == "" || passedOn(param) || z.zeroAlready(arg) || z.otherMutagens(arg, nil) || isLiteral(arg) || z.holdsLastRead(arg) { //gooze:ignore comparison
			continue
		}

		return z.span(arg), zero
	}

	return domain.Span{}, ""
}

// addResult records the zero value of a call's single result that an
// assignment with = gives a variable, unless the call holds the last read of
// a variable or import. With several values, each pairs a variable with a
// value; with fewer values, the one is a call with several results.
func (z returnZeros) addResult(assign *ast.AssignStmt) {
	if assign.Tok != token.ASSIGN {
		return
	}

	for i, rhs := range assign.Rhs {
		call, ok := rhs.(*ast.CallExpr)
		if !ok {
			continue
		}

		sig := z.callSignature(call)
		// Equivalent mutant: a value assigned to one variable is one result.
		if sig == nil || sig.Results().Len() != 1 || z.holdsLastRead(call) { //gooze:ignore comparison
			continue
		}

		// _ = f() has no type to take a zero of, and nothing reads the result.
		lhs := z.info.TypeOf(assign.Lhs[i])
		if lhs == nil {
			continue
		}

		if zero := zeroOf(lhs); zero != "" {
			z.record(call, func(f *domain.CallFact) { f.Result = zero })
		}
	}
}

// record updates the fact of call with set.
func (z returnZeros) record(call *ast.CallExpr, set func(*domain.CallFact)) {
	start := z.fset.Position(call.Pos())
	calls := fileOf(z.exprs, start.Filename).calls
	span := z.span(call)

	fact := calls[span]
	set(&fact)
	calls[span] = fact
}

// span returns the offsets of expr in its file.
func (z returnZeros) span(expr ast.Node) domain.Span {
	return domain.Span{Start: z.fset.Position(expr.Pos()).Offset, End: z.fset.Position(expr.End()).Offset}
}

// passedOn reports whether t is a type a call passes on rather than
// computes: a context.Context, whose zero is no context, or an io.Writer or
// io.Reader, whose nil only panics, as any test reaching it notices.
func passedOn(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}

	return passedOnTypes[named.Obj().Pkg().Path()+"."+named.Obj().Name()]
}

// passedOnTypes are the types of passedOn.
var passedOnTypes = map[string]bool{"context.Context": true, "io.Writer": true, "io.Reader": true}

// isLiteral reports whether expr is a basic literal, as "text" or 'r'.
func isLiteral(expr ast.Expr) bool {
	_, ok := expr.(*ast.BasicLit)

	return ok
}

// fits reports whether a call with n arguments fits sig: a call that doesn't
// fails to type-check, and has no mutants.
func fits(sig *types.Signature, n int) bool {
	if sig.Variadic() {
		return n >= sig.Params().Len()-1
	}

	return n == sig.Params().Len()
}

// symmetric are the functions whose arguments swapped give the same result:
// a swap of them is an equivalent mutant.
var symmetric = map[string]bool{"Swap": true, "Max": true, "Min": true, "Equal": true, "EqualFold": true, "DeepEqual": true, "Hypot": true}

// calleeName returns the name of the function call calls, f or x.f, or "".
func calleeName(call *ast.CallExpr) string {
	switch fn := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	default:
		return ""
	}
}

// genericSignature returns the uninstantiated signature of the generic
// function call calls, or nil for any other call.
func (z returnZeros) genericSignature(call *ast.CallExpr) *types.Signature {
	fn, ok := z.info.Uses[calleeIdent(call.Fun)].(*types.Func)
	// Equivalent mutant: a count is never negative, so == 0 is <= 0.
	if !ok || fn.Origin().Signature().TypeParams().Len() == 0 { //gooze:ignore comparison
		return nil
	}

	return fn.Origin().Signature()
}

// passesResults reports whether an argument of call is a call with several
// results, passed as several arguments.
func (z returnZeros) passesResults(call *ast.CallExpr) bool {
	return slices.ContainsFunc(call.Args, func(arg ast.Expr) bool {
		_, tuple := z.info.TypeOf(arg).(*types.Tuple)
		return tuple
	})
}

// generic reports whether call calls a generic function, whose type
// arguments may be inferred from the arguments.
func (z returnZeros) generic(call *ast.CallExpr) bool {
	var id *ast.Ident

	switch fn := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = fn
	case *ast.SelectorExpr:
		id = fn.Sel
	case *ast.IndexExpr, *ast.IndexListExpr:
		return true
	}

	_, instance := z.info.Instances[id]

	return instance
}

// calleeIdent returns the identifier that names the function fun calls: f,
// x.f, and either with type arguments, as lib.F[int]; or nil.
func calleeIdent(fun ast.Expr) *ast.Ident {
	switch fn := ast.Unparen(fun).(type) {
	case *ast.Ident:
		return fn
	case *ast.SelectorExpr:
		return fn.Sel
	case *ast.IndexExpr:
		return calleeIdent(fn.X)
	case *ast.IndexListExpr:
		return calleeIdent(fn.X)
	default:
		return nil
	}
}
