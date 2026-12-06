package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gooze.dev/pkg/gooze/internal/domain"
)

const callsSrc = `package p

import (
	"context"
	"io"
	"strconv"
	"time"
)

type repo struct{}

func (repo) Move(from, to string) {}
func (repo) Count(ctx context.Context, owner int) int { return owner }

func Use(ctx context.Context, r repo, a, b string, id int, xs []int, pt point, cancel context.CancelFunc) int {
	r.Move(a, b)
	r.Move(a, a)
	copy(xs, xs)
	_ = string(a)
	n := r.Count(ctx, id)
	n = r.Count(ctx, id+1)
	_ = strconv.Itoa(n)
	r.Move(a, "fixed")
	sum(1, 2)
	sum(xs...)
	first(xs, n)
	pair(two())
	_ = r.Count(ctx, n)
	_ = mk("boom")
	tag(a, n, id)
	sum(1, 1)
	both(n, a)
	r.Move(b, a)
	at(pt, id)
	n += r.Count(ctx, id)
	n, id = r.Count(ctx, n), 3
	only := id * 2
	n = double(only)
	pt = makePoint()
	hook(Context(nil), cancel)
	_ = first[int](xs, n)
	wrap(errBad)
	hook(myCtx, cancel)
	delay(wait)
	var small int8
	small = scale(small, 2)
	_ = maxOf(id, n)
	report(w, a)
	equalish(a, b)
	_ = sumSlices([]int{1}, []int{2})
	consume(rd, a)
	tag(a)
	fv(a, b)

	return n
}

func sum(ns ...int) int { return len(ns) }

func first[T any](items []T, n int) T { return items[n] }

func two() (int, int) { return 1, 2 }

func pair(a, b int) int { return a + b }

func tag(label string, ns ...int) {}

func mk(s string) string { return s }

func both(x, y any) {}

type point struct{ x int }

func at(p point, n int) {}

func double(n int) int { return 2 * n }

func makePoint() point { return point{} }

type Context interface{}

func hook(c Context, cancel context.CancelFunc) {}

var errBad error

var myCtx Context

var wait = time.Second

func delay(d time.Duration) {}

func scale[T any](a T, b int8) T { return a }

func maxOf[T int | float64](a, b T) T { return a }

func report(w io.Writer, msg string) {}

var w io.Writer

func equalish(a, b string) {}

func sumSlices(a, b []int) int { return len(a) + len(b) }

func consume(r io.Reader, name string) {}

var rd io.Reader

var fv = func(x, y string) {}

func wrap(err error) {}
`

