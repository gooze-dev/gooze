package domain

import (
	"fmt"
	"strconv"
	"strings"
)

// goozeTestFlags are the go test flags gooze sets itself (-count, -vet,
// -overlay) or can't run with: -json changes the output gooze reads, and -c
// and -o build a test binary instead of running the tests.
// The coverage flags make go test instrument the files on disk and ignore
// -overlay, so every mutant would survive; a mutant's coverage is never read.
var goozeTestFlags = map[string]bool{
	"json": true, "count": true, "vet": true, "overlay": true, "c": true, "o": true,
	"cover": true, "coverpkg": true, "coverprofile": true, "covermode": true,
}

// ParseTestFlags returns the go test flags of run.test_flags: entries split at
// spaces. Each one must be a flag, with any value after =, so no package or
// stray value reaches go test, and none may be a flag gooze sets itself.
func ParseTestFlags(entries []string) ([]string, error) {
	var flags []string

	for _, entry := range entries {
		for _, flag := range strings.Fields(entry) {
			if !strings.HasPrefix(flag, "-") {
				return nil, notAFlag(flag)
			}

			// go test takes -test.x for -x too.
			name, _, _ := strings.Cut(strings.TrimLeft(flag, "-"), "=")
			name = strings.TrimPrefix(name, "test.")

			if goozeTestFlags[name] {
				return nil, fmt.Errorf("run.test_flags: gooze sets -%s itself or can't run with it", name)
			}

			flags = append(flags, flag)
		}
	}

	return flags, nil
}

// notAFlag explains a value that isn't a flag: after a flag it is the flag's
// value, which needs =.
func notAFlag(value string) error {
	if strings.ContainsAny(value, "./") {
		return fmt.Errorf("run.test_flags: %q is not a flag", value)
	}

	return fmt.Errorf("run.test_flags: %q is not a flag; write a flag's value with =, as in -skip=%s", value, value)
}

// TestCommand takes the extra flags of the go test commands that test mutants.
type TestCommand interface {
	SetTestFlags(flags []string)
	SetMemoryLimit(limit int64)
	SetDiskLimit(limit int64)
	// SkipTests leaves tests out of the go test runs of the package pkg (as
	// packageOf names it), for the rest of the run.
	SkipTests(pkg string, tests []string)
}

// WithTestFlags passes each run's TestArgs.TestFlags to command.
func WithTestFlags(command TestCommand) WorkflowOption {
	return func(w *workflow) {
		w.testCommand = command
	}
}

// TestFlagTags returns the build tags of the last -tags flag in flags, the
// one go test goes by, and nil when there is none.
func TestFlagTags(flags []string) []string {
	var tags []string

	for _, flag := range flags {
		if name, value, _ := strings.Cut(strings.TrimLeft(flag, "-"), "="); name == "tags" {
			tags = strings.Split(value, ",")
		}
	}

	return tags
}

// WithBuildTags passes each run's and estimate's EstimateArgs.BuildTags to
// tags, so files are selected with the tags the tests are built with.
func WithBuildTags(tags BuildTags) WorkflowOption {
	return func(w *workflow) {
		w.buildTags = tags
	}
}

// setBuildTags passes the build tags of args on.
func (w *workflow) setBuildTags(args EstimateArgs) {
	if w.buildTags != nil {
		w.buildTags.SetBuildTags(args.BuildTags)
	}
}

// coverageFlags make go test instrument the files on disk and ignore
// -overlay.
var coverageFlags = map[string]bool{"cover": true, "coverpkg": true, "coverprofile": true, "covermode": true}

// CheckGoFlags reports a coverage flag in goflags, the GOFLAGS of the
// environment, which every go test of the run would get: with it the tests
// never see a mutant.
func CheckGoFlags(goflags string) error {
	for _, flag := range strings.Fields(goflags) {
		// go test takes -test.x for -x too.
		name, value, _ := strings.Cut(strings.TrimLeft(flag, "-"), "=")
		name = strings.TrimPrefix(name, "test.")

		// Equivalent mutant: no coverage flag sorts before cover.
		if off, err := strconv.ParseBool(value); name == "cover" && err == nil && !off { //gooze:ignore comparison
			continue
		}

		if coverageFlags[name] {
			return fmt.Errorf("GOFLAGS: -%s makes go test ignore gooze's overlay, so no mutant would be tested; unset it for gooze", name)
		}
	}

	return nil
}
