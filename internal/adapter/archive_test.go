package adapter

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTarGzRoundTrip(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "-a.yaml"), []byte("dash"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(src, "a.yaml"), []byte("alpha"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(src, "sub"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub", "b.yaml"), []byte("bravo"), 0o600))

	archive := filepath.Join(t.TempDir(), "reports.tgz")
	require.NoError(t, tarGz(src, archive))

	dst := filepath.Join(t.TempDir(), "nested", "dest")
	require.NoError(t, unTarGz(archive, dst))

	dash, err := os.ReadFile(filepath.Join(dst, "-a.yaml"))
	require.NoError(t, err)
	require.Equal(t, "dash", string(dash))

	a, err := os.ReadFile(filepath.Join(dst, "a.yaml"))
	require.NoError(t, err)
	require.Equal(t, "alpha", string(a))

	b, err := os.ReadFile(filepath.Join(dst, "sub", "b.yaml"))
	require.NoError(t, err)
	require.Equal(t, "bravo", string(b))
}

func TestTarGzMissingSourceDir(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "reports.tgz")
	require.Error(t, tarGz(filepath.Join(t.TempDir(), "missing"), archive))
}

func TestArchiveEntryPathRejectsTraversal(t *testing.T) {
	for _, bad := range []string{"../escape.txt", "..", "sub/../../x", "/abs.txt", "", "."} {
		_, err := archiveEntryPath(bad)
		require.Error(t, err, bad)
	}

	ok, err := archiveEntryPath("sub/./file.txt")
	require.NoError(t, err)
	require.Equal(t, filepath.Join("sub", "file.txt"), ok)

	dash, err := archiveEntryPath("-file.txt")
	require.NoError(t, err)
	require.Equal(t, "-file.txt", dash)
}

func TestDirPerm(t *testing.T) {
	require.Equal(t, os.FileMode(0o755), dirPerm(0o755))
	require.Equal(t, os.FileMode(0o700), dirPerm(0o000))
}

func TestUnTarGzCreatesImplicitParentDirs(t *testing.T) {
	raw := makeRawTar(t, map[string][]byte{
		"-dir/a.yaml": []byte("dash"),
		"sub/b.yaml":  []byte("bravo"),
	}, true)
	archive := writeGzippedBytes(t, raw)

	dst := t.TempDir()
	require.NoError(t, unTarGz(archive, dst))

	a, err := os.ReadFile(filepath.Join(dst, "-dir", "a.yaml"))
	require.NoError(t, err)
	require.Equal(t, "dash", string(a))

	b, err := os.ReadFile(filepath.Join(dst, "sub", "b.yaml"))
	require.NoError(t, err)
	require.Equal(t, "bravo", string(b))
}

func TestUnTarGzIntoRelativeDotDir(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "a.yaml"), []byte("alpha"), 0o600))

	archive := filepath.Join(t.TempDir(), "reports.tgz")
	require.NoError(t, tarGz(src, archive))

	dst := t.TempDir()
	t.Chdir(dst)

	require.NoError(t, unTarGz(archive, "."))

	a, err := os.ReadFile(filepath.Join(dst, "a.yaml"))
	require.NoError(t, err)
	require.Equal(t, "alpha", string(a))
}

func TestTarGzSkipsSymlinks(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "a.yaml"), []byte("alpha"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(src, "a.yaml"), filepath.Join(src, "link.yaml")))
	require.NoError(t, os.Symlink(src, filepath.Join(src, "dirlink")))

	archive := filepath.Join(t.TempDir(), "reports.tgz")
	require.NoError(t, tarGz(src, archive))

	dst := t.TempDir()
	require.NoError(t, unTarGz(archive, dst))

	entries, err := os.ReadDir(dst)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "a.yaml", entries[0].Name())
}

func TestUnTarGzPreservesModesAndOverwritesReadOnly(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "exec.sh"), []byte("#!/bin/sh"), 0o755)) //nolint:gosec // test fixture
	require.NoError(t, os.WriteFile(filepath.Join(src, "ro.yaml"), []byte("v1"), 0o444))

	archive := filepath.Join(t.TempDir(), "reports.tgz")
	require.NoError(t, tarGz(src, archive))

	dst := t.TempDir()
	require.NoError(t, unTarGz(archive, dst))

	info, err := os.Stat(filepath.Join(dst, "exec.sh"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm())

	info, err = os.Stat(filepath.Join(dst, "ro.yaml"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o644), info.Mode().Perm())

	// Pulling a second time over the existing tree must succeed.
	require.NoError(t, unTarGz(archive, dst))
}

func TestUnTarGzDoesNotFollowSymlinkedDir(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(src, "sub"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub", "b.yaml"), []byte("bravo"), 0o600))

	archive := filepath.Join(t.TempDir(), "reports.tgz")
	require.NoError(t, tarGz(src, archive))

	outside := t.TempDir()
	dst := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(dst, "sub")))

	require.Error(t, unTarGz(archive, dst))
	_, err := os.Stat(filepath.Join(outside, "b.yaml"))
	require.True(t, os.IsNotExist(err), "extraction escaped through a symlinked dir")
}

func writeGzippedBytes(t *testing.T, raw []byte) string {
	t.Helper()

	var buf bytes.Buffer

	gz := gzip.NewWriter(&buf)
	_, err := gz.Write(raw)
	require.NoError(t, err)
	require.NoError(t, gz.Close())

	archive := filepath.Join(t.TempDir(), "archive.tgz")
	require.NoError(t, os.WriteFile(archive, buf.Bytes(), 0o600))

	return archive
}

