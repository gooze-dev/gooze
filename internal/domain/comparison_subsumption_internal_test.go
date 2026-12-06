package domain

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
)

// comparisonFset is the file set of the last comparisonMutants.
var comparisonFset *token.FileSet

// comparisonMutants returns the expression of src, a < b style comparison in
// the function body, and a mutant for each of ops.
func comparisonMutants(t *testing.T, src string, ops ...string) (ast.Node, []byte, []m.Mutation) {
	t.Helper()

	code := "package p\n\nfunc f(a, b int) bool { return " + src + " }\n"
	fset := token.NewFileSet()
	comparisonFset = fset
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

func TestBuildChecks_OrderedOperands(t *testing.T) {
	expr, _, _ := comparisonMutants(t, "a < b")
	bin := expr.(*ast.BinaryExpr)

	checksWith := func(integers, strings []ast.Expr) *buildChecks {
		c := &buildChecks{fset: comparisonFset, typed: typeInfo{integers: map[Span]bool{}, strings: map[Span]bool{}}}
		for _, e := range integers {
			c.typed.integers[c.spanOf(e)] = true
		}

		for _, e := range strings {
			c.typed.strings[c.spanOf(e)] = true
		}

		return c
	}

	assert.False(t, checksWith(nil, nil).orderedOperands(bin), "nothing known")
	assert.True(t, checksWith([]ast.Expr{bin.X}, nil).orderedOperands(bin), "an integer on the left")
	assert.True(t, checksWith([]ast.Expr{bin.Y}, nil).orderedOperands(bin), "an integer on the right")
	assert.True(t, checksWith(nil, []ast.Expr{bin.X}).orderedOperands(bin), "a string on the left")
	assert.True(t, checksWith(nil, []ast.Expr{bin.Y}).orderedOperands(bin), "a string on the right")
	assert.False(t, checksWith([]ast.Expr{bin.X}, nil).orderedOperands(&ast.CallExpr{}), "not a comparison")
}

func TestBuildChecks_SubsumeCountsAndLogsWhatItLeavesOut(t *testing.T) {
	var logs bytes.Buffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	expr, content, all := comparisonMutants(t, "a < b", ">", "<=", ">=", "==", "!=")
	c := &buildChecks{skipped: map[string]int{}}

	assert.Equal(t, []string{"<=", "!="}, ids(c.subsume(expr, all, content)))
	assert.Equal(t, 3, c.subsumed)

	c.subsume(expr, all[1:2], content)
	assert.Equal(t, 3, c.subsumed, "nothing left out")

	c.logSkipped("p.go")
	assert.Contains(t, logs.String(), `msg="Left out comparison mutants that others subsume" file=p.go count=3`)
}

func TestBuildChecks_SubsumeLogsNothingWhenItLeavesNothingOut(t *testing.T) {
	var logs bytes.Buffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	(&buildChecks{skipped: map[string]int{}}).logSkipped("p.go")
	assert.NotContains(t, logs.String(), "subsume")

	(&buildChecks{skipped: map[string]int{}, subsumed: 1}).logSkipped("q.go")
	assert.Contains(t, logs.String(), "file=q.go count=1", "a single mutant")
}
