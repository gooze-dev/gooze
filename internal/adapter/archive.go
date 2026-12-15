package adapter

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// maxArchiveBytes caps the total decompressed size of an extracted archive
	// (512 MiB) to guard against gzip/tar decompression bombs.
	maxArchiveBytes int64 = 536_870_912
	// maxArchiveEntries caps the number of tar headers extracted from a single
	// archive to bound inode and CPU exhaustion.
	maxArchiveEntries = 100_000
)

var (
	errArchiveTooLarge = errors.New("archive exceeds maximum decompressed size")
	errTooManyEntries  = errors.New("archive exceeds maximum entry count")
)

type archiveLimits struct {
	maxBytes   int64
	maxEntries int
}

var defaultArchiveLimits = archiveLimits{
	maxBytes:   maxArchiveBytes,
	maxEntries: maxArchiveEntries,
}

// limitReader wraps r and fails with errArchiveTooLarge once more than
// remaining bytes have been read.
type limitReader struct {
	r         io.Reader
	remaining int64
}

func (l *limitReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.remaining -= int64(n)

	if l.remaining < 0 {
		return 0, errArchiveTooLarge
	}

	return n, err
}

// tarGz writes a gzip-compressed tar of srcDir's regular files and directories
// (paths relative to srcDir) to dest.
func tarGz(srcDir, dest string) error {
	out, err := os.Create(dest) //nolint:gosec // dest is an internal staging path.
	if err != nil {
		return fmt.Errorf("create archive: %w", err)
	}

	defer func() { _ = out.Close() }()

	gz := gzip.NewWriter(out)

	defer func() { _ = gz.Close() }()

	tw := tar.NewWriter(gz)

	defer func() { _ = tw.Close() }()

	err = filepath.Walk(srcDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}

		if rel == "." {
			return nil
		}

		return writeTarEntry(tw, path, rel, info)
	})
	if err != nil {
		return err
	}

	// Flush writers before returning so dest is complete.
	if err := tw.Close(); err != nil {
		return fmt.Errorf("close tar: %w", err)
	}

	if err := gz.Close(); err != nil {
		return fmt.Errorf("close gzip: %w", err)
	}

	if err := out.Close(); err != nil {
		return fmt.Errorf("close archive: %w", err)
	}

	return nil
}

func writeTarEntry(tw *tar.Writer, path, rel string, info os.FileInfo) error {
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil
	}

	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}

	header.Name = filepath.ToSlash(rel)

	if err := tw.WriteHeader(header); err != nil {
		return fmt.Errorf("write header %q: %w", rel, err)
	}

	if info.IsDir() {
		return nil
	}

	file, err := os.Open(path) //nolint:gosec // path comes from walking the controlled source dir.
	if err != nil {
		return err
	}

	defer func() { _ = file.Close() }()

	if _, err := io.Copy(tw, file); err != nil {
		return fmt.Errorf("copy %q: %w", rel, err)
	}

	return nil
}

// unTarGz extracts a gzip-compressed tar at src into destDir, confining every
// entry to destDir via os.Root and enforcing decompression limits.
func unTarGz(src, destDir string) error {
	return unTarGzWithLimits(src, destDir, defaultArchiveLimits)
}

func unTarGzWithLimits(src, destDir string, limits archiveLimits) error {
	in, err := os.Open(src) //nolint:gosec // src is an internal staging path.
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}

	defer func() { _ = in.Close() }()

	gz, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("open gzip: %w", err)
	}

	defer func() { _ = gz.Close() }()

	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return fmt.Errorf("create dest dir: %w", err)
	}

	root, err := os.OpenRoot(destDir)
	if err != nil {
		return fmt.Errorf("open dest dir: %w", err)
	}

	defer func() { _ = root.Close() }()

	return extractTarStream(gz, root, limits)
}

func extractTarStream(gz *gzip.Reader, root *os.Root, limits archiveLimits) error {
	limited := &limitReader{r: gz, remaining: limits.maxBytes}
	tr := tar.NewReader(limited)

	for entries := 0; ; {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}

		entries++
		if entries > limits.maxEntries {
			return errTooManyEntries
		}

		if header.Size > limited.remaining {
			return errArchiveTooLarge
		}

		if err := extractTarEntry(tr, root, header); err != nil {
			return err
		}
	}

	// Drain any trailing bytes so gzip verifies its CRC32/ISIZE trailer and
	// trailing compressed padding cannot bypass the byte limit.
	if _, err := io.Copy(io.Discard, limited); err != nil {
		return fmt.Errorf("read gzip: %w", err)
	}

	return nil
}

func extractTarEntry(tr *tar.Reader, root *os.Root, header *tar.Header) error {
	name, err := archiveEntryPath(header.Name)
	if err != nil {
		return err
	}

	switch header.Typeflag {
	case tar.TypeDir:
		return root.MkdirAll(name, dirPerm(header.Mode))
	case tar.TypeReg:
		return writeRegularFile(tr, root, name, header)
	default:
		// Skip symlinks and other unexpected entry types.
		return nil
	}
}

func writeRegularFile(tr *tar.Reader, root *os.Root, name string, header *tar.Header) error {
	if dir := filepath.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}

	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %q: %w", header.Name, err)
	}

	out, err := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, filePerm(header.Mode))
	if err != nil {
		return err
	}

	defer func() { _ = out.Close() }()

	if _, err := io.CopyN(out, tr, header.Size); err != nil {
		return fmt.Errorf("write %q: %w", header.Name, err)
	}

	if err := out.Close(); err != nil {
		return fmt.Errorf("close %q: %w", header.Name, err)
	}

	return nil
}

func filePerm(mode int64) os.FileMode {
	return os.FileMode(mode).Perm() | 0o600 //nolint:gosec // mode comes from a tar header.
}

func dirPerm(mode int64) os.FileMode {
	return os.FileMode(mode).Perm() | 0o700 //nolint:gosec // mode comes from a tar header.
}

// archiveEntryPath normalises an archive entry name to a relative path inside
// the extraction root.
func archiveEntryPath(name string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(name))

	if filepath.VolumeName(cleaned) != "" { //gooze:ignore comparison
		return "", fmt.Errorf("unsafe path in archive: %q", name)
	}

	if cleaned == "." || filepath.IsAbs(cleaned) ||
		cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("unsafe path in archive: %q", name)
	}

	return cleaned, nil
}
