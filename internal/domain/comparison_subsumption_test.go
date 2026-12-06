package domain_test

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

func TestMutagen_ComparisonSubsumesOnlyIntegersAndStrings(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		want []string
	}{
		"integers": {
			"package p\n\nfunc Less(a, b int) bool {\n\treturn a < b\n}\n",
			[]string{"return a != b", "return a <= b"},
		},
		"strings": {
			"package p\n\nfunc Less(a, b string) bool {\n\treturn a < b\n}\n",
			[]string{"return a != b", "return a <= b"},
		},
		// NaN is a fourth outcome, on which only != holds.
		"floats": {
			"package p\n\nfunc Less(a, b float64) bool {\n\treturn a < b\n}\n",
			[]string{"return a != b", "return a <= b", "return a == b", "return a > b", "return a >= b"},
		},
		// The type check may not know the terms have no order.
		"type parameter": {
			"package p\n\ntype A struct{}\n\ntype B struct{}\n\nfunc Same[T *A | *B](p, q T) bool {\n\treturn p == q\n}\n",
			[]string{"return p != q", "return p < q", "return p <= q", "return p > q", "return p >= q"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.ElementsMatch(t, tc.want, mutatedLineTexts(streamWithTypes(t, tc.src, true, mgen.Comparison)))
		})
	}
}

func TestMutagen_LogsTheComparisonMutantsSubsumptionLeavesOut(t *testing.T) {
	var logs bytes.Buffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	streamWithTypes(t, "package p\n\nfunc Less(a, b int) bool {\n\treturn a < b\n}\n", true, mgen.Comparison)

	assert.Contains(t, logs.String(), `msg="Left out comparison mutants that others subsume"`)
	assert.Contains(t, logs.String(), "count=3")
}
