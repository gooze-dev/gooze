package domain

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChangedSpan(t *testing.T) {
	_, _, _, ok := changedSpan([]byte("same"), []byte("same"))
	assert.False(t, ok)

	start, end, mutatedEnd, ok := changedSpan([]byte("a(bc)d"), []byte("a(x)d"))
	require.True(t, ok)
	assert.Equal(t, [3]int{2, 4, 3}, [3]int{start, end, mutatedEnd})

	start, end, mutatedEnd, ok = changedSpan([]byte("abc"), []byte("xbc"))
	require.True(t, ok, "a change at the start")
	assert.Equal(t, [3]int{0, 1, 1}, [3]int{start, end, mutatedEnd})

	start, end, mutatedEnd, ok = changedSpan([]byte("ab"), []byte("abb"))
	require.True(t, ok)
	assert.Equal(t, [3]int{2, 2, 3}, [3]int{start, end, mutatedEnd}, "the suffix never reaches back past the start")
}

func TestIdentifiers(t *testing.T) {
	names := identifiers([]byte(`if true { return x + strings.ToUpper("r") + y.f }`))

	assert.Equal(t, map[string]bool{"true": true, "x": true, "strings": true, "ToUpper": true, "y": true, "f": true}, names)

	assert.Equal(t, map[string]bool{"x": true}, identifiers([]byte("x")), "one byte, one identifier")
	assert.Equal(t, map[string]bool{"a": true, "b": true}, identifiers([]byte("a\n// c\nb")), "around a comment, up to the last byte")
	assert.Empty(t, identifiers(nil), "nothing to scan")
}

