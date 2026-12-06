package mutagens

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rpt "gooze.dev/pkg/gooze/pkg/report"
)

const bodySrc = `package p

type point struct{ x, y int }

func Log(s string) {
	println(s)
}

func Sum(a, b int) int {
	return a + b
}

func Name(p point) (string, error) {
	if p.x > 0 {
		return "right", nil
	}

	return "left", nil
}

func Origin() point {
	return point{1, 2}
}

func Ok(n int) bool {
	return n > 0
}

func Both() (x, y float64) {
	x, y = 1, 2
	return
}

func Zero() int {
	return 0
}

func Empty() {}
`

func TestGenerateBodyMutations(t *testing.T) {
	var bodies []string

	for _, mutation := range generateAll(t, GenerateBodyMutations, bodySrc) {
		fset := token.NewFileSet()

		file, err := parser.ParseFile(fset, "p.go", mutation.MutatedCode, 0)
		require.NoError(t, err)

		_, err = (&types.Config{Importer: importer.ForCompiler(fset, "source", nil)}).Check("p", fset, []*ast.File{file}, nil)
		require.NoError(t, err, string(mutation.MutatedCode))

		for _, line := range strings.Split(string(mutation.MutatedCode), "\n") {
			if strings.HasPrefix(line, "func ") && (strings.Contains(line, "{ ") || strings.HasSuffix(line, "{}")) && !strings.HasPrefix(line, "func Empty") {
				bodies = append(bodies, line)
			}
		}
	}

	assert.ElementsMatch(t, []string{
		"func Log(s string) {}",
		"func Sum(a, b int) int { return *new(int) }",
		"func Sum(a, b int) int { return 1 }",
		"func Name(p point) (string, error) { return *new(string), *new(error) }",
		`func Name(p point) (string, error) { return "gooze", *new(error) }`,
		"func Origin() point { return *new(point) }",
		"func Ok(n int) bool { return *new(bool) }",
		"func Ok(n int) bool { return true }",
		"func Both() (x, y float64) { return *new(float64), *new(float64) }",
		"func Both() (x, y float64) { return 1, 1 }",
		"func Zero() int { return 1 }",
	}, bodies, "the body of each function returns fixed values; Zero returns 0 already; Empty has no body to remove")
}

func TestReturnsZeros(t *testing.T) {
	for body, want := range map[string]bool{
		"return nil":            true,
		"return 0, false, \"\"": true,
		"return":                false,
		"return 1":              false,
		"return n":              false,
		"return true":           false,
		"return \"x\"":          false,
		"return f()":            false,
		"n++":                   false,
		"return 0\nn++":         false,
		"return nil, 1":         false,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "p.go", "package p\nfunc f() {\n"+body+"\n}\n", 0)
		require.NoError(t, err, body)

		assert.Equal(t, want, returnsZeros(file.Decls[0].(*ast.FuncDecl).Body), body)
	}
}

func TestGenerateBodyMutations_NoBody(t *testing.T) {
	fset := token.NewFileSet()
	code := "package p\n\nfunc asm() int\n"

	file, err := parser.ParseFile(fset, "p.go", code, 0)
	require.NoError(t, err)

	assert.Empty(t, GenerateBodyMutations(file.Decls[0], fset, []byte(code), rpt.Source{}), "a function without a body, as one in assembly")
}
