package mutagens

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOffsetForPos(t *testing.T) {
	booleanPath := filepath.Join("..", "..", "..", "testdata", "examples", "boolean", "main.go")
	content, err := os.ReadFile(booleanPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", booleanPath, err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, booleanPath, content, parser.ParseComments)
	if err != nil {
		t.Fatalf("failed to parse source %s: %v", booleanPath, err)
	}

	var literalPos token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		ident, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if ident.Name == "true" || ident.Name == "false" {
			literalPos = ident.Pos()
			return false
		}
		return true
	})

	if literalPos == token.NoPos {
		t.Fatal("expected to find boolean literal")
	}

	offset, ok := offsetForPos(fset, literalPos)
	if !ok {
		t.Fatal("expected offsetForPosV2 to return ok")
	}

	if !(bytes.HasPrefix(content[offset:], []byte("true")) || bytes.HasPrefix(content[offset:], []byte("false"))) {
		start := offset
		end := offset + 10
		if start < 0 {
			start = 0
		}
		if end > len(content) {
			end = len(content)
		}
		snippet := string(content[start:end])
		t.Fatalf("unexpected offset %d; snippet=%q", offset, snippet)
	}
}

func TestReplaceRange(t *testing.T) {
	original := []byte("abcde")
	mutated := replaceRange(original, 1, 4, "XYZ")

	if string(mutated) != "aXYZe" {
		t.Fatalf("replaceRangeV2 result = %q, expected %q", string(mutated), "aXYZe")
	}

	unchanged := replaceRange(original, 10, 12, "nope")
	if !bytes.Equal(unchanged, original) {
		t.Fatalf("expected out-of-range replacement to return original content")
	}
}

func TestEnsureTrailingNewline(t *testing.T) {
	tests := []struct {
		name     string
		input    []byte
		expected []byte
	}{
		{
			name:     "empty content",
			input:    []byte{},
			expected: []byte{},
		},
		{
			name:     "content with newline",
			input:    []byte("hello world\n"),
			expected: []byte("hello world\n"),
		},
		{
			name:     "content without newline",
			input:    []byte("hello world"),
			expected: []byte("hello world\n"),
		},
		{
			name:     "multiline with newline",
			input:    []byte("line1\nline2\n"),
			expected: []byte("line1\nline2\n"),
		},
		{
			name:     "multiline without newline",
			input:    []byte("line1\nline2"),
			expected: []byte("line1\nline2\n"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ensureTrailingNewline(tt.input)
			if !bytes.Equal(result, tt.expected) {
				t.Errorf("ensureTrailingNewline() = %q, expected %q", result, tt.expected)
			}
		})
	}
}

func TestViableOps_NilAndStringOperands(t *testing.T) {
	parse := func(src string) *ast.BinaryExpr {
		t.Helper()

		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatal(err)
		}

		return expr.(*ast.BinaryExpr)
	}

	alternatives := []token.Token{token.LSS, token.GTR, token.LEQ, token.GEQ, token.EQL}
	if got := viableOps(parse("err != nil"), alternatives); len(got) != 1 || got[0] != token.EQL {
		t.Fatalf("nil comparison alternatives = %v, want [==]", got)
	}

	arith := []token.Token{token.SUB, token.MUL, token.QUO, token.REM}
	if got := viableOps(parse(`name + ".yaml"`), arith); len(got) != 0 {
		t.Fatalf("string concatenation alternatives = %v, want none", got)
	}

	if got := viableOps(parse("a + b"), arith); len(got) != len(arith) {
		t.Fatalf("plain arithmetic alternatives = %v, want all", got)
	}
}

func TestDeleteRange(t *testing.T) {
	cases := []struct {
		name, code, stmt, want string
	}{
		{"alone on its line", "a\n\tx = 1\nb\n", "x = 1", "a\nb\n"},
		{"last line", "a\n\tx = 1", "x = 1", "a\n"},
		{"inside a function literal", "\tdefer func() { x = 1 }()\n", "x = 1", "\tdefer func() {  }()\n"},
		{"before a comment", "\tx = 1 // why\n", "x = 1", "\t // why\n"},
		{"after code", "\tf(); x = 1\n", "x = 1", "\tf(); \n"},
		{"first line", "x = 1\nb", "x = 1", "b"},
	}

	for _, tc := range cases {
		start := strings.Index(tc.code, tc.stmt)
		got := deleteRange([]byte(tc.code), start, start+len(tc.stmt))
		assert.Equal(t, tc.want, string(got), tc.name)
	}

	assert.Equal(t, "a\nb", string(deleteRange([]byte("a\n\nb"), 2, 2)), "an empty range on an empty line takes the line")

	for _, r := range [][2]int{{2, 1}, {-1, 1}, {0, 10}} {
		assert.Equal(t, "abc", string(deleteRange([]byte("abc"), r[0], r[1])), "an invalid range %v changes nothing", r)
	}
}

func TestOffsetForPos_OutsideTheFileSet(t *testing.T) {
	_, ok := offsetForPos(token.NewFileSet(), token.NoPos)
	assert.False(t, ok)
}

func TestReplaceRange_Bounds(t *testing.T) {
	content := []byte("abcd")

	assert.Equal(t, "xbcd", string(replaceRange(content, 0, 1, "x")), "from the start")
	assert.Equal(t, "abcx", string(replaceRange(content, 3, 4, "x")), "to the end")
	assert.Equal(t, "abcd", string(replaceRange(content, -1, 2, "x")), "a start before the content")
	assert.Equal(t, "abcd", string(replaceRange(content, 3, 2, "x")), "an end before the start")
	assert.Equal(t, "abcd", string(replaceRange(content, 1, 5, "x")), "an end past the content")
}

func TestOpCompiles(t *testing.T) {
	assert.False(t, opCompiles(token.ADD, true, false), "nil takes only == and !=")
	assert.True(t, opCompiles(token.EQL, true, false))
	assert.True(t, opCompiles(token.NEQ, true, false))
	assert.False(t, opCompiles(token.LSS, true, false))
	assert.True(t, opCompiles(token.ADD, false, true), "strings add")
	assert.False(t, opCompiles(token.SUB, false, true))
}