func TestExprTypes_CallFacts(t *testing.T) {
	facts := newTestExprTypes(t).CallFacts(context.Background(), filepath.Join(writeModule(t, map[string]string{"p.go": callsSrc}), "p.go"))

	at := func(expr string) domain.Span {
		start := strings.Index(callsSrc, expr)
		return domain.Span{Start: start, End: start + len(expr)}
	}
	text := func(span domain.Span) string { return callsSrc[span.Start:span.End] }

	move := facts[at("r.Move(a, b)")]
	assert.True(t, move.HasSwap)
	assert.Equal(t, [2]string{"a", "b"}, [2]string{text(move.Swap[0]), text(move.Swap[1])})
	assert.Equal(t, `""`, move.ZeroCode)
	assert.Equal(t, "a", text(move.Zero))

	same := facts[at("r.Move(a, a)")]
	assert.False(t, same.HasSwap, "the same argument twice")

	assert.NotContains(t, facts, at("copy(xs, xs)"), "a builtin")
	assert.NotContains(t, facts, at("string(a)"), "a conversion")

	count := facts[at("r.Count(ctx, id)")]
	assert.Equal(t, "0", count.ZeroCode, "not the context")
	assert.Equal(t, "id", text(count.Zero))
	assert.Empty(t, count.Result, ":= would take the zero's type")

	assert.Equal(t, "0", facts[at("r.Count(ctx, id+1)")].Result, "= keeps n's type")

	assert.Equal(t, "a", text(facts[at(`r.Move(a, "fixed")`)].Zero))
	assert.Empty(t, facts[at(`mk("boom")`)].ZeroCode, "a string literal: strings")
	assert.Empty(t, facts[at("sum(1, 2)")].ZeroCode, "literals: numbers")
	assert.True(t, facts[at("sum(1, 2)")].HasSwap, "variadic arguments of one type")
	assert.NotContains(t, facts, at("sum(xs...)"), "a spread slice")
	assert.Empty(t, facts[at("first(xs, n)")].ZeroCode, "nil for xs leaves T to infer")
	assert.NotContains(t, facts, at("pair(two())"), "two results passed as two arguments")
	assert.Empty(t, facts[at("r.Count(ctx, n)")].Result, "_ has no type, and nothing reads it")

	tagged := facts[at("tag(a, n, id)")]
	assert.Equal(t, `""`, tagged.ZeroCode, "label is a string, not a variadic int")
	assert.Equal(t, [2]string{"n", "id"}, [2]string{text(tagged.Swap[0]), text(tagged.Swap[1])}, "two variadic ints")

	assert.NotContains(t, facts, at("sum(1, 1)"), "nothing to swap or zero")
	assert.False(t, facts[at("both(n, a)")].HasSwap, "an int and a string, though both are any")
	assert.True(t, facts[at("r.Move(b, a)")].HasSwap)
	assert.Equal(t, "id", text(facts[at("at(pt, id)")].Zero), "a struct has no zero literal, the next argument is made zero")
	inside := func(around, expr string) domain.Span {
		start := strings.Index(callsSrc, around) + strings.Index(around, expr)
		return domain.Span{Start: start, End: start + len(expr)}
	}
	assert.Empty(t, facts[inside("n += r.Count(ctx, id)", "r.Count(ctx, id)")].Result, "a compound assignment")
	assert.Equal(t, "0", facts[inside("r.Count(ctx, n), 3", "r.Count(ctx, n)")].Result, "each value of n, id = f(), 3 pairs with its variable")
	assert.Equal(t, "nil", facts[at("wrap(errBad)")].ZeroCode, "an error, a type without a package")
	assert.Equal(t, "myCtx", text(facts[at("hook(myCtx, cancel)")].Zero), "a Context of another package is no context.Context")
	assert.Equal(t, "0", facts[at("delay(wait)")].ZeroCode, "a time.Duration is no context.Context")
	assert.False(t, facts[at("scale(small, 2)")].HasSwap, "a T and an int8: swapped, 2 would make T int")
	assert.True(t, facts[at("maxOf(id, n)")].HasSwap, "two T")
	assert.Equal(t, "a", text(facts[at("report(w, a)")].Zero), "a nil writer only panics: the message is made zero")
	assert.True(t, facts[at("equalish(a, b)")].HasSwap)
	assert.True(t, facts[at("sumSlices([]int{1}, []int{2})")].HasSwap, "composite literals that differ")
	assert.Equal(t, "a", text(facts[at("consume(rd, a)")].Zero), "a nil reader only panics")
	assert.Equal(t, `""`, facts[at("tag(a)")].ZeroCode, "a variadic call without variadic arguments")
	assert.True(t, facts[at("fv(a, b)")].HasSwap, "a call of a function variable")
	assert.NotContains(t, facts, at("double(only)"), "only's only read")
	assert.NotContains(t, facts, at("makePoint()"), "a struct result")

	hooked := facts[at("hook(Context(nil), cancel)")]
	assert.Equal(t, "cancel", text(hooked.Zero), "a CancelFunc is no context; Context(nil) is zero already")
	assert.Empty(t, facts[at("first[int](xs, n)")].ZeroCode, "an explicit instance of a generic function")
}

func TestExprTypes_CallFactsOfACallWithTooManyArguments(t *testing.T) {
	src := "package p\n\nfunc two(a, b int) {}\n\nfunc tag(s, t string, ns ...int) {}\n\nfunc F(x int, a string) {\n\ttwo(1, 1, x)\n\ttwo(x)\n\ttag(a)\n}\n"

	var facts map[domain.Span]domain.CallFact

	assert.NotPanics(t, func() {
		facts = newTestExprTypes(t).CallFacts(context.Background(), filepath.Join(writeModule(t, map[string]string{"p.go": src}), "p.go"))
	})

	start := strings.Index(src, "two(x)")
	assert.NotContains(t, facts, domain.Span{Start: start, End: start + len("two(x)")}, "too few arguments")

	start = strings.Index(src, "tag(a)")
	assert.NotContains(t, facts, domain.Span{Start: start, End: start + len("tag(a)")}, "too few for a variadic function")
}

func TestSymmetric(t *testing.T) {
	for _, name := range []string{"Swap", "Max", "Min", "Equal", "EqualFold", "DeepEqual", "Hypot"} {
		assert.True(t, symmetric[name], name)
	}

	assert.False(t, symmetric["Move"])
}

func TestExprTypes_CallFactsOfAQualifiedGenericCall(t *testing.T) {
	lib := "package lib\n\nfunc Second[A, B any](a A, b B) B { return b }\n"
	src := "package p\n\nimport \"example.com/p/lib\"\n\nfunc F(x int8) int8 {\n\tvar r int8\n\tr = lib.Second[int8](2, x)\n\n\treturn r\n}\n"

	dir := writeModule(t, map[string]string{"p.go": src})
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "lib"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "lib.go"), []byte(lib), 0o600))

	facts := newTestExprTypes(t).CallFacts(context.Background(), filepath.Join(dir, "p.go"))

	start := strings.Index(src, "lib.Second[int8](2, x)")
	assert.False(t, facts[domain.Span{Start: start, End: start + len("lib.Second[int8](2, x)")}].HasSwap, "B would be inferred from 2")
}
