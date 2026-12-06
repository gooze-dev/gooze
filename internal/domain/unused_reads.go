package domain

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// readIndex holds, by offset, the reads of a file's local variables and of
// its imports' names, for telling whether a mutant that removes code removes
// the last of one: the file wouldn't build then.
type readIndex struct {
	// vars are the offsets of the reads of each local variable, by its name
	// and the offset of its declaration.
	vars map[localVar][]int
	// imports are the offsets of the uses of each import's name in x.f; nil
	// when the file's import names aren't known (see fileImportNames).
	imports map[string][]int
}

// localVar is a variable declared in a function: its name and where.
type localVar struct {
	name string
	decl int
}

// newReadIndex indexes the reads of file's local variables and imports.
func newReadIndex(file *ast.File, fset *token.FileSet, imports map[string]bool) readIndex {
	index := readIndex{vars: map[localVar][]int{}}
	if imports != nil {
		index.imports = map[string][]int{}
	}

	written := writtenIdents(file)

	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			index.addReads(fn.Body, fset, written, imports)
		}
	}

	return index
}

// addReads indexes the reads in body, a function's, of its local variables
// and of imports.
func (ix readIndex) addReads(body *ast.BlockStmt, fset *token.FileSet, written map[*ast.Ident]bool, imports map[string]bool) {
	offset := func(pos token.Pos) int { return fset.Position(pos).Offset }

	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			if id, ok := node.X.(*ast.Ident); ok && id.Obj == nil && imports[id.Name] {
				ix.imports[id.Name] = append(ix.imports[id.Name], offset(id.Pos()))
			}
		case *ast.Ident:
			if decl, ok := localDecl(node, body); ok && !written[node] {
				key := localVar{name: node.Name, decl: offset(decl.Pos())}
				ix.vars[key] = append(ix.vars[key], offset(node.Pos()))
			}
		}

		return true
	})
}

// localDecl returns the declaration of the variable id names when body
// declares it.
func localDecl(id *ast.Ident, body *ast.BlockStmt) (ast.Node, bool) {
	// Equivalent mutant: labels and functions declared in a body are no
	// objects a removed clause leaves unused, so != is >.
	if id.Obj == nil || id.Obj.Kind != ast.Var { //gooze:ignore comparison
		return nil, false
	}

	decl, ok := id.Obj.Decl.(ast.Node)

	// Equivalent mutant: a declaration is never at a brace of the body, so
	// >= is > and <= is <; and every object has a declaration.
	return decl, ok && decl.Pos() >= body.Pos() && decl.End() <= body.End() //gooze:ignore comparison
}

// writtenIdents returns the identifiers of file that are assigned or
// declared, not read: the targets of = and :=, and the names of a var.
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
			for _, name := range node.Names {
				written[name] = true
			}
		}

		return true
	})

	return written
}

// removesLastRead reports whether mutated, a change of content, removes every
// read of a local variable declared outside the change, or every use of an
// import, and doesn't name it in what it puts instead.
func (ix readIndex) removesLastRead(content, mutated []byte) bool {
	start, end, mutatedEnd, ok := changedSpan(content, mutated)
	if !ok {
		return false
	}

	inside := func(offset int) bool { return offset >= start && offset < end }
	added := string(mutated[start:mutatedEnd])

	for v, reads := range ix.vars {
		if !inside(v.decl) && allInside(reads, inside) && !strings.Contains(added, v.name) {
			return true
		}
	}

	for name, uses := range ix.imports {
		if allInside(uses, inside) && !strings.Contains(added, name+".") {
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

// allInside reports whether every offset of offsets, at least one, is
// inside.
func allInside(offsets []int, inside func(int) bool) bool {
	// Equivalent mutant: an indexed name has a read at least, so > 0 is >= 0.
	return len(offsets) > 0 && !slices.ContainsFunc(offsets, func(offset int) bool { return !inside(offset) }) //gooze:ignore comparison
}
