package adapter

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"gooze.dev/pkg/gooze/internal/domain"
)

func TestExprTypes_ComparisonFacts(t *testing.T) {
	const src = `package p

import (
	"bytes"
	"flag"
	"math"
	"runtime"
	"strings"
	"unicode/utf8"
)

type fakeUint uint16
type fakeInt int

func signed(x int) int { return x }

func f(
	s []int,
	u uint, u8 uint8, u16 uint16, u32 uint32, u64 uint64, up uintptr, b byte,
	i int, i8 int8, i16 int16, i32 int32, i64 int64,
	f64 float64,
	sb *strings.Builder, sr *strings.Reader,
	buf bytes.Buffer, br *bytes.Reader,
	fs *flag.FlagSet,
	fi fakeInt,
) {
	// Unsigned expressions
	_ = u == 0
	_ = u8 == 0
	_ = u16 == 0
	_ = u32 == 0
	_ = u64 == 0
	_ = up == 0
	_ = b == 0
	_ = fi == 0

	// Built-in len/cap
	_ = len(s) == 0
	_ = cap(s) == 0
	_ = signed(i) == 0

	// Standard-library non-negative functions
	_ = strings.Count("a", "b") == 0
	_ = bytes.Count(nil, nil) == 0
	_ = utf8.RuneCount(nil) == 0
	_ = utf8.RuneCountInString("") == 0
	_ = flag.NArg() == 0
	_ = flag.NFlag() == 0
	_ = runtime.NumGoroutine() == 0
	_ = runtime.NumCPU() == 0
	_ = strings.Index("a", "b") == 0

	// Standard-library non-negative methods
	_ = sb.Len() == 0
	_ = sb.Cap() == 0
	_ = sr.Len() == 0
	_ = buf.Len() == 0
	_ = buf.Cap() == 0
	_ = br.Len() == 0
	_ = fs.NArg() == 0
	_ = fs.NFlag() == 0
	_ = bytes.NewBuffer(nil).Len() == 0
	_ = strings.NewReader("").Len() == 0

	// Math type bounds
	_ = i == math.MinInt
	_ = i == math.MaxInt
	_ = i8 == math.MinInt8
	_ = i8 == math.MaxInt8
	_ = i16 == math.MinInt16
	_ = i16 == math.MaxInt16
	_ = i32 == math.MinInt32
	_ = i32 == math.MaxInt32
	_ = i64 == math.MinInt64
	_ = i64 == math.MaxInt64
	_ = math.MinInt64 == i64
	_ = math.MaxInt64 == i64
	_ = u == math.MaxUint
	_ = u8 == math.MaxUint8
	_ = u16 == math.MaxUint16
	_ = u32 == math.MaxUint32
	_ = u64 == math.MaxUint64
	_ = i64 == math.MinInt32
	_ = f64 == math.MaxFloat64
	_ = fi == math.MaxInt
	_ = b == math.MaxUint8
}
`

	dir := writeModule(t, map[string]string{"p.go": src})
	facts := newTestExprTypes(t).ComparisonFacts(context.Background(), filepath.Join(dir, "p.go"))

	// Unsigned types
	for _, expr := range []string{"u == 0", "u8 == 0", "u16 == 0", "u32 == 0", "u64 == 0", "up == 0", "b == 0"} {
		lhs := expr[:len(expr)-len(" == 0")]
		assert.True(t, facts.NonNegative[spanIn(t, src, expr, lhs)], "unsigned %s", lhs)
	}
	assert.False(t, facts.NonNegative[spanIn(t, src, "fi == 0", "fi")], "signed defined type")

	// Built-in len/cap are not flagged as shadowed
	for _, expr := range []string{"len(s)", "cap(s)"} {
		assert.False(t, facts.ShadowedLenCap[spanOf(t, src, expr)], "builtin %s", expr)
	}
	assert.False(t, facts.ShadowedLenCap[spanOf(t, src, "signed(i)")])
	assert.False(t, facts.NonNegative[spanOf(t, src, "signed(i)")])

	// Every nonNegativeFuncs and nonNegativeMethods entry
	for _, call := range []string{
		`strings.Count("a", "b")`,
		`bytes.Count(nil, nil)`,
		`utf8.RuneCount(nil)`,
		`utf8.RuneCountInString("")`,
		`flag.NArg()`,
		`flag.NFlag()`,
		`runtime.NumGoroutine()`,
		`runtime.NumCPU()`,
		`sb.Len()`,
		`sb.Cap()`,
		`sr.Len()`,
		`buf.Len()`,
		`buf.Cap()`,
		`br.Len()`,
		`fs.NArg()`,
		`fs.NFlag()`,
		`bytes.NewBuffer(nil).Len()`,
		`strings.NewReader("").Len()`,
	} {
		assert.True(t, facts.NonNegative[spanOf(t, src, call)], "stdlib %s", call)
	}
	assert.False(t, facts.NonNegative[spanOf(t, src, `strings.Index("a", "b")`)])

	// Type bounds
	for _, tc := range []struct {
		expr string
		want domain.BoundKind
	}{
		{"i == math.MinInt", domain.BoundLess},
		{"i == math.MaxInt", domain.BoundGreater},
		{"i8 == math.MinInt8", domain.BoundLess},
		{"i8 == math.MaxInt8", domain.BoundGreater},
		{"i16 == math.MinInt16", domain.BoundLess},
		{"i16 == math.MaxInt16", domain.BoundGreater},
		{"i32 == math.MinInt32", domain.BoundLess},
		{"i32 == math.MaxInt32", domain.BoundGreater},
		{"i64 == math.MinInt64", domain.BoundLess},
		{"i64 == math.MaxInt64", domain.BoundGreater},
		{"math.MinInt64 == i64", domain.BoundGreater},
		{"math.MaxInt64 == i64", domain.BoundLess},
		{"u == math.MaxUint", domain.BoundGreater},
		{"u8 == math.MaxUint8", domain.BoundGreater},
		{"u16 == math.MaxUint16", domain.BoundGreater},
		{"u32 == math.MaxUint32", domain.BoundGreater},
		{"u64 == math.MaxUint64", domain.BoundGreater},
		{"i64 == math.MinInt32", domain.BoundNone},
		{"f64 == math.MaxFloat64", domain.BoundNone},
		{"fi == math.MaxInt", domain.BoundNone},
		{"b == math.MaxUint8", domain.BoundNone},
	} {
		assert.Equal(t, tc.want, facts.TypeBounds[spanOf(t, src, tc.expr)], tc.expr)
	}
}

