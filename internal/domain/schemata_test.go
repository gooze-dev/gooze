package domain

import (
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	m "gooze.dev/pkg/gooze/internal/model"
)

func TestBuildFileSchemata_RewritesEligibleFunctionsAndSkipsUnsupported(t *testing.T) {
	original := []byte(`package sample

const pkgConst = 1

func Add(a, b int) int { return a + b }

func WithLabel(xs []int) int {
outer:
	for _, x := range xs {
		if x > 0 {
			break outer
		}
	}
	return 0
}
`)

	mutConst := m.Mutation{
		ID:          "m-const",
		MutatedCode: []byte(strings.Replace(string(original), "pkgConst = 1", "pkgConst = 0", 1)),
	}
	mutAddSub := m.Mutation{
		ID:          "m-sub",
		MutatedCode: []byte(strings.Replace(string(original), "a + b", "a - b", 1)),
	}
	mutAddMul := m.Mutation{
		ID:          "m-mul",
		MutatedCode: []byte(strings.Replace(string(original), "a + b", "a * b", 1)),
	}
	mutLabel := m.Mutation{
		ID:          "m-label",
		MutatedCode: []byte(strings.Replace(string(original), "x > 0", "x >= 0", 1)),
	}

	pkgName, code, ranges, err := buildFileSchemata(original, testEditsFromMutations(original, []m.Mutation{mutConst, mutAddSub, mutAddMul, mutLabel}), nil)
	require.NoError(t, err)

	included := map[string]bool{}
	for _, r := range ranges {
		included[r.id] = true
	}

	assert.Equal(t, "sample", pkgName)
	assert.True(t, included["m-sub"])
	assert.True(t, included["m-mul"])
	assert.False(t, included["m-const"])
	assert.False(t, included["m-label"])

	// Rewritten file must parse cleanly as valid Go.
	fset := token.NewFileSet()
	_, parseErr := parser.ParseFile(fset, "sample.go", code, 0)
	require.NoError(t, parseErr, "rewritten code:\n%s", string(code))

	// Offending line mapping identifies the right mutant case.
	require.Len(t, ranges, 2)
	offending := offendingMutants("sample.go:"+strconv.Itoa(ranges[1].start)+":5: invalid op", map[string][]mutantLineRange{
		"sample.go": ranges,
	})
	assert.Equal(t, map[string]bool{ranges[1].id: true}, offending)
}

func testEditsFromMutations(original []byte, mutations []m.Mutation) []mutantEdit {
	edits := make([]mutantEdit, 0, len(mutations))
	for _, mut := range mutations {
		start, end, repl, ok := diffRange(original, mut.MutatedCode)
		if !ok {
			continue
		}

		edits = append(edits, mutantEdit{id: mut.ID, start: start, end: end, repl: repl})
	}

	return edits
}
