package domain

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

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
		return ix.removesLastRead([]byte(src), []byte(strings.Replace(src, old, new, 1)))
	}

	assert.True(t, without("return x + strings.ToUpper(s)", "return s"), "x's only read, x = \"y\" being a write, and strings' only use")
	assert.False(t, without("return x + strings.ToUpper(s)", "return x + strings.ToLower(s)"), "what takes its place names both")
	assert.False(t, without("inner := 1\n\t_ = inner\n", ""), "inner is declared in the change")
	assert.False(t, without("if s != \"\" {", "if true {"), "no read removed")
	assert.False(t, ix.removesLastRead([]byte(src), []byte(src)), "no change")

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
		return ix.removesLastRead([]byte(more), []byte(strings.Replace(more, old, new, 1)))
	}

	assert.True(t, change("return z + w + global + c", "return w + global + c"), "var z = 3 doesn't read z")
	assert.False(t, change("return z + w + global + c", "return z + global + c"), "w += 1 reads w")
	assert.False(t, change("return z + w + global + c", "return z + w + c"), "a package variable may go unread")
	assert.False(t, change("return z + w + global + c", "return z + w + global"), "a constant may go unused")
	assert.False(t, change("	return v", "	return 1 + v"), "v starts where the change ends")
}