func TestExprTypes_ComparisonFacts_CrossFileShadowedLen(t *testing.T) {
	const shadow = `package p

func len(xs []int) int { return -1 }
func cap() int { return -1 }
`
	const caller = `package p

func f(s []int) bool {
	return len(s) > 0 && cap() > 0
}
`

	dir := writeModule(t, map[string]string{"shadow.go": shadow, "caller.go": caller})
	facts := newTestExprTypes(t).ComparisonFacts(context.Background(), filepath.Join(dir, "caller.go"))

	assert.True(t, facts.ShadowedLenCap[spanOf(t, caller, "len(s)")], "cross-file shadowed len is recorded")
	assert.False(t, facts.NonNegative[spanOf(t, caller, "len(s)")], "cross-file shadowed len may be negative")
	assert.True(t, facts.ShadowedLenCap[spanOf(t, caller, "cap()")], "cross-file shadowed cap is recorded")
	assert.False(t, facts.NonNegative[spanOf(t, caller, "cap()")], "cross-file shadowed cap may be negative")
}

func TestExprTypes_ComparisonFacts_LocalShadowedMathAndNonStdlibMethod(t *testing.T) {
	const src = `package p

import "flag"

type s struct {
	fn func() int
}

func (s) Len() int { return -1 }

func f(v int64, err error, iface interface{ Len() int }) bool {
	math := struct{ MinInt64 int64 }{}
	var x s
	_ = err.Error()
	return v == math.MinInt64 &&
		flag.ContinueOnError == 0 &&
		min(v, 1) > 0 &&
		x.Len() > 0 &&
		x.fn() > 0 &&
		iface.Len() > 0 &&
		func() int { return 0 }() > 0
}
`

	dir := writeModule(t, map[string]string{"p.go": src})
	facts := newTestExprTypes(t).ComparisonFacts(context.Background(), filepath.Join(dir, "p.go"))

	assert.Equal(t, domain.BoundNone, facts.TypeBounds[spanOf(t, src, "v == math.MinInt64")])
	assert.Equal(t, domain.BoundNone, facts.TypeBounds[spanOf(t, src, "flag.ContinueOnError == 0")])
	assert.False(t, facts.ShadowedLenCap[spanOf(t, src, "min(v, 1)")])
	assert.False(t, facts.NonNegative[spanOf(t, src, "min(v, 1)")])
	assert.False(t, facts.NonNegative[spanOf(t, src, "x.Len()")])
	assert.False(t, facts.NonNegative[spanOf(t, src, "x.fn()")])
	assert.False(t, facts.NonNegative[spanOf(t, src, "iface.Len()")])
	assert.False(t, facts.NonNegative[spanOf(t, src, "err.Error()")])
	assert.False(t, facts.NonNegative[spanOf(t, src, "func() int { return 0 }()")])
}
