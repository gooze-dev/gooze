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

func TestGenerateBooleanMutations(t *testing.T) {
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

	source := rpt.Source{Origin: &rpt.File{FullPath: booleanPath}}
	var mutations []m.Mutation

	ast.Inspect(file, func(n ast.Node) bool {
		mutations = append(mutations, GenerateBooleanMutations(n, fset, content, source)...)
		return true
	})

	if len(mutations) != 4 {
		t.Fatalf("expected 4 mutations, got %d", len(mutations))
	}

	expectedFragments := map[string]bool{
		"isValid := false":          false,
		"isComplete := true":        false,
		"checkStatus(false, false)": false,
		"checkStatus(true, true)":   false,
	}

	for i, mutation := range mutations {
		if len(mutation.ID) == 0 {
			t.Fatalf("expected non-empty mutation ID for mutation %d", i)
		}
		if mutation.Type != mgen.Boolean {
			t.Fatalf("expected boolean mutation, got %v", mutation.Type)
		}
		if mutation.Source.Origin == nil || mutation.Source.Origin.FullPath != booleanPath {
			t.Fatalf("unexpected source origin: %+v", mutation.Source.Origin)
		}
		if bytes.Equal(mutation.MutatedCode, content) {
			t.Fatalf("expected mutated code to differ from original")
		}

		mutated := string(mutation.MutatedCode)
		for fragment := range expectedFragments {
			if strings.Contains(mutated, fragment) {
				expectedFragments[fragment] = true
			}
		}
	}

	for fragment, found := range expectedFragments {
		if !found {
			t.Errorf("expected mutated code to contain %q", fragment)
		}
	}
}

func TestIsBooleanLiteral(t *testing.T) {
	tests := []struct {
		name     string
		expected bool
	}{
		{"true", true},
		{"false", true},
		{"True", false},
		{"FALSE", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if result := isBooleanLiteralV2(tt.name); result != tt.expected {
				t.Fatalf("isBooleanLiteralV2(%q) = %v, expected %v", tt.name, result, tt.expected)
			}
		})
	}
}

func TestIsBooleanLiteralV2(t *testing.T) {
	assert.True(t, isBooleanLiteralV2("true"))
	assert.True(t, isBooleanLiteralV2("false"))
	assert.False(t, isBooleanLiteralV2("x"), "sorts after true")
	assert.False(t, isBooleanLiteralV2("ok"))
}
