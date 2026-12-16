package domain

import (
	"context"
	"errors"
	"go/ast"
	"go/constant"
	"go/token"
	"os"

	m "gooze.dev/pkg/gooze/internal/model"
	pkg "gooze.dev/pkg/gooze/pkg"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// SourceFSAdapter abstracts filesystem-specific operations that the domain layer
// relies on when scanning user projects. It intentionally hides direct `os`
// access so the workflow logic can be tested without touching the disk.
//
//nolint:interfacebloat // A richer interface keeps workflow logic decoupled from os/fs.
type SourceFSAdapter interface {
	Get(ctx context.Context, roots []m.Path, ignore ...string) ([]rpt.Source, error)

	// Stream scans the provided roots and emits each discovered source on the
	// returned channel as it is found, instead of buffering them all. The source
	// channel is closed when the scan finishes; the error channel then yields a
	// single error (or nothing on success). Callers should cancel ctx if they
	// stop reading early so the scanning goroutine can exit.
	Stream(ctx context.Context, roots []m.Path, ignore ...string) (<-chan rpt.Source, <-chan error)

	// Walk traverses the provided root path. When recursive is false the
	// implementation should limit itself to the root directory (no sub-dirs).
	Walk(ctx context.Context, root m.Path, recursive bool, fn FilepathWalkFunc) error

	// ReadFile loads a file from disk and returns its contents.
	ReadFile(ctx context.Context, path m.Path) ([]byte, error)

	// HashFile returns a stable fingerprint (e.g. SHA-256) for the file at path.
	HashFile(ctx context.Context, path m.Path) (string, error)

	// DetectTestFile attempts to find a Go test file that matches the provided
	// source file. This allows the domain to auto-link source/test pairs.
	DetectTestFile(ctx context.Context, sourcePath m.Path) (m.Path, error)

	// FileInfo returns metadata for a path so the domain can check existence or
	// distinguish between files and directories when necessary.
	FileInfo(ctx context.Context, path m.Path) (os.FileInfo, error)

	// FindProjectRoot searches for go.mod file walking up the directory tree.
	FindProjectRoot(ctx context.Context, startPath m.Path) (m.Path, error)

	// CreateTempDir creates a temporary directory for mutation testing.
	CreateTempDir(ctx context.Context, pattern string) (m.Path, error)

	// RemoveAll removes a directory and all its contents.
	RemoveAll(ctx context.Context, path m.Path) error

	// CopyDir recursively copies a directory tree.
	CopyDir(ctx context.Context, src, dst m.Path) error

	// WriteFile writes content to a file with the given permissions.
	WriteFile(ctx context.Context, path m.Path, content []byte, perm os.FileMode) error
	// RelPath returns the relative path from base to target.
	RelPath(ctx context.Context, base, target m.Path) (m.Path, error)

	// JoinPath joins path elements into a single path.
	JoinPath(ctx context.Context, elem ...string) m.Path
}

// FilepathWalkFunc mirrors the callback shape used by filepath.WalkDir. It is
// defined here to avoid leaking the standard-library type directly into the
// domain layer.
type FilepathWalkFunc func(path string, info os.FileInfo, err error) error

// Span is the [Start, End) byte range of an expression in its file.
type Span struct {
	Start, End int
}

// BoundKind is the ordering between a comparison's operands that cannot occur
// because one operand is a type bound of the other.
type BoundKind uint8

const (
	// BoundNone means neither ordering is ruled out by a type bound.
	BoundNone BoundKind = iota
	// BoundLess means X < Y cannot occur.
	BoundLess
	// BoundGreater means X > Y cannot occur.
	BoundGreater
)

// ComparisonFacts holds what go/types proves about a file's expressions for
// the comparison mutagen.
type ComparisonFacts struct {
	// NonNegative holds the spans of expressions go/types proves are never
	// negative: unsigned integers and standard-library functions/methods
	// documented as non-negative.
	NonNegative map[Span]bool
	// ShadowedLenCap holds the spans of calls named len or cap that go/types
	// does not resolve to Go's predeclared built-in (e.g. shadowed in another
	// file of the package).
	ShadowedLenCap map[Span]bool
	// TypeBounds holds, by comparison span, the ordering ruled out because one
	// operand is a math.Min*/Max* bound of the other's exact integer type.
	TypeBounds map[Span]BoundKind
}

// ExprTypes knows the types of a package's expressions.
type ExprTypes interface {
	// StringExprs returns the spans of the expressions in file whose type is
	// a string, from a type check of its package without its tests. An
	// expression whose type isn't known is left out.
	StringExprs(ctx context.Context, file string) map[Span]bool
	// IndexedExprs returns the spans of the expressions in file a range
	// gives keys in [0, len) over: slices, arrays, pointers to arrays,
	// strings and integers. An expression whose type isn't known is left out.
	IndexedExprs(ctx context.Context, file string) map[Span]bool
	// IntegerExprs returns the spans of the expressions in file whose type
	// is an integer. An expression whose type isn't known is left out.
	IntegerExprs(ctx context.Context, file string) map[Span]bool
	// UnorderedExprs returns the spans of the expressions in file whose type
	// has no order, so they can't be operands of <, <=, > or >=: bools,
	// complex numbers, nil, structs, pointers, interfaces and the like. An
	// expression whose type isn't known is left out.
	UnorderedExprs(ctx context.Context, file string) map[Span]bool
	// ReturnZeros returns, by span, the zero value as code (nil, 0, "" or
	// false) of each result of a return statement of file that isn't zero
	// already and whose type has one.
	ReturnZeros(ctx context.Context, file string) map[Span]string
	// CallFacts returns, by span, the mutants of each call of file that build
	// (see CallFact).
	CallFacts(ctx context.Context, file string) map[Span]CallFact
	// FixedStrings returns the spans of the string literals of file no mutant
	// may change: those of a constant indexed or sliced, or whose len is an
	// array's length, a constant or a divisor.
	FixedStrings(ctx context.Context, file string) map[Span]bool
	// ConstantValues returns, by span, the values of the named constants of
	// file that are case values or composite keys.
	ConstantValues(ctx context.Context, file string) map[Span]constant.Value
	// ComparisonFacts returns what type checking proves about file's
	// expressions for the comparison mutagen.
	ComparisonFacts(ctx context.Context, file string) ComparisonFacts
}

// GoFileAdapter encapsulates Go-specific parsing and scope-detection logic so
// the domain layer can focus on mutation rules while delegating compilation
// details to an infrastructure component.
type GoFileAdapter interface {
	// Parse builds an AST using the provided file set and optional source bytes.
	Parse(ctx context.Context, fileSet *token.FileSet, filename string, src []byte) (*ast.File, error)
}

// ErrDiskLimit is the error of a RunGoTest killed over the disk limit.
var ErrDiskLimit = errors.New("disk limit exceeded")

// ErrMemoryLimit is the error of a RunGoTest killed over the memory limit.
var ErrMemoryLimit = errors.New("memory limit exceeded")

// TestRunnerAdapter abstracts test execution operations for mutation testing.
type TestRunnerAdapter interface {
	// RunGoTest runs 'go test' for the package containing testFile, inside
	// workDir. A non-empty overlay is passed as -overlay, so the build reads
	// the files it maps instead of their originals. Returns the combined
	// stdout/stderr output and any error.
	RunGoTest(ctx context.Context, workDir, testFile, overlay string) (output string, err error)
}

// BuildCache keeps the builds of mutants out of the user's Go build cache.
type BuildCache interface {
	// Prepare sets up a cache of at most sizeMB and returns the environment
	// that makes the go command use it. An empty environment means the go
	// command can't, and the mutants use the shared cache.
	Prepare(ctx context.Context, sizeMB int) (env []string, err error)
	// Prewarm builds the tests of the packages in pkgDirs in the shared cache,
	// with the go test flags testFlags, so they build what the mutants do.
	Prewarm(ctx context.Context, pkgDirs, testFlags []string) error
	// Close trims the cache.
	Close(ctx context.Context) error
}

// BuildEnvironment holds the environment of the go commands that build mutants.
type BuildEnvironment interface {
	SetBuildEnv(env []string)
}

// BuildTags holds the build tags that select the files of a package.
type BuildTags interface {
	// SetBuildTags sets the tags; nil leaves the selection to GOFLAGS.
	SetBuildTags(tags []string)
}

// ReportStore persists and loads mutation reports.
type ReportStore interface {
	SaveReports(ctx context.Context, path m.Path, reports pkg.FileSpill[m.Report]) error
	RegenerateIndex(ctx context.Context, path m.Path) error
	LoadSpillReports(ctx context.Context, path m.Path) (pkg.FileSpill[m.Report], error)
	// CheckUpdates splits sources into those to re-test and the stored ones
	// whose files are gone. untested, when set, is asked about each source
	// whose stored reports are otherwise current, with the names of the
	// mutagens they hold results of; true re-tests the source.
	CheckUpdates(ctx context.Context, path m.Path, sources pkg.FileSpill[rpt.Source], untested func(source rpt.Source, tested []string) bool) (changed, deleted pkg.FileSpill[rpt.Source], err error)
	CleanReports(ctx context.Context, path m.Path, sources pkg.FileSpill[rpt.Source]) error
	// SaveSelection records a narrowed run's selection in path.
	SaveSelection(ctx context.Context, path m.Path, selection rpt.Selection) error
	// SavePartial records in path a run that stopped before it tested every
	// mutant, or removes the record when partial is the zero value.
	SavePartial(ctx context.Context, path m.Path, partial rpt.Partial) error
	// LoadPartial returns the partial run recorded in path, or the zero value
	// when the reports are complete.
	LoadPartial(ctx context.Context, path m.Path) (rpt.Partial, error)
	// LoadSelection returns the selection recorded in path, or an empty one
	// when there is none.
	LoadSelection(ctx context.Context, path m.Path) (rpt.Selection, error)
	// StaleCacheKey reports whether the last CheckUpdates of path returned a
	// source as changed because its stored results used another cache key.
	StaleCacheKey(ctx context.Context, path m.Path) (bool, error)
}

// RegistryOptions tweaks how the registry is contacted.
type RegistryOptions struct {
	PlainHTTP bool // use http instead of https
	Insecure  bool // skip TLS certificate verification
	// OCICompat packages pushed reports with only widely accepted media types,
	// for registries (GitLab's) that reject gooze's own.
	OCICompat bool
}

// OCIRegistry stores and retrieves a reports directory as an OCI artifact.
type OCIRegistry interface {
	Push(ctx context.Context, ref string, dir m.Path, opts RegistryOptions) error
	// Pull replaces the stored reports in dir with the artifact at ref and
	// returns its manifest digest. Shard dirs and a narrowed run's dir in dir
	// are kept: they wait for gooze report merge.
	Pull(ctx context.Context, ref string, dir m.Path, opts RegistryOptions) (digest string, err error)
}

// Differ renders a human-readable diff between the original and mutated source.
type Differ interface {
	Diff(original, mutated []byte) []byte
}
