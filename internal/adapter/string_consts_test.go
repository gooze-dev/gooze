package adapter

import (
	"context"
	"fmt"
	"go/constant"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

const constsReviewSrc = `package p

type Kind string

const (
	KNone Kind = ""
	KB    Kind = "b"
	KC    Kind = "c"
)

var byKind = map[Kind]string{KNone: "none", KB: "b"}

const (
	s1 = "xy"
	s2
)

var second = s2[1]

const one = 1

func Any(x any) int {
	switch x {
	case one:
		return 1
	case 2.0:
		return 2
	}

	return 0
}

var anyKeys = map[any]int{one: 5, 2.0: 6}

const plain = ""

const joined = plain + "j"

var anyStrings = map[any]int{plain: 0, "z": 1, KC: 2, joined: 3}

const _ = "q2"

var conv = ("a" + string(rune(66)))[0]

func Kinds(k Kind) int {
	switch k {
	case KC:
		return 1
	case "d":
		return 2
	}

	return 0
}
`

func TestExprTypes_FixedStrings_ConstantDeclarations(t *testing.T) {
	dir := writeModule(t, map[string]string{"p.go": constsReviewSrc})
	fixed := newTestExprTypes(t).FixedStrings(context.Background(), filepath.Join(dir, "p.go"))

	assert.True(t, fixed[spanOf(t, constsReviewSrc, `"xy"`)], "s2 repeats s1's value, which s2[1] indexes")
	assert.True(t, fixed[spanOf(t, constsReviewSrc, `"b"`)], `KB made "" would duplicate the key KNone`)
	assert.False(t, fixed[spanOf(t, constsReviewSrc, `"c"`)], `KC made "" or "gooze" duplicates no case`)
	assert.False(t, fixed[spanOf(t, constsReviewSrc, `"j"`)], "joined isn't one literal a mutant makes \"\"")
	assert.True(t, fixed[spanIn(t, constsReviewSrc, `("a" +`, `"a"`)], "indexed with a constant")
	assert.False(t, fixed[spanOf(t, constsReviewSrc, `"q2"`)], "the blank constant is no constant of the index")
}

func TestExprTypes_ConstantValues_NotInInterfaceLists(t *testing.T) {
	dir := writeModule(t, map[string]string{"p.go": constsReviewSrc})
	values := newTestExprTypes(t).ConstantValues(context.Background(), filepath.Join(dir, "p.go"))

	assert.NotContains(t, values, spanIn(t, constsReviewSrc, "case one", "one"), "1 and 1.0 differ as interface values")
	assert.NotContains(t, values, spanIn(t, constsReviewSrc, "{one:", "one"))
	assert.Contains(t, values, spanIn(t, constsReviewSrc, "case KC", "KC"))
	assert.Contains(t, values, spanIn(t, constsReviewSrc, "{plain:", "plain"), "two plain strings are one dynamic type")
	assert.NotContains(t, values, spanIn(t, constsReviewSrc, `"z": 1, KC`, "KC"), "a Kind is no string key")
}

func TestExprTypes_FixedStrings_DeepConstantChains(t *testing.T) {
	var src strings.Builder
	src.WriteString("package p\n\nconst c0 = len(\"ab\")\n")
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&src, "const c%d = c%d + c%d - c%d\n", i, i-1, i-1, i-1)
	}
	src.WriteString("\nvar a [c40]int\n")

	dir := writeModule(t, map[string]string{"p.go": src.String()})

	done := make(chan map[domain.Span]bool, 1)
	go func() { done <- newTestExprTypes(t).FixedStrings(context.Background(), filepath.Join(dir, "p.go")) }()

	select {
	case fixed := <-done:
		assert.True(t, fixed[spanOf(t, src.String(), `"ab"`)])
	case <-time.After(20 * time.Second):
		t.Fatal("following the constants takes exponential time")
	}
}
