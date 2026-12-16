package domain_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gooze.dev/pkg/gooze/internal/adapter"
	"gooze.dev/pkg/gooze/internal/domain"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

// rangeKeysSrc is the case of #123: a range key compared with 0 and with
// len-1 of the slice it ranges over.
const rangeKeysSrc = `package p

func Join(paragraphs []string, counts map[int]int) string {
	out := ""
	for i, para := range paragraphs {
		if i == 0 {
			out += para
		}
		if i < len(paragraphs)-1 {
			out += "\n"
		}
	}
	for k := range counts {
		if k == 0 {
			out += "zero"
		}
	}
	return out
}
`

// mutatedConditions returns the conditions of the if statements on lines the
// mutations change.
func mutatedConditions(t *testing.T, withTypes bool) []string {
	t.Helper()

	var conditions []string

	for _, mutation := range streamWithTypes(t, rangeKeysSrc, withTypes, mgen.Comparison) {
		line := strings.Split(string(mutation.MutatedCode), "\n")[mutation.Line-1]
		conditions = append(conditions, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "if "), " {"))
	}

	return conditions
}

func TestMutagen_RangeKeysGetNoEquivalentComparisonMutants(t *testing.T) {
	withTypes := mutatedConditions(t, true)

	assert.NotContains(t, withTypes, "i <= 0", "a slice's key is never negative")
	assert.NotContains(t, withTypes, "i != len(paragraphs)-1", "nor reaches its length")
	assert.Contains(t, withTypes, "i >= 0")
	assert.Contains(t, withTypes, "k <= 0", "a map's key can be negative")

	without := mutatedConditions(t, false)

	assert.Contains(t, without, "i <= 0", "without type information every mutant stays")
	assert.Contains(t, without, "i != len(paragraphs)-1")
}

func TestMutagen_ComparisonFactsWithTypes(t *testing.T) {
	const src = `package p

import (
	"math"
	"strings"
)

func Check(u uint, v int64, s string) bool {
	if u == 0 {
		return true
	}
	if strings.Count(s, "a") > 0 {
		return true
	}
	if v == math.MinInt64 {
		return true
	}
	if v == math.MaxInt64 {
		return true
	}
	return false
}
`

	var conditions []string

	for _, mutation := range streamWithTypes(t, src, true, mgen.Comparison) {
		line := strings.Split(string(mutation.MutatedCode), "\n")[mutation.Line-1]
		conditions = append(conditions, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "if "), " {"))
	}

	assert.NotContains(t, conditions, "u <= 0")
	assert.NotContains(t, conditions, `strings.Count(s, "a") != 0`)
	assert.NotContains(t, conditions, "v <= math.MinInt64")
	assert.NotContains(t, conditions, "v >= math.MaxInt64")
}

func TestMutagen_CrossFileShadowedLenKeepsAllMutants(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "shadow.go"), []byte("package p\n\nfunc len(xs []int) int { return -1 }\n"), 0o600))

	callerPath := filepath.Join(dir, "caller.go")
	require.NoError(t, os.WriteFile(callerPath, []byte("package p\n\nfunc Check(s []int) bool {\n\tif len(s) > 0 {\n\t\treturn true\n\t}\n\treturn false\n}\n"), 0o600))

	exprTypes := adapter.NewExprTypes()
	exprTypes.SetBuildEnv([]string{"GOCACHE=" + t.TempDir()})
	mg := domain.NewMutagen(adapter.NewLocalGoFileAdapter(), adapter.NewLocalSourceFSAdapter(), adapter.NewUnifiedDiffer(), domain.WithExprTypes(exprTypes))

	muts, err := mg.GenerateMutation(context.Background(), makeSourceV2(t, callerPath), mgen.Comparison)
	require.NoError(t, err)

	var conditions []string
	for _, mutation := range muts {
		line := strings.Split(string(mutation.MutatedCode), "\n")[mutation.Line-1]
		conditions = append(conditions, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "if "), " {"))
	}

	assert.Contains(t, conditions, "len(s) != 0", "cross-file shadowed len(s) may be negative")
}
