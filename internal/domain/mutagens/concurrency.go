package mutagens

import (
	"go/ast"
	"go/token"
	"strings"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// unlockOf names the unlock of each lock method.
var unlockOf = map[string]string{"Lock": "Unlock", "RLock": "RUnlock"}

// writeLocks are the read locks a mutant makes write locks.
var writeLocks = map[string]bool{"RLock": true}

// atomicOps names the atomic functions whose plain form is an assignment of
// their second argument to what the first points to, and that assignment's
// operator.
var atomicOps = map[string]string{
	"AddInt32": "+=", "AddInt64": "+=", "AddUint32": "+=", "AddUint64": "+=", "AddUintptr": "+=",
	"StoreInt32": "=", "StoreInt64": "=", "StoreUint32": "=", "StoreUint64": "=", "StoreUintptr": "=", "StorePointer": "=",
}

// GenerateConcurrencyMutations generates the mutants of concurrent code that
// deleting one statement (the statement mutagen) doesn't: a lock and its
// unlock removed together, a read lock made a write lock, an atomic add or
// store made a plain one, and a channel made buffered or unbuffered.
func GenerateConcurrencyMutations(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	switch node := n.(type) {
	case *ast.BlockStmt:
		return lockPairs(node.List, fset, content, source)
	case *ast.CaseClause:
		return lockPairs(node.Body, fset, content, source)
	case *ast.CommClause:
		return lockPairs(node.Body, fset, content, source)
	case *ast.ExprStmt:
		return atomicToPlain(node, fset, content, source)
	case *ast.CallExpr:
		return channelBuffer(node, fset, content, source)
	}

	return nil
}

// offsets returns the [start, end) offsets of n, a node of the file content
// is: its positions are always in the file.
func offsets(fset *token.FileSet, n ast.Node) (start, end int) {
	start, _ = offsetForPos(fset, n.Pos())
	end, _ = offsetForPos(fset, n.End())

	return start, end
}

// lockCall returns the receiver, as code, and the method of a statement that
// calls a method without arguments, or defers such a call; "" and "" for any
// other statement.
func lockCall(stmt ast.Stmt, content []byte, fset *token.FileSet) (receiver, method string) {
	var call *ast.CallExpr

	switch s := stmt.(type) {
	case *ast.ExprStmt:
		call, _ = s.X.(*ast.CallExpr)
	case *ast.DeferStmt:
		call = s.Call
	}

	if call == nil || len(call.Args) != 0 {
		return "", ""
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}

	start, end := offsets(fset, sel.X)

	return string(content[start:end]), sel.Sel.Name
}

// lockPairs returns, for each lock of stmts with an unlock of the same
// receiver later in stmts, a mutant without both, and for a read lock one
// with a write lock and unlock instead.
func lockPairs(stmts []ast.Stmt, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	var mutations []m.Mutation

	for i, lock := range stmts {
		receiver, method := lockCall(lock, content, fset)

		unlockMethod, isLock := unlockOf[method]
		if !isLock {
			continue
		}

		// Equivalent mutant: the lock itself is no unlock, so starting the
		// search at it finds the same unlock.
		for _, unlock := range stmts[i+1:] { //gooze:ignore arithmetic,numbers
			if r, um := lockCall(unlock, content, fset); r == receiver && um == unlockMethod {
				mutations = append(mutations, pairMutations(lock, unlock, method, fset, content, source)...)

				break
			}
		}
	}

	return mutations
}

// pairMutations removes the statements lock and unlock together, and makes a
// read lock pair a write lock pair.
func pairMutations(lock, unlock ast.Stmt, method string, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	lockStart, lockEnd := offsets(fset, lock)
	unlockStart, unlockEnd := offsets(fset, unlock)

	// The later statement goes first, so the earlier one's offsets hold.
	removed := deleteRange(deleteRange(content, unlockStart, unlockEnd), lockStart, lockEnd)
	mutations := []m.Mutation{concurrencyMutation(removed, source)}

	if writeLocks[method] {
		unlockText := strings.Replace(string(content[unlockStart:unlockEnd]), "RUnlock", "Unlock", 1)
		lockText := strings.Replace(string(content[lockStart:lockEnd]), "RLock", "Lock", 1)
		written := replaceRange(replaceRange(content, unlockStart, unlockEnd, unlockText), lockStart, lockEnd, lockText)
		mutations = append(mutations, concurrencyMutation(written, source))
	}

	return mutations
}

// atomicToPlain makes atomic.AddX(&v, d) the plain v += d and
// atomic.StoreX(&v, x) the plain v = x.
func atomicToPlain(stmt *ast.ExprStmt, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	target, value, op, ok := atomicCall(stmt)
	if !ok {
		return nil
	}

	text := func(n ast.Node) string {
		start, end := offsets(fset, n)

		return string(content[start:end])
	}

	start, end := offsets(fset, stmt)
	plain := text(target) + " " + op + " " + text(value)

	return []m.Mutation{concurrencyMutation(replaceRange(content, start, end, plain), source)}
}

// atomicCall returns what an atomic add or store statement, as
// atomic.AddInt64(&v, d), writes, the value, and the plain operator.
func atomicCall(stmt *ast.ExprStmt) (target, value ast.Expr, op string, ok bool) {
	call, isCall := stmt.X.(*ast.CallExpr)
	if !isCall || len(call.Args) != 2 {
		return nil, nil, "", false
	}

	sel, isSel := call.Fun.(*ast.SelectorExpr)
	if !isSel {
		return nil, nil, "", false
	}

	pkg, isIdent := sel.X.(*ast.Ident)
	op, known := atomicOps[sel.Sel.Name]

	if !isIdent || pkg.Name != "atomic" || !known {
		return nil, nil, "", false
	}

	addr, isUnary := call.Args[0].(*ast.UnaryExpr)
	if !isUnary || addr.Op != token.AND {
		return nil, nil, "", false
	}

	return addr.X, call.Args[1], op, true
}

// channelBuffer makes make(chan T) buffered, make(chan T, 1), and a buffered
// make(chan T, n) unbuffered.
func channelBuffer(call *ast.CallExpr, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	fn, ok := call.Fun.(*ast.Ident)
	if !ok || fn.Name != "make" || len(call.Args) == 0 {
		return nil
	}

	if _, isChan := call.Args[0].(*ast.ChanType); !isChan {
		return nil
	}

	_, typeEnd := offsets(fset, call.Args[0])

	switch len(call.Args) {
	case 1:
		return []m.Mutation{concurrencyMutation(replaceRange(content, typeEnd, typeEnd, ", 1"), source)}
	default:
		// Equivalent mutant: no numeric literal sorts before "0".
		if lit, isLit := call.Args[1].(*ast.BasicLit); isLit && lit.Value == "0" { //gooze:ignore comparison
			return nil
		}

		_, sizeEnd := offsets(fset, call.Args[1])

		return []m.Mutation{concurrencyMutation(deleteRange(content, typeEnd, sizeEnd), source)}
	}
}

// concurrencyMutation returns the concurrency mutation that turns the file
// into mutated.
func concurrencyMutation(mutated []byte, source rpt.Source) m.Mutation {
	mutated = ensureTrailingNewline(mutated)

	return m.Mutation{ID: mutationID(mutated), Source: source, Type: mgen.Concurrency, MutatedCode: mutated}
}
