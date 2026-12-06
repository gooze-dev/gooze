package mutagens

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGenerateStringMutations(t *testing.T) {
	assert.Equal(t, []string{`s = ""`}, mutantsOf(t, GenerateStringMutations, `s = "text"`))
	assert.Equal(t, []string{`s = "gooze"`}, mutantsOf(t, GenerateStringMutations, `s = ""`))
	assert.Equal(t, []string{`s = "gooze"`}, mutantsOf(t, GenerateStringMutations, "s = ``"))
	assert.Equal(t, []string{`s = ""`}, mutantsOf(t, GenerateStringMutations, "s = `raw`"))
	assert.Equal(t, []string{`s = ""`}, mutantsOf(t, GenerateStringMutations, `s = " a"`), "sorts before an empty literal")
	assert.Empty(t, mutantsOf(t, GenerateStringMutations, `n = 'a'`), "a rune")
	assert.Empty(t, mutantsOf(t, GenerateStringMutations, `n = 1`))
}
