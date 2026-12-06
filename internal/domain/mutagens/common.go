// Package mutagens provides functions to generate code mutations.
package mutagens

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func offsetForPos(fset *token.FileSet, pos token.Pos) (int, bool) {
	file := fset.File(pos)
	if file == nil {
		return 0, false
	}

	return file.Offset(pos), true
}

func replaceRange(content []byte, start, end int, replacement string) []byte {
	if start < 0 || end < start || end > len(content) {
		return content
	}

	// Equivalent mutant: only the capacity, which append grows as it needs.
	mutated := make([]byte, 0, len(content)-(end-start)+len(replacement)) //gooze:ignore arithmetic
	mutated = append(mutated, content[:start]...)
	mutated = append(mutated, []byte(replacement)...)
	mutated = append(mutated, content[end:]...)

	return mutated
}

// deleteRange removes content[start:end]. When nothing but blanks share its
// lines, the lines go too, so a statement alone on its line leaves no blank
// line behind; otherwise the rest of the line, such as the }() closing a
// function literal, is kept.
func deleteRange(content []byte, start, end int) []byte {
	if start < 0 || end < start || end > len(content) {
		return content
	}

	before := bytes.TrimRight(content[:start], " \t")
	after := bytes.TrimLeft(content[end:], " \t")

	// Equivalent: before and after are trimmed of blanks, and gofmt'd Go
	// source has no byte below '\n' (such as \r) next to a newline.
	ownLines := (len(before) == 0 || before[len(before)-1] == '\n') && (len(after) == 0 || after[0] == '\n') //gooze:ignore comparison
	if !ownLines {
		return replaceRange(content, start, end, "")
	}

	return append(slices.Clip(before), bytes.TrimPrefix(after, []byte("\n"))...)
}

func ensureTrailingNewline(content []byte) []byte {
	if len(content) == 0 || strings.HasSuffix(string(content), "\n") {
		return content
	}

	return append(content, '\n')
}

// generateBinaryExprMutations is a common function to generate mutations for binary expressions.
func generateBinaryExprMutations(
	n ast.Node,
	fset *token.FileSet,
	content []byte,
	source rpt.Source,
	mutationType mgen.Type,
	isValidOp func(token.Token) bool,
	getAlternatives func(token.Token) []token.Token,
) []m.Mutation {
	binExpr, ok := n.(*ast.BinaryExpr)
	if !ok {
		return nil
	}

	if !isValidOp(binExpr.Op) {
		return nil
	}

	start, ok := offsetForPos(fset, binExpr.OpPos)
	if !ok {
		return nil
	}

	original := binExpr.Op.String()
	end := start + len(original)

	var mutations []m.Mutation

	for _, mutatedOp := range viableOps(binExpr, getAlternatives(binExpr.Op)) {
		mutatedCode := replaceRange(content, start, end, mutatedOp.String())
		mutations = append(mutations, m.Mutation{
			ID:          mutationID(mutatedCode),
			Source:      source,
			Type:        mutationType,
			MutatedCode: mutatedCode,
		})
	}

	return mutations
}

// mutationID identifies a mutation by the code it produces, so the same
// mutation gets the same ID on every machine and in every run.
func mutationID(mutatedCode []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(mutatedCode))
}

// viableOps drops operator alternatives that cannot compile for the given
// operands: nil may only be compared with == and !=, and string literals only
// support +.
func viableOps(expr *ast.BinaryExpr, ops []token.Token) []token.Token {
	hasNil := isNilIdent(expr.X) || isNilIdent(expr.Y)
	hasString := isStringLit(expr.X) || isStringLit(expr.Y)

	if !hasNil && !hasString {
		return ops
	}

	viable := make([]token.Token, 0, len(ops))

	for _, op := range ops {
		if opCompiles(op, hasNil, hasString) {
			viable = append(viable, op)
		}
	}

	return viable
}

func opCompiles(op token.Token, hasNil, hasString bool) bool {
	if hasNil && op != token.EQL && op != token.NEQ {
		return false
	}

	// Equivalent mutant: no arithmetic operator sorts ahead of +, so == is <=.
	return !hasString || !isArithmeticOp(op) || op == token.ADD //gooze:ignore comparison
}

func isNilIdent(e ast.Expr) bool {
	ident, ok := e.(*ast.Ident)

	return ok && ident.Name == "nil"
}

func isStringLit(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)

	// Equivalent mutant: STRING is the last literal kind, so == is >=.
	return ok && lit.Kind == token.STRING //gooze:ignore comparison
}
