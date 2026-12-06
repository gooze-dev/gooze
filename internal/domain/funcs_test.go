package domain_test

import (
	"bytes"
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
	content := []byte("package p\n\nvar x = 1\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\ntype T struct{}\n\nfunc (t *T) Get() int {\n\treturn 1\n}\n\nfunc init() {\n\tx++\n}\n\nfunc init() {\n\tx--\n}\n\ntype G[V any] struct{}\n\nfunc (g *G[V]) Inc() {}\n\nfunc run() {}\n")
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
		assert.Equal(t, "init:15", names(16), "each init by its line")
		assert.Equal(t, "init:19", names(20))
		assert.Equal(t, "G.Inc", names(25), "a generic receiver by its type")
		assert.Equal(t, "run", names(27), "a name that sorts after init")
	})

	t.Run("prefers the short path from where it runs", func(t *testing.T) {
		t.Chdir(filepath.Dir(path))

		names, ok := locator.FuncNames(context.Background(), rpt.Source{Origin: &rpt.File{ShortPath: "p.go", FullPath: "/elsewhere/p.go", Hash: hash}})
		require.True(t, ok, "reports from CI name the CI's full paths")
		assert.Equal(t, "Add", names(6))
	})

	t.Run("a file that doesn't parse names none", func(t *testing.T) {
		broken := []byte("package p\n\nfunc {")
		brokenPath := filepath.Join(t.TempDir(), "broken.go")
		require.NoError(t, os.WriteFile(brokenPath, broken, 0o600))

		_, ok := locator.FuncNames(context.Background(), rpt.Source{Origin: &rpt.File{FullPath: brokenPath, Hash: fmt.Sprintf("%x", sha256.Sum256(broken))}})
		assert.False(t, ok)
	})

	t.Run("reads files up to 10 MiB", func(t *testing.T) {
		for size, want := range map[int]bool{2 << 20: true, 11 << 20: false} {
			big := append([]byte("package p\n\nfunc F() {}\n\n// "), bytes.Repeat([]byte("x"), size)...)
			bigPath := filepath.Join(t.TempDir(), "big.go")
			require.NoError(t, os.WriteFile(bigPath, big, 0o600))

			_, ok := locator.FuncNames(context.Background(), rpt.Source{Origin: &rpt.File{FullPath: bigPath, Hash: fmt.Sprintf("%x", sha256.Sum256(big))}})
			assert.Equal(t, want, ok, "%d bytes", size)
		}
	})

	t.Run("reads only regular files", func(t *testing.T) {
		_, ok := locator.FuncNames(context.Background(), rpt.Source{Origin: &rpt.File{FullPath: filepath.Dir(path), Hash: hash}})
		assert.False(t, ok, "a directory")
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
