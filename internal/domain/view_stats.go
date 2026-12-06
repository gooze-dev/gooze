package domain

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"

	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// ReportStats are the mutation statistics of report view --stats.
type ReportStats struct {
	Packages []PackageStats  // sorted by package
	Weakest  []FunctionStats // the functions with the lowest score below 100%, lowest first
}

// PackageStats counts the mutations of a package's files and functions.
type PackageStats struct {
	Package          string
	Files, Functions int
	rpt.Summary
	// MedianScore and MinScore are over the package's functions with a
	// scored mutation; Scored is false when it has none.
	MedianScore, MinScore float64
	Scored                bool
}

// FunctionStats counts the mutations of a function of the file at Path.
type FunctionStats struct {
	Path, Name string
	rpt.Summary
}

// weakestFunctions is how many functions report view --stats lists.
const weakestFunctions = 10

// funcCache names the functions of the sources a view reads, reading each
// file once.
type funcCache struct {
	ctx     context.Context //nolint:containedctx // one view's reads.
	locator FuncLocator
	byFile  map[string]func(int) string
}

func newFuncCache(ctx context.Context, locator FuncLocator) *funcCache {
	return &funcCache{ctx: ctx, locator: locator, byFile: map[string]func(int) string{}}
}

// funcCache returns the cache that names functions for --stats, or nil
// without it or when the mutagen can't name them.
func (w *workflow) funcCache(ctx context.Context, stats bool) *funcCache {
	locator, ok := w.mutagen.(FuncLocator)
	if !stats || !ok {
		return nil
	}

	return newFuncCache(ctx, locator)
}

// name returns the function around line of source, or "" outside any or
// when source is gone or changed.
func (c *funcCache) name(source rpt.Source, line int) string {
	names, ok := c.byFile[source.Key()]
	if !ok {
		names, ok = c.locator.FuncNames(c.ctx, source)
		if !ok {
			slog.Warn("Can't name the functions of a source that changed or is missing; its mutations are shown by package and line only", "source", source.Key())
		}

		c.byFile[source.Key()] = names
	}

	if names == nil {
		return ""
	}

	return names(line)
}

// statsTally collects the mutation counts of report view --stats.
type statsTally struct {
	pkgs map[string]*packageTally
}

type packageTally struct {
	total rpt.Summary
	files map[string]struct{}
	funcs map[[2]string]*rpt.Summary // by path and name
}

// add counts the mutations of a report on path, in function fn ("" outside
// any function).
func (t *statsTally) add(path, fn string, counts rpt.Summary) {
	if t.pkgs == nil {
		t.pkgs = map[string]*packageTally{}
	}

	pkg := packageOf(path)

	tally, ok := t.pkgs[pkg]
	if !ok {
		tally = &packageTally{files: map[string]struct{}{}, funcs: map[[2]string]*rpt.Summary{}}
		t.pkgs[pkg] = tally
	}

	tally.total.Merge(counts)
	tally.files[path] = struct{}{}

	if fn == "" {
		return
	}

	key := [2]string{path, fn}
	if tally.funcs[key] == nil {
		tally.funcs[key] = &rpt.Summary{}
	}

	tally.funcs[key].Merge(counts)
}

// stats returns the statistics of the tally, with the n weakest functions.
func (t *statsTally) stats(n int) *ReportStats {
	stats := &ReportStats{}

	var functions []FunctionStats

	for _, pkg := range slices.Sorted(maps.Keys(t.pkgs)) {
		tally := t.pkgs[pkg]
		pkgStats := PackageStats{Package: pkg, Files: len(tally.files), Functions: len(tally.funcs), Summary: tally.total}

		var scores []float64

		for key, counts := range tally.funcs {
			functions = append(functions, FunctionStats{Path: key[0], Name: key[1], Summary: *counts})

			// Equivalent mutant: a count is never negative, so > 0 is != 0.
			if counts.Scored() > 0 { //gooze:ignore comparison
				scores = append(scores, counts.Score())
			}
		}

		if len(scores) > 0 {
			pkgStats.Scored, pkgStats.MedianScore, pkgStats.MinScore = true, median(scores), slices.Min(scores)
		}

		stats.Packages = append(stats.Packages, pkgStats)
	}

	stats.Weakest = weakest(functions, n)

	return stats
}

// weakest returns the n functions of functions with the lowest score below
// 100%, ties by more mutations against the score, then by path and name.
func weakest(functions []FunctionStats, n int) []FunctionStats {
	functions = slices.DeleteFunc(functions, func(f FunctionStats) bool {
		// Equivalent mutant: a count is never negative and a score never
		// above 1, so == 0 is <= 0 and >= 1 is == 1.
		return f.Scored() == 0 || f.Score() >= 1 //gooze:ignore comparison
	})

	slices.SortFunc(functions, func(a, b FunctionStats) int {
		return cmp.Or(cmp.Compare(a.Score(), b.Score()), cmp.Compare(b.Against(), a.Against()),
			strings.Compare(a.Path, b.Path), strings.Compare(a.Name, b.Name))
	})

	return functions[:min(n, len(functions))]
}

// Against counts the function's mutations that count against the score:
// survived, not covered, skipped, or timed out unless timeouts count as
// killed.
func (f FunctionStats) Against() int {
	against := f.Survived + f.NotCovered + f.Skipped
	if !f.TimeoutsKilled {
		against += f.Timeout
	}

	return against
}

// median returns the middle of scores, or the mean of the middle two of an
// even count. It sorts scores.
func median(scores []float64) float64 {
	slices.Sort(scores)

	mid := len(scores) / 2
	// Equivalent mutant: a remainder of a length is never negative.
	if len(scores)%2 == 0 { //gooze:ignore comparison
		return (scores[mid-1] + scores[mid]) / 2
	}

	return scores[mid]
}
