package domain_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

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
