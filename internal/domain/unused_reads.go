package domain

import (
	"go/ast"
	"go/scanner"
	"go/token"
	"slices"
	"sort"
	"unicode/utf8"
)

// readIndex holds, by offset, the reads of a file's local variables and
// labels, and the uses of its imports' names, for telling whether a mutant
// that removes code removes the last of one: the file wouldn't build then.
type readIndex struct {
	// reads are the offsets of the reads of each local variable or label,
	// and of the uses of each import in x.f.
	reads map[readKey][]int
	// all are every read of reads, sorted by offset.
	all []readAt
}

// readKey names what is read: a local variable or label by its name and the
// offset of its declaration, or an import by its name, with decl -1.
type readKey struct {
	name string
	decl int
}

// readAt is a read of key at offset.
type readAt struct {
	offset int
	key    readKey
}

// newReadIndex indexes the reads of file's local variables and labels in its
// functions, and the uses of its imports anywhere in it.
func newReadIndex(file *ast.File, fset *token.FileSet, imports map[string]bool) readIndex {
	ix := readIndex{reads: map[readKey][]int{}}
	offset := func(pos token.Pos) int { return fset.Position(pos).Offset }
	written := writtenIdents(file)

	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			// An unused import "C" builds: cgo doesn't check it.
			if id, ok := sel.X.(*ast.Ident); ok && id.Obj == nil && imports[id.Name] && id.Name != "C" {
				// Equivalent mutant: no change starts at an offset of 1 or below.
				ix.add(readKey{name: id.Name, decl: -1}, offset(id.Pos())) //gooze:ignore numbers,unary
			}
		}

		return true
	})

	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			ix.addReads(fn.Body, offset, written)
		}
	}

	slices.SortFunc(ix.all, func(a, b readAt) int { return a.offset - b.offset })

	return ix
}

// add records a read of key at offset.
func (ix *readIndex) add(key readKey, offset int) {
	ix.reads[key] = append(ix.reads[key], offset)
	ix.all = append(ix.all, readAt{offset: offset, key: key})
}

// addReads indexes the reads in body, a function's, of the variables and
// labels it declares.
func (ix *readIndex) addReads(body *ast.BlockStmt, offset func(token.Pos) int, written map[*ast.Ident]bool) {
	ast.Inspect(body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && !written[id] {
			if decl, ok := localDecl(id, body); ok {
				ix.add(readKey{name: id.Name, decl: offset(decl.Pos())}, offset(id.Pos()))
			}
		}

		return true
	})
}

// localDecl returns the declaration of the variable or label id names when
// body declares it.
func localDecl(id *ast.Ident, body *ast.BlockStmt) (ast.Node, bool) {
	// Equivalent mutant: Lbl is the last kind, and a function's objects are
	// never declared in a body, so != is < for either.
	if id.Obj == nil || id.Obj.Kind != ast.Var && id.Obj.Kind != ast.Lbl { //gooze:ignore comparison
		return nil, false
	}

	// A closure's parameters and results may go unused.
	if _, ok := id.Obj.Decl.(*ast.Field); ok {
		return nil, false
	}

	decl, ok := id.Obj.Decl.(ast.Node)

	// Equivalent mutant: a declaration is never at a brace of the body, so
	// >= is > and <= is <.
	return decl, ok && decl.Pos() >= body.Pos() && decl.End() <= body.End() //gooze:ignore comparison
}

// writtenIdents returns the identifiers of file that are assigned or
// declared, not read: the targets of = and :=, the names of a var, of a
// parameter or result, and of a label.
func writtenIdents(file *ast.File) map[*ast.Ident]bool {
	written := map[*ast.Ident]bool{}
	write := func(exprs ...ast.Expr) {
		for _, expr := range exprs {
			if id, ok := expr.(*ast.Ident); ok {
				written[id] = true
			}
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			// Equivalent mutant: an assignment's token is =, := or an op-assign,
			// and op-assigns sort ahead of = in go/token, so == is >= here.
			if node.Tok == token.ASSIGN || node.Tok == token.DEFINE { //gooze:ignore comparison
				write(node.Lhs...)
			}
		case *ast.RangeStmt:
			write(node.Key, node.Value)
		case *ast.ValueSpec:
			write(identExprs(node.Names)...)
		case *ast.Field:
			write(identExprs(node.Names)...)
		case *ast.LabeledStmt:
			written[node.Label] = true
		}

		return true
	})

	return written
}

