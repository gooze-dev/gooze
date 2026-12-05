package domain

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
)

// comparisonMutants returns the expression of src, a < b style comparison in
// the function body, and a mutant for each of ops.
func comparisonMutants(t *testing.T, src string, ops ...string) (ast.Node, []byte, []m.Mutation) {
	t.Helper()

	code := "package p\n\nfunc f(a, b int) bool { return " + src + " }\n"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", code, 0)
	require.NoError(t, err)

	expr := file.Decls[0].(*ast.FuncDecl).Body.List[0].(*ast.ReturnStmt).Results[0].(*ast.BinaryExpr)
	at := fset.Position(expr.OpPos).Offset
	opLen := len(expr.Op.String())

	mutants := make([]m.Mutation, 0, len(ops))
	for _, op := range ops {
		mutants = append(mutants, m.Mutation{ID: op, MutatedCode: []byte(code[:at] + op + code[at+opLen:])})
	}

	return expr, []byte(code), mutants
}

func ids(mutants []m.Mutation) []string {
	var got []string
	for _, mutant := range mutants {
		got = append(got, mutant.ID)
	}

	return got
}

func TestSubsumeComparisons(t *testing.T) {
	expr, content, all := comparisonMutants(t, "a < b", ">", "<=", ">=", "==", "!=")

	assert.Equal(t, []string{"<=", "!="}, ids(subsumeComparisons(expr, all, content)))
}

func TestSubsumeComparisons_IgnoredReplacementsAreNoCandidates(t *testing.T) {
	// //gooze:ignore comparison(!=): > is the one left that tells greater
	// apart.
	expr, content, left := comparisonMutants(t, "a < b", ">", "<=", ">=", "==")
	assert.Equal(t, []string{">", "<="}, ids(subsumeComparisons(expr, left, content)))

	// //gooze:ignore comparison(!=, ==): an ignore says nothing about which
	// orderings occur.
	expr, content, left = comparisonMutants(t, "a < b", ">", "<=", ">=")
	assert.Equal(t, []string{">", "<="}, ids(subsumeComparisons(expr, left, content)))
}

func TestSubsumeComparisons_EquivalentMutantsStayAndCantOccur(t *testing.T) {
	expr, content, all := comparisonMutants(t, "a != b", "<", ">", "<=", ">=", "==")
	all[1].Equivalent = &m.Equivalent{Rule: "minimum-operand"}

	assert.Equal(t, []string{"<", ">", ">="}, ids(subsumeComparisons(expr, all, content)), "> is reported as equivalent; < and >= tell the rest apart")
}

func TestSubsumeComparisons_OnlyBuildingReplacementsAreCandidates(t *testing.T) {
	// Operands without an order: the ordering mutants don't build.
	expr, content, all := comparisonMutants(t, "a == b", "!=")

	assert.Equal(t, []string{"!="}, ids(subsumeComparisons(expr, all, content)))
}

func TestSubsumeComparisons_NotAComparison(t *testing.T) {
	_, content, all := comparisonMutants(t, "a < b", "<=")
	call := &ast.CallExpr{}

	assert.Equal(t, all, subsumeComparisons(call, all, content))
	assert.True(t, strings.Contains(string(content), "a < b"))
}

func TestSubsumeComparisons_EquivalentMutantsAddUp(t *testing.T) {
	// Two rules hold != (greater) and <= (equal) for equivalent: only less
	// can occur, and >, >= and == all differ there alone.
	expr, content, all := comparisonMutants(t, "a < b", ">", "<=", ">=", "==", "!=")
	all[1].Equivalent = &m.Equivalent{Rule: "a"}
	all[4].Equivalent = &m.Equivalent{Rule: "b"}

	assert.Equal(t, []string{">", "<=", "!="}, ids(subsumeComparisons(expr, all, content)))
}

func TestSubsumeComparisons_NoOrderingLeft(t *testing.T) {
	// < (equal) and >= (less and greater) held for equivalent leave no
	// ordering in which a replacement could differ.
	expr, content, all := comparisonMutants(t, "a <= b", "<", ">", ">=", "==", "!=")
	all[0].Equivalent = &m.Equivalent{Rule: "a"}
	all[2].Equivalent = &m.Equivalent{Rule: "b"}

	assert.Equal(t, []string{"<", ">="}, ids(subsumeComparisons(expr, all, content)))
}
