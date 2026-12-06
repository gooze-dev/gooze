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

	m "gooze.dev/pkg/gooze/internal/model"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestGenerateArithmeticMutations(t *testing.T) {
	basicPath := filepath.Join("..", "..", "..", "testdata", "examples", "basic", "main.go")
	content, err := os.ReadFile(basicPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", basicPath, err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, basicPath, content, parser.ParseComments)
	if err != nil {
		t.Fatalf("failed to parse source %s: %v", basicPath, err)
	}

	source := rpt.Source{Origin: &rpt.File{FullPath: basicPath}}
	var mutations []m.Mutation

	ast.Inspect(file, func(n ast.Node) bool {
		mutations = append(mutations, GenerateArithmeticMutations(n, fset, content, source)...)
		return true
	})

	if len(mutations) != 4 {
		t.Fatalf("expected 4 mutations, got %d", len(mutations))
	}

	expectedOps := map[string]bool{"-": false, "*": false, "/": false, "%": false}
	for _, mutation := range mutations {
		if len(mutation.ID) == 0 {
			t.Fatalf("expected non-empty mutation ID")
		}
		if mutation.Type != mgen.Arithmetic {
			t.Fatalf("expected arithmetic mutation, got %v", mutation.Type)
		}
		if mutation.Source.Origin == nil || mutation.Source.Origin.FullPath != basicPath {
			t.Fatalf("unexpected source origin: %+v", mutation.Source.Origin)
		}
		if bytes.Equal(mutation.MutatedCode, content) {
			t.Fatalf("expected mutated code to differ from original")
		}

		mutated := string(mutation.MutatedCode)
		for op := range expectedOps {
			if strings.Contains(mutated, "3"+op+"5") {
				expectedOps[op] = true
			}
		}
	}

	for op, found := range expectedOps {
		if !found {
			t.Errorf("expected mutation to %s, but not found", op)
		}
	}
}

func TestIsArithmeticOp(t *testing.T) {
	tests := []struct {
		op       token.Token
		expected bool
	}{
		{token.ADD, true},
		{token.SUB, true},
		{token.MUL, true},
		{token.QUO, true},
		{token.REM, true},
		{token.EQL, false},
		{token.LSS, false},
		{token.GTR, false},
		{token.ILLEGAL, false},
	}

	for _, tt := range tests {
		t.Run(tt.op.String(), func(t *testing.T) {
			if result := isArithmeticOp(tt.op); result != tt.expected {
				t.Fatalf("isArithmeticOp(%v) = %v, expected %v", tt.op, result, tt.expected)
			}
		})
	}
}

func TestGetArithmeticAlternatives(t *testing.T) {
	assert.Equal(t, []token.Token{token.ADD, token.SUB, token.MUL, token.QUO}, getArithmeticAlternatives(token.REM), "% is the last of them")
	assert.Equal(t, []token.Token{token.SUB, token.MUL, token.QUO, token.REM}, getArithmeticAlternatives(token.ADD))
}
