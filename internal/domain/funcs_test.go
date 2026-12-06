package domain_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gooze.dev/pkg/gooze/internal/domain"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

func TestMutagen_FuncNames(t *testing.T) {
	content := []byte("package p\n\nvar x = 1\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\ntype T struct{}\n\nfunc (t *T) Get() int {\n\treturn 1\n}\n")
	path := filepath.Join(t.TempDir(), "p.go")
	require.NoError(t, os.WriteFile(path, content, 0o600))

	hash := fmt.Sprintf("%x", sha256.Sum256(content))
	locator := newTestMutagen().(domain.FuncLocator)

	t.Run("names the function around a line", func(t *testing.T) {
		names, ok := locator.FuncNames(context.Background(), rpt.Source{Origin: &rpt.File{FullPath: path, Hash: hash}})
		require.True(t, ok)

		assert.Equal(t, "Add", names(6))
		assert.Equal(t, "T.Get", names(12), "a method by its type")
		assert.Empty(t, names(3), "package level")
	})

	t.Run("a changed file names none", func(t *testing.T) {
		for _, other := range []string{"0", "z"} {
			_, ok := locator.FuncNames(context.Background(), rpt.Source{Origin: &rpt.File{FullPath: path, Hash: other}})
			assert.False(t, ok, other)
		}
	})

	t.Run("a missing file names none", func(t *testing.T) {
		_, ok := locator.FuncNames(context.Background(), rpt.Source{Origin: &rpt.File{FullPath: path + ".gone", Hash: hash}})
		assert.False(t, ok)
	})

	t.Run("no origin names none", func(t *testing.T) {
		_, ok := locator.FuncNames(context.Background(), rpt.Source{})
		assert.False(t, ok)
	})
}
