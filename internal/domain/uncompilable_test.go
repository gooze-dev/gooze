package domain_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stretchr/testify/assert"

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

// uncompilableSrc has mutants that can't build: a constant divisor made 0,
// a case value made equal to another case, and an ordering comparison of
// operands without an order.
const uncompilableSrc = `package p

type point struct{ x int }

func Div(n int, f float64) (int, int, float64) {
	q := n / 10
	r := n % (2 * 5)
	n /= 3
	f /= 4
	return q + r + n, 8 / 4, f / 2
}

func Kind(n int) string {
	switch n {
	case 1:
		return "one"
	case 7:
		return "seven"
	}
	return ""
}

func Same(a, b point, p *int, x, y int) bool {
	return a == b && p != nil && x == y
}

func Other(n int, e any) (int, bool) {
	n *= 3
	n &= 3
	return n*3 + n&3, 1 == e || e == 1
}
`

// changedLines returns, for each mutant, its line and the trimmed text of
// that line in the mutated code.
func changedLines(mutations []m.Mutation) []string {
	var out []string

	for _, mutation := range mutations {
		line := strings.Split(string(mutation.MutatedCode), "\n")[mutation.Line-1]
		out = append(out, strings.TrimSpace(line))
	}

	sort.Strings(out)

	return out
}

func TestMutagen_NumbersSkipsZeroDivisorsAndDuplicateCases(t *testing.T) {
	kept := []string{
		"case 0:", // case 1 -> 0
		"case 0:", // case 7 -> 0; 7 -> 1 duplicates case 1
		"f /= 0",  // a float divided by 0 builds
		"f /= 1",
		"n /= 1",
		"q := n / 1",
		"r := n % (1 * 5)",
		"r := n % (2 * 1)",
		"return q + r + n, 0 / 4, f / 2",
		"return q + r + n, 1 / 4, f / 2",
		"return q + r + n, 8 / 1, f / 2", // 8 / 0 is a constant division by zero
		"return q + r + n, 8 / 4, f / 0",
		"return q + r + n, 8 / 4, f / 1",
		"n *= 0", // only / and % divide
		"n *= 1",
		"n &= 0",
		"n &= 1",
		"return n*0 + n&3, 1 == e || e == 1",
		"return n*1 + n&3, 1 == e || e == 1",
		"return n*3 + n&0, 1 == e || e == 1",
		"return n*3 + n&1, 1 == e || e == 1",
		"return n*3 + n&3, 0 == e || e == 1",
		"return n*3 + n&3, 1 == e || e == 0",
	}

	t.Run("with types", func(t *testing.T) {
		assert.ElementsMatch(t, kept, changedLines(streamWithTypes(t, uncompilableSrc, true, mgen.Numbers)))
	})

	// Without types, an int dividend isn't known: only the divisions of
	// constants are known to be integer ones.
	t.Run("without types", func(t *testing.T) {
		want := append([]string{"n /= 0", "q := n / 0", "r := n % (0 * 5)", "r := n % (2 * 0)"}, kept...)
		assert.ElementsMatch(t, want, changedLines(streamWithTypes(t, uncompilableSrc, false, mgen.Numbers)))
	})
}

func TestMutagen_ComparisonSkipsOrderingOfUnorderedTypes(t *testing.T) {
	lines := changedLines(streamWithTypes(t, uncompilableSrc, true, mgen.Comparison))

	// a == b, p != nil, 1 == e and e == 1 keep only their != or == mutant;
	// x == y keeps <= and >=, which subsume the rest.
	assert.Len(t, lines, 6)

	for _, line := range lines {
		assert.NotRegexp(t, `a [<>]|p [<>]|1 [<>]|e [<>]`, line)
	}

	// Without types, a == b keeps its ordering mutants (p != nil has only
	// its == mutant either way), and no comparison is known to have only
	// three outcomes, so none is subsumed.
	assert.Len(t, streamWithTypes(t, uncompilableSrc, false, mgen.Comparison), 21)
}

func TestMutagen_ArithmeticSkipsZeroDivisors(t *testing.T) {
	// 2 * 5 -> 2 / 5 is 0, so n % (2 / 5) divides by zero; 2 % 5 is 2.
	withTypes := changedLines(streamWithTypes(t, uncompilableSrc, true, mgen.Arithmetic))
	assert.NotContains(t, withTypes, "r := n % (2 / 5)")
	assert.Contains(t, withTypes, "r := n % (2 % 5)")

	// Without types, n isn't known to be an integer.
	assert.Contains(t, changedLines(streamWithTypes(t, uncompilableSrc, false, mgen.Arithmetic)), "r := n % (2 / 5)")
}

// stringsSrc has string literals a mutant may change and ones it must leave:
// an import path, a struct tag, a literal it indexes, and keys and case
// values that would equal another.
const stringsSrc = `package p

import "fmt"

type user struct {
	Name string ` + "`json:\"name\"`" + `
}

var names = map[string]int{"": 0, "a": 1}

var ids = map[int]string{0: "zero", 1: ""}

const greeting = "hi"

func Greet(n int, s string) (string, byte) {
	switch s {
	case "":
		return "none", "xyz"[1:][0]
	case "b":
		return fmt.Sprintf("%d", n), 0
	}

	return ` + "`raw`" + `, 0
}
`

