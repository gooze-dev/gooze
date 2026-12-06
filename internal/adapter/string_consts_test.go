package adapter

import (
	"context"
	"go/constant"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"gooze.dev/pkg/gooze/internal/domain"
)

const constsSrc = `package p

type Kind string

const (
	sep   = "/"
	alias = sep
	greet = "hi"
	pre   = "pre"
	n     = len("xyz")
	none  = ""
	KNone Kind = ""

	quote  = len("rs")
	cut    = "uv"
	at     = "wx"
	c1, c2 = "c", "d"
	c3, c4
)

var (
	first = alias[0]
	nArr  [n]int
	arr   [len("abc")+1]int
	m     = map[string]int{none: 0, "y": 1}
	s     = ("de")[1:]
)

func Div(x int) int { return x / len("ab") }

func Cut(n int) (string, byte) { return cut[:n], at[n] }

func Quote(s string) string { return s[quote:] }

func Mul(x int) int { return x * len("cd") }

func And(x int) int { return x & len("ef") }

func (Kind) size(string) int { return 1 }

func count(string) int { return 1 }

func Calls(x int, v string) (int, byte) { return x / KNone.size("ij") / count("kl"), (v + "q")[0] }

func Of(k Kind, v string) int {
	switch k {
	case KNone:
		return 0
	}

	return len(greet) + len(v[len(pre):])
}
`

func TestExprTypes_FixedStrings(t *testing.T) {
	dir := writeModule(t, map[string]string{"p.go": constsSrc})
	fixed := newTestExprTypes(t).FixedStrings(context.Background(), filepath.Join(dir, "p.go"))

	for _, lit := range []string{`"/"`, `"xyz"`, `"abc"`, `"de"`, `"ab"`} {
		assert.True(t, fixed[spanOf(t, constsSrc, lit)], lit)
	}

	for _, lit := range []string{`"hi"`, `"pre"`, `"cd"`, `"y"`, `"ef"`, `"ij"`, `"kl"`, `"q"`, `"c"`, `"d"`, `"uv"`, `"wx"`, `"rs"`} {
		assert.False(t, fixed[spanOf(t, constsSrc, lit)], lit)
	}

	assert.Len(t, fixed, 5)
}

func TestExprTypes_ConstantValues(t *testing.T) {
	dir := writeModule(t, map[string]string{"p.go": constsSrc})
	values := newTestExprTypes(t).ConstantValues(context.Background(), filepath.Join(dir, "p.go"))

	assert.Equal(t, map[domain.Span]constant.Value{
		spanIn(t, constsSrc, "{none:", "none"):      constant.MakeString(""),
		spanIn(t, constsSrc, "case KNone", "KNone"): constant.MakeString(""),
	}, values, "the literal key \"y\" is read from its text")
}
