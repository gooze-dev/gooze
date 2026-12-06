package mutagens

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// unlockOf names the unlock of each lock method.
var unlockOf = map[string]string{"Lock": "Unlock", "RLock": "RUnlock"}

// atomicOps names the atomic functions whose plain form is an assignment of
// their second argument to what the first points to, and that assignment's
// operator.
var atomicOps = map[string]string{
	"AddInt32": "+=", "AddInt64": "+=", "AddUint32": "+=", "AddUint64": "+=", "AddUintptr": "+=",
	"StoreInt32": "=", "StoreInt64": "=", "StoreUint32": "=", "StoreUint64": "=", "StoreUintptr": "=", "StorePointer": "=",
}

// GenerateConcurrencyMutations generates the mutants of concurrent code that
// deleting one statement (the statement mutagen) doesn't: a lock and its
// unlock removed together, an atomic add or store made a plain one, and an
// unbuffered channel made buffered.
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
// receiver later in stmts, a mutant without both. A pair whose receiver is
// locked or unlocked again in between, or after a deferred unlock, is left
// alone: without it an unlock of an unlocked mutex would crash the tests. So
// is a pair on a bare variable, as mu in mu.Lock(), which the pair may be the
// only use of; a field, as s.mu, keeps its mutants.
func lockPairs(stmts []ast.Stmt, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	var mutations []m.Mutation

	for i, lock := range stmts {
		receiver, method := lockCall(lock, content, fset)

		// A bare variable may be left unused without its lock and unlock.
		unlockMethod, isLock := unlockOf[method]
		if !isLock || token.IsIdentifier(receiver) {
			continue
		}

		// Equivalent mutant: the lock itself is no unlock, so starting the
		// search at it finds the same unlock.
		for j, unlock := range stmts[i+1:] { //gooze:ignore arithmetic,numbers
			if r, um := lockCall(unlock, content, fset); r != receiver || um != unlockMethod {
				continue
			}

			between := stmts[i+1 : i+1+j]
			if _, deferred := unlock.(*ast.DeferStmt); deferred {
				between = slices.Delete(slices.Clone(stmts[i+1:]), j, j+1)
			}

			if !locksAgain(between, receiver, content, fset) {
				mutations = append(mutations, pairMutation(lock, unlock, fset, content, source))
			}

			break
		}
	}

	return mutations
}

// pairMutation removes the statements lock and unlock together.
func pairMutation(lock, unlock ast.Stmt, fset *token.FileSet, content []byte, source rpt.Source) m.Mutation {
	lockStart, lockEnd := offsets(fset, lock)
	unlockStart, unlockEnd := offsets(fset, unlock)

	// The later statement goes first, so the earlier one's offsets hold.
	return concurrencyMutation(deleteRange(deleteRange(content, unlockStart, unlockEnd), lockStart, lockEnd), source)
}

// locksAgain reports whether stmts lock or unlock receiver, at any depth, or
// wait on a sync.Cond whose lock it may be (receiver is c.L, the call c.Wait).
func locksAgain(stmts []ast.Stmt, receiver string, content []byte, fset *token.FileSet) bool {
	return slices.ContainsFunc(lockReceivers(stmts, content, fset), func(other string) bool {
		return other == receiver || strings.HasPrefix(receiver, other+".")
	})
}

// lockMethods are the methods that lock or unlock a mutex, Wait among them:
// a sync.Cond's Wait unlocks its lock and locks it again.
var lockMethods = map[string]bool{"Lock": true, "Unlock": true, "RLock": true, "RUnlock": true, "Wait": true}

// lockReceivers returns the receivers, as code, of the lock and unlock
// calls in stmts, at any depth.
func lockReceivers(stmts []ast.Stmt, content []byte, fset *token.FileSet) []string {
	var receivers []string

	for _, stmt := range stmts {
		ast.Inspect(stmt, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && lockMethods[sel.Sel.Name] {
					start, end := offsets(fset, sel.X)
					receivers = append(receivers, string(content[start:end]))
				}
			}

			return true
		})
	}

	return receivers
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

// channelBuffer makes make(chan T) buffered, make(chan T, 1). The other way
// round is left out: the numbers mutagen sets a literal size to 0, and
// removing another may leave a variable unused.
func channelBuffer(call *ast.CallExpr, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
	fn, ok := call.Fun.(*ast.Ident)
	if !ok || fn.Name != "make" || len(call.Args) != 1 {
		return nil
	}

	if _, isChan := call.Args[0].(*ast.ChanType); !isChan {
		return nil
	}

	_, typeEnd := offsets(fset, call.Args[0])

	return []m.Mutation{concurrencyMutation(replaceRange(content, typeEnd, typeEnd, ", 1"), source)}
}

// concurrencyMutation returns the concurrency mutation that turns the file
// into mutated.
func concurrencyMutation(mutated []byte, source rpt.Source) m.Mutation {
	mutated = ensureTrailingNewline(mutated)

	return m.Mutation{ID: mutationID(mutated), Source: source, Type: mgen.Concurrency, MutatedCode: mutated}
}