func TestMutagen_StringsSkipsLiteralsThatMustStay(t *testing.T) {
	want := []string{
		`case "gooze":`,           // "" -> "gooze"; "b" -> "" would duplicate case ""
		`return "", "xyz"[1:][0]`, // "xyz" stays: ""[1:] doesn't build
		`var ids = map[int]string{0: "", 1: ""}`,
		`var ids = map[int]string{0: "zero", 1: "gooze"}`,
		`const greeting = ""`,
		`return ""` + ", 0",                              // the raw string
		`return fmt.Sprintf("", n), 0`,                   // a format string too
		`var names = map[string]int{"gooze": 0, "a": 1}`, // "a" -> "" would duplicate the key ""
	}

	assert.ElementsMatch(t, want, changedLines(streamWithTypes(t, stringsSrc, false, mgen.Strings)))
}

func TestMutagen_NumbersSkipsDuplicateKeys(t *testing.T) {
	assert.Equal(t, []string{
		`var ids = map[int]string{0: "zero", 1: ""}`,
		`var ids = map[int]string{1: "zero", 2: ""}`,
	}, changedLines(streamWithTypes(t, "package p\n\nvar ids = map[int]string{0: \"zero\", 2: \"\"}\n", false, mgen.Numbers)),
		"2 -> 0 would duplicate the key 0")
}

// bodyImportsSrc uses strings in one function only, and fmt in two.
const bodyImportsSrc = `package p

import (
	"fmt"
	"strings"
)

func Up(s string) string {
	return strings.ToUpper(s)
}

func Show(n int) string {
	return fmt.Sprint(n)
}

func Print(n int) {
	fmt.Println(n)
}
`

func TestMutagen_BodyKeepsTheLastUseOfAnImport(t *testing.T) {
	var functions []string

	for _, mutation := range streamWithTypes(t, bodyImportsSrc, false, mgen.Body) {
		line := strings.Split(string(mutation.MutatedCode), "\n")[mutation.Line-1]
		functions = append(functions, strings.Fields(line)[1])
	}

	assert.ElementsMatch(t, []string{"Show(n", "Show(n", "Print(n"}, functions, "Up holds the only use of strings")

	dot := "package p\n\nimport . \"strings\"\n\nfunc Up(s string) string {\n\treturn ToUpper(s)\n}\n\nfunc Low(s string) string {\n\treturn ToLower(s)\n}\n"
	assert.Empty(t, streamWithTypes(t, dot, false, mgen.Body), "a dot import's uses can't be told apart")

	alias := "package p\n\nimport str \"strings\"\n\nfunc Up(s string) string {\n\treturn str.ToUpper(s)\n}\n\nfunc Low(s string) string {\n\treturn str.ToLower(s)\n}\n"
	assert.Len(t, streamWithTypes(t, alias, false, mgen.Body), 4, "an alias is no dot import: both functions keep their two mutants")

	aliasOnce := "package p\n\nimport (\n\tstr \"strings\"\n\t\"fmt\"\n)\n\nfunc Up(s string) string {\n\treturn str.ToUpper(s)\n}\n\nfunc Show(n int) string {\n\treturn fmt.Sprint(n)\n}\n\nfunc Print(n int) string {\n\treturn fmt.Sprint(n)\n}\n"
	assert.Len(t, streamWithTypes(t, aliasOnce, false, mgen.Body), 4, "Up holds the only use of str")

	renamed := "package p\n\nimport (\n\t\"example.com/go-thing\"\n\t\"fmt\"\n)\n\nfunc Do() int {\n\treturn thing.Do()\n}\n\nfunc Show(n int) string {\n\treturn fmt.Sprint(n)\n}\n\nfunc Print(n int) string {\n\treturn fmt.Sprint(n)\n}\n"
	assert.Len(t, streamWithTypes(t, renamed, false, mgen.Body), 4, "go-thing's package is thing, used in Do only")
}

func TestMutagen_BodyOfAFunctionWithoutOne(t *testing.T) {
	src := "package p\n\nimport _ \"unsafe\"\n\n//go:linkname nanotime runtime.nanotime\nfunc nanotime() int64\n\nfunc Now() int64 {\n\treturn nanotime()\n}\n"

	assert.NotPanics(t, func() { assert.Len(t, streamWithTypes(t, src, false, mgen.Body), 2, "Now's zero and one") })
}

func TestMutagen_BodyCountsOnlyImports(t *testing.T) {
	src := "package p\n\nimport \"strings\"\n\nfunc Global() int {\n\treturn client.Do()\n}\n\nfunc Up(s string) string {\n\treturn strings.ToUpper(s)\n}\n"

	assert.Len(t, streamWithTypes(t, src, false, mgen.Body), 2, "client is declared in another file, not imported; Up holds strings' one use")
}

