package mutagens

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestGenerateCallMutations(t *testing.T) {
	code := "package p\n\nfunc f() {\n\tn = move(a, b)\n\tlog(x)\n}\n"
	span := func(expr string) [2]int {
		start := strings.Index(code, expr)
		return [2]int{start, start + len(expr)}
	}
	call := span("move(a, b)")
	arg := func(offset int) [2]int { return [2]int{call[0] + offset, call[0] + offset + 1} }

	facts := Facts{Calls: map[[2]int]CallMutations{
		span("move(a, b)"): {Swap: [2][2]int{arg(len("move(")), arg(len("move(a, "))}, HasSwap: true, Zero: arg(len("move(")), ZeroCode: `""`, Result: "0"},
	}}

	var got []string

	for _, mutation := range generateAll(t, func(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
		return GenerateCallMutationsWith(n, fset, content, source, facts)
	}, code) {
		assert.Equal(t, mgen.Call, mutation.Type)
		assert.Equal(t, mutationID(mutation.MutatedCode), mutation.ID)
		got = append(got, changedLines(code, string(mutation.MutatedCode)))
	}

	assert.ElementsMatch(t, []string{"n = move(b, a)", `n = move("", b)`, "n = 0"}, got, "log(x) has no facts")
}

func TestGenerateCallMutations_OnlyTheKnownMutants(t *testing.T) {
	code := "package p\n\nfunc f() {\n\tmove(a, b)\n}\n"
	start := strings.Index(code, "move(a, b)")
	call := [2]int{start, start + len("move(a, b)")}
	swap := [2][2]int{{start + 5, start + 6}, {start + 8, start + 9}}

	facts := Facts{Calls: map[[2]int]CallMutations{call: {Swap: swap, HasSwap: true}}}
	mutations := generateAll(t, func(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
		return GenerateCallMutationsWith(n, fset, content, source, facts)
	}, code)

	assert.Len(t, mutations, 1, "a swap only: no zero argument, no zero result")
}
