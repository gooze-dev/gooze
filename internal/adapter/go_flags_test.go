package adapter_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gooze.dev/pkg/gooze/internal/adapter"
)

func TestGoFlags(t *testing.T) {
	file := filepath.Join(t.TempDir(), "env")
	require.NoError(t, os.WriteFile(file, []byte("GOFLAGS=-cover\n"), 0o600))
	t.Setenv("GOENV", file)

	t.Run("reads go env -w", func(t *testing.T) {
		t.Setenv("GOFLAGS", "")
		assert.Equal(t, "-cover", adapter.GoFlags(context.Background()))
	})

	t.Run("prefers the environment", func(t *testing.T) {
		t.Setenv("GOFLAGS", "-mod=mod")
		assert.Equal(t, "-mod=mod", adapter.GoFlags(context.Background()))
	})
}