// stringConstsSrc has string constants whose literals a mutant can't change
// without breaking the build, and ones it can.
const stringConstsSrc = `package p

type Kind string

const (
	sep   = "/"
	none  = ""
	greet = "hi"
	pre   = "pre"
	n     = len("xyz")

	KNone Kind = ""
	KA    Kind = "a"
)

var (
	first = sep[0]
	arr   [len("abc")]int
	third = arr[2]
	last  = [n]int{}[2]
	byKey = map[string]int{none: 0, "y": 1}
)

func Div(x int) int { return x / len("ab") }

func Name(s string) int {
	switch s {
	case none:
		return 0
	case "x":
		return 1
	}

	return 2
}

func Of(k Kind) int {
	switch k {
	case KNone:
		return 0
	case "b":
		return 1
	}

	return 2
}

func Lit() (byte, byte) { return ("abc")[2], ("a" + "bc")[2] }

func Greet(s string) string { return greet + s[len(pre):] }
`

func TestMutagen_StringsKeepsConstantsThatMustStay(t *testing.T) {
	var lines []string

	for _, mutation := range streamWithTypes(t, stringConstsSrc, true, mgen.Strings) {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "p.go", mutation.MutatedCode, 0)
		require.NoError(t, err)

		line := strings.TrimSpace(strings.Split(string(mutation.MutatedCode), "\n")[mutation.Line-1])
		_, err = (&types.Config{}).Check("p", fset, []*ast.File{file}, nil)
		assert.NoError(t, err, "builds: %s", line)

		lines = append(lines, line)
	}

	assert.Contains(t, lines, `greet = ""`, "greet is only concatenated")
	assert.Contains(t, lines, `pre   = ""`, "s[len(pre):] builds whatever pre is")
	assert.Contains(t, lines, `KA    Kind = ""`, "no case or key holds KA")
}

func TestMutagen_NumbersSkipsDuplicateCasesThroughConstants(t *testing.T) {
	src := "package p\n\nconst one = 1\n\nfunc Kind(n int) int {\n\tswitch n {\n\tcase one:\n\t\treturn 1\n\tcase 2:\n\t\treturn 2\n\t}\n\n\treturn 0\n}\n"

	assert.NotContains(t, changedLines(streamWithTypes(t, src, true, mgen.Numbers)), "case 1:", "2 -> 1 would duplicate case one")
}

// branchUnusedSrc has clauses and blocks that hold the only read of a
// variable declared outside them, or the only use of an import.
const branchUnusedSrc = `package p

import "strings"

func Kind(n int, s string) string {
	x := s + "!"
	switch n {
	case 1:
		return x
	case 2:
		return "two"
	}

	return ""
}

func Up(ok bool, s string) string {
	if ok {
		return strings.ToUpper(s)
	}

	return s
}

func Both(n int, s string) string {
	y := s + "?"
	switch n {
	case 1:
		return y
	}

	return y
}
`

func TestMutagen_BranchKeepsTheLastReadOfAVariable(t *testing.T) {
	var removedTwo, removedY bool

	for _, mutation := range streamWithTypes(t, branchUnusedSrc, false, mgen.Branch) {
		code := string(mutation.MutatedCode)

		assert.Contains(t, code, "return x", "case 1 holds x's only read")
		assert.Contains(t, code, "strings.ToUpper(s)", "the if block holds strings' only use")

		removedTwo = removedTwo || !strings.Contains(code, `return "two"`)
		removedY = removedY || strings.Count(code, "return y") == 1
	}

	assert.True(t, removedTwo, "case 2 can go")
	assert.True(t, removedY, "y is read after the switch too")
}

func TestMutagen_BranchDropsOnlyMutantsThatCantBuild(t *testing.T) {
	src := `package p

import "strings"

type key struct{ Key, Value any }

func Build(b *strings.Builder, ok bool) {
	if ok {
		b.WriteString(strings.Repeat("a", 2))
	}
}

func Pair(x key, filter func(string) bool) int {
	if x, ok := x.Key.(string); ok && !filter(x) {
		return 1
	}
	if x, ok := x.Value.(string); ok && !filter(x) {
		return 2
	}

	return 0
}

func Len(s string) bool {
	r := len(s)
	if r > 0 {
		return true
	}

	return false
}

func Each(xs []int) {
	keep := func(i int, on bool) {
		if on {
			xs[i] = 0
		}
	}
	keep(0, true)
}

func Scan(lines []string) int {
	n := 0
next:
	for _, line := range lines {
		if len(line) == 0 {
			continue next
		}
		n += len(line)
	}

	return n
}
`
	var codes []string
	for _, mutation := range streamWithTypes(t, src, false, mgen.Branch) {
		codes = append(codes, string(mutation.MutatedCode))
	}

	removed := func(text string) bool {
		return slices.ContainsFunc(codes, func(code string) bool { return !strings.Contains(code, text) })
	}

	assert.True(t, removed(`strings.Repeat("a", 2)`), "the signature uses strings too")
	assert.True(t, removed("return 1\n"), "the x the clause reads is declared in its own if")
	assert.True(t, removed("xs[i] = 0"), "a closure's parameter may go unused")

	for _, code := range codes {
		assert.Contains(t, code, "r > 0", "r's only read: true and false hold an r, not the name r")
		assert.Contains(t, code, "continue next", "the label's only use")
	}
}
