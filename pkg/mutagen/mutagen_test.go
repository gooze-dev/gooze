package mutagen

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTypes(t *testing.T) {
	assert.Equal(t, Type{Name: "arithmetic", Version: 1}, Arithmetic)
	assert.Equal(t, Type{Name: "boolean", Version: 1}, Boolean)
	assert.Equal(t, Type{Name: "numbers", Version: 1}, Numbers)
	assert.Equal(t, Type{Name: "comparison", Version: 3}, Comparison)
	assert.Equal(t, Type{Name: "logical", Version: 1}, Logical)
	assert.Equal(t, Type{Name: "unary", Version: 1}, Unary)
	assert.Equal(t, Type{Name: "bitwise", Version: 1}, Bitwise)
	assert.Equal(t, Type{Name: "increment", Version: 1}, Increment)
	assert.Equal(t, Type{Name: "assignment", Version: 1}, Assignment)
	assert.Equal(t, Type{Name: "branch", Version: 2}, Branch)
	assert.Equal(t, Type{Name: "statement", Version: 1}, Statement)
	assert.Equal(t, Type{Name: "loop", Version: 1}, Loop)
	assert.Equal(t, Type{Name: "return", Version: 1}, Return)
	assert.Equal(t, Type{Name: "strings", Version: 1}, Strings)
	assert.Equal(t, Type{Name: "concurrency", Version: 1}, Concurrency)
	assert.Equal(t, Type{Name: "call", Version: 1}, Call)
	assert.Equal(t, Type{Name: "body", Version: 1}, Body)
}

func TestType_String(t *testing.T) {
	assert.Equal(t, "loop", Loop.String())
}

func TestNames(t *testing.T) {
	assert.Equal(t, []string{
		"arithmetic", "boolean", "numbers", "comparison", "logical",
		"unary", "bitwise", "increment", "assignment", "branch", "statement", "loop", "return", "strings", "concurrency", "call", "body",
	}, Names())
}

func TestAll(t *testing.T) {
	all := All()
	require.Len(t, all, 17)

	types := make([]Type, 0, len(all))
	for _, mg := range all {
		types = append(types, mg.Type)
		assert.NotEmpty(t, mg.Doc, mg.Name)
	}

	assert.Equal(t, []Type{Arithmetic, Boolean, Numbers, Comparison, Logical, Unary, Bitwise, Increment, Assignment, Branch, Statement, Loop, Return, Strings, Concurrency, Call, Body}, types)
}

func TestDefaults(t *testing.T) {
	assert.Equal(t, []Type{Arithmetic, Boolean, Numbers, Comparison, Logical, Unary, Bitwise, Increment, Assignment}, Defaults())
}

func TestAll_ReturnsCopy(t *testing.T) {
	all := All()
	all[0].Name = "changed"

	assert.Equal(t, "arithmetic", All()[0].Name)
}

func TestLookup(t *testing.T) {
	mg, ok := Lookup("Comparison")
	require.True(t, ok)
	assert.Equal(t, Comparison, mg.Type)
	assert.Equal(t, `Mutates comparison operators (<, >, <=, >=, ==, !=), except the one equivalent mutant when an operand is "" or 0 compared with len or cap.`, mg.Doc)

	mg, ok = Lookup(" LOOP ")
	require.True(t, ok)
	assert.Equal(t, Loop, mg.Type)

	_, ok = Lookup("arith")
	assert.False(t, ok)

	_, ok = Lookup("")
	assert.False(t, ok)
}

func TestIsValid(t *testing.T) {
	assert.True(t, IsValid("arithmetic"))
	assert.True(t, IsValid("Unary"))
	assert.False(t, IsValid("ignorearithmetic"))
	assert.False(t, IsValid("arithmetic,"))
}

func TestVersions(t *testing.T) {
	assert.Equal(t, map[string]int{
		"arithmetic": 1, "boolean": 1, "numbers": 1, "comparison": 3, "logical": 1,
		"unary": 1, "bitwise": 1, "increment": 1, "assignment": 1, "branch": 2, "statement": 1, "loop": 1, "return": 1, "strings": 1, "concurrency": 1, "call": 1, "body": 1,
	}, Versions())
}
