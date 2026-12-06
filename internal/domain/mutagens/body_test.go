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

import (
	"net/url"
	"time"
)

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

func Swap(old, new int) int {
	return old + new
}

func Named(new int) (sum int, ok bool) {
	return new, true
}

func Truth() bool {
	return true
}

func Pair() (int, error) {
	return 1, nil
}

func Blank() (_ int, err error) {
	return 2, err
}

func Upper() (N int) {
	N = 3
	return
}

var errParse error

func Parse(url string) (*url.URL, error) {
	return nil, errParse
}

func Wait() time.Duration {
	return time.Second
}

func Str() string {
	return ""
}

func NamedPair() (n int, err error) {
	return 1, nil
}

func Forever() int {
	for {
	}
}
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
			if strings.HasPrefix(line, "func ") && (strings.Contains(line, "{ return") || strings.HasSuffix(line, "{}")) && !strings.HasPrefix(line, "func Empty") {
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
		"func Both() (x, y float64) { return x, y }",
		"func Both() (x, y float64) { return 1, 1 }",
		"func Zero() int { return 1 }",
		"func Swap(old, new int) int { return 1 }",
		"func Named(new int) (sum int, ok bool) { return sum, ok }",
		"func Named(new int) (sum int, ok bool) { return 1, true }",
		"func Truth() bool { return *new(bool) }",
		"func Pair() (int, error) { return *new(int), *new(error) }",
		"func Blank() (_ int, err error) { return *new(int), *new(error) }",
		"func Blank() (_ int, err error) { return 1, *new(error) }",
		"func Upper() (N int) { return N }",
		"func Upper() (N int) { return 1 }",
		"func Wait() time.Duration { return *new(time.Duration) }",
		"func NamedPair() (n int, err error) { return n, err }",
		`func Str() string { return "gooze" }`,
		"func Forever() int { return *new(int) }",
		"func Forever() int { return 1 }",
	}, bodies, "the body of each function returns fixed values; Zero returns 0 already; Empty has no body to remove; "+
		"named results are their own zeros; with new shadowed, others get none; Truth and Pair return their other values already")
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
