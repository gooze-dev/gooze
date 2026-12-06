package model

import (
	"time"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
	rpt "gooze.dev/pkg/gooze/pkg/report"
)

// Result represents the test results for mutations grouped by type.
type Result map[mgen.Type][]MutationOutcome

// MutationOutcome is the outcome of testing one mutation.
type MutationOutcome struct {
	MutationID string
	Status     rpt.TestStatus
	Err        error
	// KilledBy names the first test that failed on a killed mutation, or ""
	// when the output doesn't name one.
	KilledBy string
	// Rule names the built-in rule that holds an equivalent mutation for one.
	Rule string
	// Duration is how long the mutation's tests took; 0 when none ran.
	Duration time.Duration
}

// Report represents the result of testing a mutation source file.
type Report struct {
	Source rpt.Source
	Result Result
	Diff   *[]byte
	// Line is the source line of the mutation; 0 when unknown (old reports).
	Line int
	// Scope is set when only some lines of the source were tested.
	Scope *rpt.Scope
	// CacheKey is the version of the cache key a stored result was stored
	// with; 0 for a result tested now.
	CacheKey int
}

// CacheKeyVersion is the version of what a stored result's key covers: the
// source, its tests and, since v1.8.0, the other sources of its package.
// Bump it in a release that changes what the key covers or what a result
// means, so results stored with another key are tested again. Reports
// without a recorded version are of v1.8.0, version 2.
const CacheKeyVersion = 2

// StaleKey reports whether r was stored with another cache key than this
// gooze's: an older one, or a newer gooze's, whose key it can't check.
func (r Report) StaleKey() bool {
	return r.CacheKey != 0 && r.CacheKey != CacheKeyVersion
}
