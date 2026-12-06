package mutagens

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestGenerateReturnMutations(t *testing.T) {
	code := "package p\n\nfunc f() (int, error) {\n\treturn n, err\n}\n\nfunc g() string {\n\treturn s\n}\n"
	span := func(expr, around string) [2]int {
		after := strings.Index(around, " ") + 1 // past "return"
		start := strings.Index(code, around) + after + strings.Index(around[after:], expr)
		return [2]int{start, start + len(expr)}
	}
	facts := Facts{Zeros: map[[2]int]string{
		span("n", "return n, err"):   "0",
		span("err", "return n, err"): "nil",
	}}

	mutations := generateAll(t, func(n ast.Node, fset *token.FileSet, content []byte, source rpt.Source) []m.Mutation {
		return GenerateReturnMutationsWith(n, fset, content, source, facts)
	}, code)

	var got []string

	for _, mutation := range mutations {
		assert.Equal(t, mgen.Return, mutation.Type)
		assert.Equal(t, mutationID(mutation.MutatedCode), mutation.ID)
		got = append(got, changedLines(code, string(mutation.MutatedCode)))
	}

	assert.ElementsMatch(t, []string{"return 0, err", "return n, nil"}, got, "s has no zero in facts")
	assert.Empty(t, GenerateReturnMutationsWith(nil, nil, nil, rpt.Source{}, facts), "not a return")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", code, 0)
	require.NoError(t, err)

	ast.Inspect(file, func(n ast.Node) bool {
		assert.Empty(t, GenerateReturnMutations(n, fset, []byte(code), rpt.Source{}), "no zero value without type information")
		return true
	})
}
