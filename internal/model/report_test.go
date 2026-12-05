package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	m "gooze.dev/pkg/gooze/internal/model"
)

func TestReport_StaleKey(t *testing.T) {
	assert.False(t, m.Report{}.StaleKey(), "a result tested now")
	assert.False(t, m.Report{CacheKey: m.CacheKeyVersion}.StaleKey())
	assert.True(t, m.Report{CacheKey: m.CacheKeyVersion - 1}.StaleKey(), "an older key")
	assert.True(t, m.Report{CacheKey: m.CacheKeyVersion + 1}.StaleKey(), "a later gooze's key")
	assert.True(t, m.Report{CacheKey: -1}.StaleKey())
	assert.False(t, m.Report{CacheKey: 2}.StaleKey(), "the key of v1.8.0, until a release changes it")
}