func makeRawTar(t *testing.T, files map[string][]byte, closeTar bool) []byte {
	t.Helper()

	var buf bytes.Buffer

	tw := tar.NewWriter(&buf)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o600,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}))
		_, err := tw.Write(body)
		require.NoError(t, err)
	}

	if closeTar {
		require.NoError(t, tw.Close())
	} else {
		require.NoError(t, tw.Flush())
	}

	return buf.Bytes()
}

func TestLimitReader(t *testing.T) {
	t.Run("allows exact limit", func(t *testing.T) {
		lr := &limitReader{r: bytes.NewReader([]byte("abcd")), remaining: 4}

		got, err := io.ReadAll(lr)
		require.NoError(t, err)
		require.Equal(t, "abcd", string(got))
	})

	t.Run("rejects over limit with zero bytes returned", func(t *testing.T) {
		lr := &limitReader{r: bytes.NewReader([]byte("abcde")), remaining: 4}

		buf := make([]byte, 8)
		n, err := lr.Read(buf)
		require.Equal(t, 0, n)
		require.ErrorIs(t, err, errArchiveTooLarge)
	})
}

func TestUnTarGzEnforcesByteLimit(t *testing.T) {
	// One 512-byte header + one 512-byte body block (no trailing zero blocks) = 1024 bytes.
	exactTar := makeRawTar(t, map[string][]byte{"a.yaml": bytes.Repeat([]byte("a"), 512)}, false)
	require.Len(t, exactTar, 1024)
	exactArchive := writeGzippedBytes(t, exactTar)

	dst := t.TempDir()
	require.NoError(t, unTarGzWithLimits(exactArchive, dst, archiveLimits{maxBytes: 1024, maxEntries: 10}))
	got, err := os.ReadFile(filepath.Join(dst, "a.yaml"))
	require.NoError(t, err)
	require.Len(t, got, 512)

	// One byte below exact size rejects via header.Size > limited.remaining before creating the file.
	overDst := t.TempDir()
	err = unTarGzWithLimits(exactArchive, overDst, archiveLimits{maxBytes: 1023, maxEntries: 10})
	require.ErrorIs(t, err, errArchiveTooLarge)
	_, statErr := os.Stat(filepath.Join(overDst, "a.yaml"))
	require.True(t, os.IsNotExist(statErr), "oversized entry should not be created on disk")

	// Trailing compressed padding after a valid tar EOF marker is also bounded.
	validTar := makeRawTar(t, map[string][]byte{"a.yaml": []byte("ok")}, true)
	paddedArchive := writeGzippedBytes(t, append(validTar, make([]byte, 4096)...))
	err = unTarGzWithLimits(paddedArchive, t.TempDir(), archiveLimits{maxBytes: int64(len(validTar)), maxEntries: 10})
	require.ErrorIs(t, err, errArchiveTooLarge)

	// Cumulative size across entries is bounded even when each header individually fits.
	multiTar := makeRawTar(t, map[string][]byte{
		"a.yaml": bytes.Repeat([]byte("a"), 600),
		"b.yaml": bytes.Repeat([]byte("b"), 600),
	}, true)
	multiArchive := writeGzippedBytes(t, multiTar)
	err = unTarGzWithLimits(multiArchive, t.TempDir(), archiveLimits{maxBytes: int64(len(multiTar) - 1), maxEntries: 10})
	require.ErrorIs(t, err, errArchiveTooLarge)
}

func TestUnTarGzEnforcesEntryLimit(t *testing.T) {
	raw := makeRawTar(t, map[string][]byte{
		"a.yaml": []byte("a"),
		"b.yaml": []byte("b"),
	}, true)
	archive := writeGzippedBytes(t, raw)

	require.NoError(t, unTarGzWithLimits(archive, t.TempDir(), archiveLimits{maxBytes: 1 << 20, maxEntries: 2}))

	err := unTarGzWithLimits(archive, t.TempDir(), archiveLimits{maxBytes: 1 << 20, maxEntries: 1})
	require.ErrorIs(t, err, errTooManyEntries)
}

func TestUnTarGzRejectsTruncatedAndCorruptArchives(t *testing.T) {
	t.Run("truncated tar entry inside valid gzip", func(t *testing.T) {
		var tarBuf bytes.Buffer

		tw := tar.NewWriter(&tarBuf)
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name:     "partial.yaml",
			Mode:     0o600,
			Size:     100,
			Typeflag: tar.TypeReg,
		}))
		_, err := tw.Write([]byte("short"))
		require.NoError(t, err)

		archive := writeGzippedBytes(t, tarBuf.Bytes())
		err = unTarGz(archive, t.TempDir())
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	})

	t.Run("writeRegularFile does not mask io.EOF on short tar entry", func(t *testing.T) {
		raw := makeRawTar(t, map[string][]byte{"a.yaml": []byte("short")}, true)
		tr := tar.NewReader(bytes.NewReader(raw))

		header, err := tr.Next()
		require.NoError(t, err)

		header.Size = 100

		root, err := os.OpenRoot(t.TempDir())
		require.NoError(t, err)

		t.Cleanup(func() { _ = root.Close() })

		err = writeRegularFile(tr, root, "a.yaml", header)
		require.ErrorIs(t, err, io.EOF)
	})

	t.Run("corrupted gzip trailer checksum", func(t *testing.T) {
		raw := makeRawTar(t, map[string][]byte{"a.yaml": []byte("ok")}, true)
		archive := writeGzippedBytes(t, raw)

		data, err := os.ReadFile(archive)
		require.NoError(t, err)
		data[len(data)-1] ^= 0xff
		require.NoError(t, os.WriteFile(archive, data, 0o600))

		err = unTarGz(archive, t.TempDir())
		require.ErrorIs(t, err, gzip.ErrChecksum)
	})
}