func TestReadIndex_RemovesLastRead(t *testing.T) {
	src := `package p

import "strings"

func F(s string) string {
	x := s
	x = "y"
	inner := 1
	_ = inner
	if s != "" {
		return x + strings.ToUpper(s)
	}

	return ""
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, 0)
	require.NoError(t, err)

	ix := newReadIndex(file, fset, fileImportNames(file))
	without := func(old, new string) bool {
		start := strings.Index(src, old)

		return ix.removesLastRead(start, start+len(old), []byte(src), []byte(strings.Replace(src, old, new, 1)))
	}

	assert.True(t, without("return x + strings.ToUpper(s)", "return s"), "x's only read, x = \"y\" being a write, and strings' only use")
	assert.False(t, without("return x + strings.ToUpper(s)", "return x + strings.ToLower(s)"), "what takes its place names both")
	assert.False(t, without("inner := 1\n\t_ = inner\n", ""), "inner is declared in the change")
	assert.False(t, without("if s != \"\" {", "if true {"), "no read removed")
	assert.False(t, ix.removesLastRead(0, 0, []byte(src), []byte(src)), "no change")
	start := strings.Index(src, "if s")
	assert.True(t, ix.removesLastRead(start, start+2, []byte(src), []byte(strings.Replace(src, "return x + strings.ToUpper(s)", "return s", 1))),
		"the change reaches past the code")

	more := `package p

var global = 1

func G(a bool) int {
	var z = 3
	w := 1
	w += 1
	const c = 4
	v := 5
	if a {
		return z + w + global + c
	}

	return v
}
`
	file, err = parser.ParseFile(fset, "q.go", more, 0)
	require.NoError(t, err)

	ix = newReadIndex(file, fset, fileImportNames(file))
	change := func(old, new string) bool {
		start := strings.Index(more, old)

		return ix.removesLastRead(start, start+len(old), []byte(more), []byte(strings.Replace(more, old, new, 1)))
	}

	assert.True(t, change("return z + w + global + c", "return w + global + c"), "var z = 3 doesn't read z")
	assert.False(t, change("return z + w + global + c", "return z + global + c"), "w += 1 reads w")
	assert.False(t, change("return z + w + global + c", "return z + w + c"), "a package variable may go unread")
	assert.False(t, change("return z + w + global + c", "return z + w + global"), "a constant may go unused")
	assert.False(t, change("	return v", "	return 1 + v"), "v starts where the change ends")
}

func TestReadIndex_RemovesLastRead_SpanCutsAnIdentifier(t *testing.T) {
	src := "package p\n\nfunc F(name string) int {\n\ttab, tsign := len(name), 1\n\tif tab == 0 {\n\t\treturn 1\n\t}\n\tif tsign < 0 {\n\t\treturn 2\n\t}\n\n\treturn tab\n}\n"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, 0)
	require.NoError(t, err)

	ix := newReadIndex(file, fset, fileImportNames(file))
	clause := "if tab == 0 {\n\t\treturn 1\n\t}\n\t"
	start := strings.Index(src, clause)

	assert.False(t, ix.removesLastRead(start, start+len(clause)-2, []byte(src), []byte(strings.Replace(src, clause, "", 1))),
		"the bytes removed run from tab's a to tsign's t: tsign stays")
}

func TestWholeIdentifiers(t *testing.T) {
	content := []byte("a tab; tsign; slices.Sort")

	assert.Equal(t, [3]int{2, 12, 14}, toArray(wholeIdentifiers(content, 3, 8, 10)), "cuts tab and tsign: widened over both")
	assert.Equal(t, [3]int{2, 14, 16}, toArray(wholeIdentifiers(content, 2, 14, 16)), "ends where slices starts: kept")
	assert.Equal(t, [3]int{0, 1, 1}, toArray(wholeIdentifiers(content, 0, 1, 1)), "at the edges")
	assert.Equal(t, [3]int{5, 6, 6}, toArray(wholeIdentifiers(content, 5, 6, 6)), "starts right after tab: kept")
	assert.Equal(t, [3]int{0, 2, 3}, toArray(wholeIdentifiers([]byte("ab"), 1, 1, 2)), "cuts ab, at both edges of content")
	assert.Equal(t, [3]int{3, 3, 3}, toArray(wholeIdentifiers([]byte("ab;"), 3, 3, 3)), "at the end of content")
}

func toArray(a, b, c int) [3]int { return [3]int{a, b, c} }

func TestIdentByte(t *testing.T) {
	const ascii = "_0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

	for b := range 256 {
		want := strings.IndexByte(ascii, byte(b)) >= 0 || b >= utf8.RuneSelf
		assert.Equal(t, want, identByte(byte(b)), "byte %q", b)
	}
}

func TestIdentifiers_PastAnIllegalCharacter(t *testing.T) {
	assert.Equal(t, map[string]bool{"a": true, "b": true}, identifiers([]byte("a @ b")))
}

func TestReadIndex_RemovesLastRead_AtTheEdges(t *testing.T) {
	src := "package p\n\nimport \"slices\"\n\nfunc F(xs []int, err error) int {\n\tx := len(xs)\n\tif err != nil {\n\t\treturn x\n\t}\n\tslices.Sort(xs)\n\n\treturn 0\n}\n"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, 0)
	require.NoError(t, err)

	ix := newReadIndex(file, fset, fileImportNames(file))
	remove := func(code, with string) bool {
		start := strings.Index(src, code)

		return ix.removesLastRead(start, start+len(code), []byte(src), []byte(strings.Replace(src, code, with, 1)))
	}

	assert.False(t, remove("if err != nil {\n\t\treturn x\n\t}\n\t", "return x\n\t"), "slices starts where the change ends")
	assert.True(t, remove("x\n\t}", "0\n\t}"), "x's only read starts the change")
}

func TestReadIndex_RemovesLastRead_AReadAtTheEnd(t *testing.T) {
	src := "package p\n\nfunc F() []int {\n\tys := []int{1}\n\tif len(ys) > 1 {\n\t\treturn nil\n\t}\n\tys[0] = 2\n\n\treturn nil\n}\n"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, 0)
	require.NoError(t, err)

	ix := newReadIndex(file, fset, fileImportNames(file))
	clause := "if len(ys) > 1 {\n\t\treturn nil\n\t}\n\t"
	start := strings.Index(src, clause)

	assert.False(t, ix.removesLastRead(start, start+len(clause), []byte(src), []byte(strings.Replace(src, clause, "", 1))),
		"ys[0] = 2 reads ys right where the change ends")
}

func TestNewReadIndex_SkipsCgo(t *testing.T) {
	src := "package p\n\nimport \"C\"\n\nfunc F(b bool) int {\n\tif b {\n\t\treturn int(C.one())\n\t}\n\n\treturn 0\n}\n"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", src, 0)
	require.NoError(t, err)

	ix := newReadIndex(file, fset, fileImportNames(file))
	clause := "if b {\n\t\treturn int(C.one())\n\t}\n\n\t"
	start := strings.Index(src, clause)

	assert.False(t, ix.removesLastRead(start, start+len(clause), []byte(src), []byte(strings.Replace(src, clause, "", 1))),
		"an unused import \"C\" builds")

	src = strings.Replace(strings.Replace(src, `import "C"`, `import B "strings"`, 1), "int(C.one())", "len(B.ToUpper(\"a\"))", 1)
	file, err = parser.ParseFile(fset, "q.go", src, 0)
	require.NoError(t, err)

	ix = newReadIndex(file, fset, fileImportNames(file))
	clause = "if b {\n\t\treturn len(B.ToUpper(\"a\"))\n\t}\n\n\t"
	start = strings.Index(src, clause)

	assert.True(t, ix.removesLastRead(start, start+len(clause), []byte(src), []byte(strings.Replace(src, clause, "", 1))),
		"an import named B, ahead of C, is counted")
}
