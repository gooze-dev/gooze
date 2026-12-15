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

	res, err := buildFileSchemata(original, testEditsFromMutations(original, []m.Mutation{mutConst, mutAddSub, mutAddMul, mutLabel}), nil)
	require.NoError(t, err)

	assert.Equal(t, "sample", res.pkgName)
	assert.True(t, res.included["m-sub"])
	assert.True(t, res.included["m-mul"])
	assert.False(t, res.included["m-const"])
	assert.False(t, res.included["m-label"])

	// Rewritten file must parse cleanly as valid Go.
	fset := token.NewFileSet()
	_, parseErr := parser.ParseFile(fset, "sample.go", res.code, 0)
	require.NoError(t, parseErr, "rewritten code:\n%s", string(res.code))

	// Offending line mapping identifies the right mutant case.
	require.Len(t, res.ranges, 2)
	offending := offendingMutants("sample.go:"+strconv.Itoa(res.ranges[1].startLine)+":5: invalid op", map[string][]mutantLineRange{
		"sample.go": res.ranges,
	})
	assert.Equal(t, map[string]bool{res.ranges[1].id: true}, offending)
}

func testEditsFromMutations(original []byte, mutations []m.Mutation) []mutantEdit {
	edits := make([]mutantEdit, 0, len(mutations))
	for _, mut := range mutations {
		origStart, origEnd, replacement, ok := diffRange(original, mut.MutatedCode)
		if !ok {
			continue
		}

		edits = append(edits, mutantEdit{
			id:          mut.ID,
			origStart:   origStart,
			origEnd:     origEnd,
			replacement: replacement,
		})
	}

	return edits
}
