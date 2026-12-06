package adapter

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gooze.dev/pkg/gooze/internal/domain"
)

const returnsSrc = `package p

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

var wait = time.Second

type id int

type myErr string

func (e myErr) Error() string { return string(e) }

type node struct{ next *node }

const maxRetries = 3

var errEmpty = errors.New("empty")

func Err(err error) error { return err }
func Wrapped() (int, error) { n := 2; _ = n; return n, errors.New("e") }
func Named(i id) id { return i }
func Text(s string) string { return s }
func Lit() string { return "text" }
func Empty() string { return "" }
func Flag(b bool) bool { return b }
func Const() int { return 5 }
func Retries() int { return maxRetries }
func True() bool { return true }
func Ptr(n *node) *node { return n }
func Slice(s []int) []int { return s }
func Map(m map[int]int) map[int]int { return m }
func Chan(c chan int) chan int { return c }
func Fn(f func()) func() { return f }
func Any(v any) any { return v }
func Raw(p unsafe.Pointer) unsafe.Pointer { return p }
func Nil() error { return nil }
func TypedNil() []int { return []int(nil) }
func AsError(s string) error { return myErr(s) }
func Struct(n node) node { return n }
func Array(a [2]int) [2]int { return a }
func Generic[T any](v T) T { return v }
func Aliased[T any](v T) T { type A = T; var a A = v; return a }
func Pair() (int, error) { return Wrapped() }
func Bare() (n int) { n = 1; return }
func NamedResult() (n int) { n = 4; return n + 1 }
func Counter() int { n := 2; n++; return n }
func Assigned() int { n := 2; n = 3; return n }
func Ranged(s []int) int { var i int; for i = range s { }; return i }
func Pkg() string { return strings.ToUpper("a") }
var limit = 3
func Limit() int { return limit }
func helper() int { return 1 }
func Call() int { return helper() }
func Fact(n int) int { if n < 2 { return 1 }; return Fact(n - 1) }
func Clos(x int) func() int { return func() int { return x } }
const on, off, neg = true, false, -2
func On() bool { return on }
func Off() bool { return off }
func Neg() int { return neg }
func Sum() int { s := 0; s += 2; return s }
func Redeclared(s string) (int, error) { n, err := strconv.Atoi(s); _ = n; m, err := strconv.Atoi(s); _ = m; return m, err }
func next(n *node) *node { if n == nil { return nil }; return next(n.next) }
var handler = func(n int) int { return n }
func noBody() int
func each(f func(rune) rune, s string) string { return s }
func Title(s string) string { prev := ' '; return each(func(r rune) rune { if prev == ' ' { prev = r }; return r }, s) }
`

// dotSrc uses strings only through a dot import, and time's String method
// through a value of the other file, which doesn't use the dot import.
const dotSrc = `package p

import (
	. "strings"
	. "time"
)

func Up(s string) string { return ToUpper(s) }
func Wait() string { return wait.String() }
func Clock() any { return Now() }
`

func TestExprTypes_ReturnZeros(t *testing.T) {
	dir := writeModule(t, map[string]string{"p.go": returnsSrc, "dot.go": dotSrc})
	types := newTestExprTypes(t)
	zeros := types.ReturnZeros(context.Background(), filepath.Join(dir, "p.go"))

	zero := func(fn string, nth int) string { return zeros[lastResultSpans(t, returnsSrc, fn)[nth]] }

	for fn, want := range map[string]string{
		"Err": "nil", "Named": "0", "Text": `""`, "Lit": `""`, "Flag": "false", "Ptr": "nil", "Slice": "nil",
		"Map": "nil", "Chan": "nil", "Fn": "nil", "Any": "nil", "Raw": "nil",
		"Retries":     "0",
		"AsError":     "nil",
		"NamedResult": "0",
		"Counter":     "0",
		"Limit":       "0",
		"Call":        "0",
		"On":          "false",
		"Neg":         "0",
		"Sum":         "0",
		"next":        "nil",
	} {
		assert.Equal(t, want, zero(fn, 0), fn)
	}

	assert.Equal(t, "0", zero("Wrapped", 0))
	assert.Equal(t, "0", zero("Redeclared", 0))
	assert.NotContains(t, zeros, lastResultSpans(t, returnsSrc, "Redeclared")[1], "err's only read: := redeclaring it doesn't read it")

	handler := strings.Index(returnsSrc, "var handler")
	handler += strings.Index(returnsSrc[handler:], "return n }")
	assert.Equal(t, "0", zeros[domain.Span{Start: handler + len("return "), End: handler + len("return n")}], "a package-level function literal")
	assert.Equal(t, "nil", zero("Wrapped", 1))

	for fn, why := range map[string]string{
		"Empty": "zero already", "Nil": "zero already", "TypedNil": "a conversion of nil",
		"Const": "a literal: numbers", "True": "a literal: boolean", "Fact": "a recursive call: loop",
		"Struct": "no zero literal", "Array": "no zero literal", "Generic": "a type parameter", "Aliased": "an alias of a type parameter",
		"Assigned": "an assignment doesn't read n", "Ranged": "a range with = doesn't read i",
		"Pkg": "the import's only use", "Off": "zero already",
	} {
		assert.NotContains(t, zeros, lastResultSpans(t, returnsSrc, fn)[0], "%s: %s", fn, why)
	}

	closure := strings.Index(returnsSrc, "func() int { return x }")
	assert.Equal(t, "nil", zeros[domain.Span{Start: closure, End: closure + len("func() int { return x }")}], "a returned closure")

	inner := strings.Index(returnsSrc, "return x }")
	assert.Equal(t, "0", zeros[domain.Span{Start: inner + len("return "), End: inner + len("return x")}], "a return in a closure")
	assert.NotContains(t, zeros, lastResultSpans(t, returnsSrc, "Pair")[0], "several results of a call")
	assert.NotContains(t, zeros, lastResultSpans(t, returnsSrc, "Fact")[0])

	title := strings.Index(returnsSrc, "each(func(r rune)")
	titleEnd := title + strings.Index(returnsSrc[title:], ", s)") + len(", s)")
	assert.NotContains(t, zeros, domain.Span{Start: title, End: titleEnd}, "prev's only read, beside its writes, is in the closure")

	dotZeros := types.ReturnZeros(context.Background(), filepath.Join(dir, "dot.go"))
	assert.NotContains(t, dotZeros, lastResultSpans(t, dotSrc, "Up")[0], "the dot import's only use")
	assert.NotContains(t, dotZeros, lastResultSpans(t, dotSrc, "Clock")[0], "a method name doesn't use the dot import")
}

// lastResultSpans returns the spans of the results of the last return
// statement of function fn in src, a one-line function.
func lastResultSpans(t *testing.T, src, fn string) []domain.Span {
	t.Helper()

	start := strings.Index(src, "func "+fn+"(")
	if start < 0 {
		start = strings.Index(src, "func "+fn+"[")
	}

	require.GreaterOrEqual(t, start, 0, fn)

	line := start + strings.Index(src[start:], "\n")
	ret := start + strings.LastIndex(src[start:line], "return ") + len("return ")
	end := line - len(" }")

	var spans []domain.Span

	for offset, result := ret, src[ret:end]; ; {
		comma := strings.Index(result, ", ")
		if comma < 0 {
			return append(spans, domain.Span{Start: offset, End: offset + len(result)})
		}

		spans = append(spans, domain.Span{Start: offset, End: offset + comma})
		offset, result = offset+comma+2, result[comma+2:]
	}
}
