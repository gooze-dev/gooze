package domain_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

const returnSrc = `package p

import "errors"

var errEmpty = errors.New("empty")

func Parse(s string) (int, error) {
	if s == "" {
		return 0, errors.Join(errEmpty)
	}

	n := len(s)
	if n > 9 {
		return 9, nil
	}

	return n, nil
}
`

func TestMutagen_ReturnMutants(t *testing.T) {
	var got []string

	for _, mutation := range streamWithTypes(t, returnSrc, true, mgen.Return) {
		assert.Equal(t, mgen.Return, mutation.Type)
		got = append(got, string(mutation.MutatedCode))
	}

	assert.Len(t, got, 2, "the error, and n; 0 and nil are zero already")
	assert.Contains(t, got[0]+got[1], "return 0, nil\n\t}")
	assert.Contains(t, got[0]+got[1], "return 0, nil\n}")

	assert.Empty(t, streamWithTypes(t, returnSrc, false, mgen.Return), "without types, no mutant")
}

const callSrc = `package p

func move(from, to string) string { return from + to }

func Use(a, b string) string {
	return move(a, b) + a + b
}
`

func TestMutagen_CallMutants(t *testing.T) {
	var got []string

	for _, mutation := range streamWithTypes(t, callSrc, true, mgen.Call) {
		assert.Equal(t, mgen.Call, mutation.Type)
		got = append(got, strings.TrimSpace(strings.Split(string(mutation.MutatedCode), "\n")[mutation.Line-1]))
	}

	assert.ElementsMatch(t, []string{`return move(b, a) + a + b`, `return move("", b) + a + b`}, got)
	assert.Empty(t, streamWithTypes(t, callSrc, false, mgen.Call), "without types, no mutant")
}
