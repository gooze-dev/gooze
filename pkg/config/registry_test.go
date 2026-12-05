package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDefaultRegistry_DelegatesToPackageFunctions(t *testing.T) {
	var registry Registry = NewRegistry()

	assert.Equal(t, Schema(), registry.Schema())
	assert.Equal(t, Keys(), registry.Keys())
	assert.Equal(t, IsConfigFile("gooze.yaml"), registry.IsConfigFile("gooze.yaml"))

	field, ok := registry.Lookup(KeyRunParallel)
	want, wantOK := Lookup(KeyRunParallel)
	assert.Equal(t, wantOK, ok)
	assert.Equal(t, want, field)
}
