package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

func TestSelection_ExactTypes(t *testing.T) {
	assert.False(t, Selection{}.exactTypes(), "the default mutagens keep results merged from other runs")
	assert.True(t, Selection{Project: []mgen.Type{mgen.Unary}}.exactTypes())
	assert.False(t, Selection{Project: []mgen.Type{mgen.Unary}, Mutagens: []mgen.Type{mgen.Comparison}}.exactTypes(), "--mutagens narrows the run")
}
