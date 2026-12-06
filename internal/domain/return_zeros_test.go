package domain_test

import (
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