// removesLastRead reports whether mutated, a change of content in the code
// from start to end, removes every read of a variable or label declared
// outside that code, or every use of an import, naming it nowhere in what it
// puts instead.
func (ix readIndex) removesLastRead(start, end int, content, mutated []byte) bool {
	from, to, replaced, ok := changedSpan(content, mutated)
	if !ok {
		return false
	}

	// The change may reach past the code, as a removed line's indent does,
	// and the bytes it differs in may start or end inside it.
	start, end = min(start, from), max(end, to)
	replaced = end + replaced - to
	start, end, replaced = wholeIdentifiers(content, start, end, replaced)
	names := identifiers(mutated[start:replaced])
	inside := func(offset int) bool { return offset >= start && offset < end }

	first := sort.Search(len(ix.all), func(i int) bool { return ix.all[i].offset >= start })
	for _, read := range ix.all[first:] {
		// Equivalent mutant: a read at or past end is outside, so the key it
		// reads is never all inside; >= only saves the rest of the loop.
		if read.offset >= end { //gooze:ignore comparison
			break
		}

		key := read.key
		if !inside(key.decl) && allInside(ix.reads[key], inside) && !names[key.name] {
			return true
		}
	}

	return false
}

// changedSpan returns where mutated differs from content: from start to end
// in content, and to mutatedEnd in mutated; false when they're the same.
func changedSpan(content, mutated []byte) (start, end, mutatedEnd int, ok bool) {
	start = firstDifference(content, mutated)
	if start < 0 {
		return 0, 0, 0, false
	}

	end, mutatedEnd = len(content), len(mutated)
	// Equivalent mutant: end and mutatedEnd start at or past start, so > is
	// != for them.
	for end > start && mutatedEnd > start && content[end-1] == mutated[mutatedEnd-1] { //gooze:ignore comparison
		end--
		mutatedEnd--
	}

	return start, end, mutatedEnd, true
}

// wholeIdentifiers widens the change of content from start to end, which
// mutated replaces up to replaced, to the identifiers it cuts at its ends:
// the same in both, as the change aligns where they're alike.
func wholeIdentifiers(content []byte, start, end, replaced int) (int, int, int) {
	// Equivalent mutant: start never passes len(content), so < is !=.
	if start < len(content) && identByte(content[start]) { //gooze:ignore comparison
		// Equivalent mutant: start is never below 0, so > is !=.
		for start > 0 && identByte(content[start-1]) { //gooze:ignore comparison
			start--
		}
	}

	// Equivalent mutant: end is past a node's start, never 0.
	if end > 0 && identByte(content[end-1]) { //gooze:ignore comparison
		// Equivalent mutant: end never passes len(content), so < is !=.
		for end < len(content) && identByte(content[end]) { //gooze:ignore comparison
			end++
			replaced++
		}
	}

	return start, end, replaced
}

// identByte reports whether b may be part of an identifier; bytes of
// non-ASCII letters are taken as such.
func identByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= utf8.RuneSelf
}

// identifiers returns the identifiers in code.
func identifiers(code []byte) map[string]bool {
	names := map[string]bool{}

	var s scanner.Scanner

	fset := token.NewFileSet()
	// Equivalent mutant: any base at or past the set's first one does, and
	// comments are no identifiers.
	s.Init(fset.AddFile("", -1, len(code)), code, nil, 0) //gooze:ignore numbers,unary

	// Every token but a semicolon inserted at the end, and EOF, takes at
	// least a byte, so a scan per byte of code reaches every identifier. A bound
	// instead of a check for EOF keeps a mutated condition from scanning
	// forever.
	for range code {
		// Equivalent mutant: below IDENT, only an illegal token has a literal,
		// which no read is named.
		if _, tok, lit := s.Scan(); tok == token.IDENT { //gooze:ignore comparison
			names[lit] = true
		}
	}

	return names
}

// identExprs returns ids as expressions.
func identExprs(ids []*ast.Ident) []ast.Expr {
	exprs := make([]ast.Expr, len(ids))
	for i, id := range ids {
		exprs[i] = id
	}

	return exprs
}

// allInside reports whether every offset of offsets, at least one, is
// inside.
func allInside(offsets []int, inside func(int) bool) bool {
	// Equivalent mutant: every indexed key has a read, so > 0 is >= 0.
	return len(offsets) > 0 && !slices.ContainsFunc(offsets, func(offset int) bool { return !inside(offset) }) //gooze:ignore comparison
}
