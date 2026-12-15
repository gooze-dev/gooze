// Package config describes the schema of gooze's configuration file: every key
// gooze reads, its kind, default value, accepted range and documentation. It
// reads no files; tools such as editors use it to complete and validate
// gooze.yaml.
package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

// Field describes one key of the configuration file.
type Field struct {
	// Name is the key within its parent object, e.g. "parallel" for run.parallel.
	Name string
	// Kind is the type of value the key expects.
	Kind Kind
	// Default is the value gooze uses when the key is not set: a string, bool,
	// int, float64 or []string matching Kind, and nil for objects.
	Default any
	Init    any
	// Doc is a one-line description of the key.
	Doc string
	// Enum lists the accepted values of a KindEnum field, or of each item of
	// a KindStringList field (empty means any string).
	Enum []string
	// IntEnum reports whether a KindEnum field also accepts an integer.
	IntEnum bool
	// Min and Max, when non-nil, are the inclusive bounds of a KindInt,
	// KindFloat or IntEnum field's numeric value. CheckInt and CheckFloat
	// validate a value against them.
	Min *int
	Max *int
	// Children are the keys of a KindObject field.
	Children []Field
	// Unset reports that leaving the key out means something no value says,
	// such as "automatic" for report.oci.compat. DefaultFile writes it
	// commented out, so gooze config init doesn't set it.
	Unset bool
}

// Schema returns the top-level fields of the configuration file in the order
// gooze documents them. Each call returns a new copy.
func Schema() []Field {
	return []Field{
		{Name: KeyOutput, Kind: KindString, Default: DefaultReportsDir, Doc: "Directory where mutation reports are written."},
		{Name: KeyNoCache, Kind: KindBool, Default: false, Doc: "Disable incremental caching and force a full re-run."},
		{Name: KeyNoUpdateCheck, Kind: KindBool, Default: false, Doc: "Disable the check for a newer gooze release."},
		pathsField(),
		runField(),
		mutagenField(),
		aridField(),
		thresholdField(),
		reportField(),
		logField(),
	}
}

func pathsField() Field {
	return Field{Name: "paths", Kind: KindObject, Doc: "Path selection settings.", Children: []Field{
		{Name: "exclude", Kind: KindStringList, Default: []string{}, Doc: "Regular-expression patterns of files to skip (e.g. '^vendor/')."},
	}}
}

// aridRules are the families of arid code, arid.rules's values.
var aridRules = []string{"logging", "time", "flags", "metrics"}

func aridField() Field {
	return Field{Name: "arid", Kind: KindObject, Doc: "Arid code: code whose mutants only a test of a log text, a timeout, a flag default or a metric could kill.", Children: []Field{
		{
			Name: "enabled", Kind: KindBool, Default: false,
			Doc: "Don't mutate arid code, nor the conditions that only guard it. gooze run --ignored lists what is left out.",
		},
		{
			Name: "rules", Kind: KindStringList, Default: []string{}, Enum: slices.Clone(aridRules),
			Doc: "The arid code to leave out (" + strings.Join(aridRules, ", ") + "); empty leaves out all of it: logging calls (but those that exit or panic), time values handed to timers, timeouts and deadlines, flag definitions, and metrics and tracing calls.",
		},
		{
			Name: "calls", Kind: KindStringList, Default: []string{},
			Doc: "More calls to treat as arid, as receiver.Function: the receiver is an import path, a package name or the name of a variable or field, and either side may be * (e.g. 'example.com/app/audit.*' or '*.Tracef').",
		},
	}}
}

func mutagenField() Field {
	return Field{Name: "mutagen", Kind: KindObject, Doc: "Per-mutagen settings.", Children: []Field{
		{Name: "comparison", Kind: KindObject, Doc: "Settings of the comparison mutagen.", Children: []Field{
			{
				Name: "enum_bounds", Kind: KindBool, Default: false,
				Doc: "Treat the lowest and highest constant of a defined integer type as its bounds, so v == Lowest isn't mutated to v <= Lowest. Only safe when no value of the type is converted from an arbitrary integer.",
			},
			{
				Name: "subsumption", Kind: KindBool, Default: true,
				Doc: "Generate only the replacements of a comparison that subsume the others: for a < b, <= and !=, since a test that tells either from < also tells >, >= and == from it. false generates all five; change it with --no-cache once, since stored results hold the other set.",
			},
		}},
	}}
}

// Values that more than one setting shares.
const (
	offValue  = "off"
	fileValue = "file"
	autoValue = "auto"
)

// failFastPolicies are run.fail_fast's values, the default first.
var failFastPolicies = []string{offValue, "gate", fileValue, "first"}

// diffTestsPolicies are run.diff_tests's values, the default first.
var diffTestsPolicies = []string{fileValue, "unchanged", offValue}

func runField() Field {
	return Field{Name: "run", Kind: KindObject, Doc: "Mutation run settings.", Children: append([]Field{
		{
			Name: "parallel", Kind: KindEnum, Default: autoValue, IntEnum: true,
			Enum: []string{autoValue}, Min: new(1),
			Doc: "Number of concurrent mutation workers, or auto to use Go's GOMAXPROCS.",
		},
		{Name: "mutation_timeout", Kind: KindInt, Default: 120, Min: new(1), Doc: "Per-mutation timeout in seconds; with run.timeout_factor, the most a derived timeout can be."},
		{Name: "mutation_memory", Kind: KindInt, Default: 0, Init: 1024, Min: new(0), Doc: "Memory limit of a mutation's tests in MiB, all their processes together; above it they are killed and the mutation is reported as a timeout. 0 sets no limit of its own, but the tests of each mutant still stop at half of the memory of the machine or its container, which only a runaway mutant reaches. Linux only."},
		{Name: "mutation_disk", Kind: KindInt, Default: 0, Init: 1024, Min: new(0), Doc: "Disk space limit of a mutation's tests in MiB, for their temp files and their build; above it they are killed and the mutation is reported as a timeout. 0 is no limit."},
		{Name: "coverage_profile", Kind: KindString, Default: "", Doc: "Go coverage profile; mutations on uncovered lines are reported as not_covered without running tests."},
		{Name: "coverage_conditions", Kind: KindBool, Default: true, Doc: "With a coverage profile, also report the mutations of a condition as not_covered when the code it guards never ran: the body of an if or a for statement, or a case clause. false runs them."},
		{Name: diffName, Kind: KindString, Default: "", Doc: "Git ref to diff against; only lines changed since its merge base with HEAD are mutated. Requires git. Empty runs everything."},
		{
			Name: "diff_tests", Kind: KindEnum, Default: diffTestsPolicies[0], Enum: slices.Clone(diffTestsPolicies),
			Doc: "What a changed x_test.go does to a diff run's scope: file puts the whole x.go in scope, since its tests can kill mutants anywhere in it; unchanged does so only when x.go has no changed lines of its own; off keeps every file to its changed lines.",
		},
		{
			Name: "mutagens", Kind: KindStringList, Default: []string{},
			Enum: mgen.Names(),
			Doc:  "Mutagens to run (" + strings.Join(mgen.Names(), ", ") + "); empty runs the default ones, all but branch, statement, loop, return, strings, concurrency, call and body. They are the mutagens of a full run; --mutagens narrows a run to some, whose reports go to run/.",
		},
		{
			Name: "workspace", Kind: KindEnum, Default: "overlay", Enum: []string{"overlay", "deep-copy"},
			Doc: "How mutants are built: overlay tests them in the project through go test -overlay, without copying it; deep-copy tests them in a per-worker copy of the project, for tests that build the project's code in a subprocess, read its source files or write next to themselves.",
		},
		{
			Name: "fail_fast", Kind: KindEnum, Default: failFastPolicies[0], Enum: slices.Clone(failFastPolicies),
			Doc: "When a run stops before testing every mutant: off tests them all; gate stops once a threshold can no longer be met; file skips the rest of a file once it can no longer meet threshold.file; first stops at the first surviving mutant. Untested mutants are tested by the next run.",
		},
		{
			Name: "go_cache", Kind: KindEnum, Default: "isolated", Enum: []string{"isolated", "shared"},
			Doc: "Where the go command caches the builds of mutants: isolated keeps them in gooze's own cache (gooze/go-build in the user cache directory), which reads GOCACHE but never writes to it; shared writes them to GOCACHE. Without Go 1.24, or with GOCACHEPROG set, gooze uses shared.",
		},
		{
			Name: "go_cache_size", Kind: KindInt, Default: 2048, Min: new(0),
			Doc: "Size in MB that a run trims gooze's own Go build cache to when it ends, least recently used first; entries used in the last hour are kept.",
		},
		{
			Name: "go_cache_prewarm", Kind: KindBool, Default: false,
			Doc: "Build each package's tests once in GOCACHE before its mutants, so their dependencies are cached there. Only with go_cache: isolated.",
		},
	}, testRunFields()...)}
}

// testRunFields are the run settings of how a mutant's tests run.
func testRunFields() []Field {
	return []Field{
		{
			Name: "baseline_runs", Kind: KindInt, Default: 1, Min: new(1),
			Doc: "How many times each package's tests run without any mutation before its mutants; a test that fails in some runs and passes in others is flaky (see run.flaky).",
		},
		{
			Name: "flaky", Kind: KindEnum, Default: "fail", Enum: []string{"fail", "skip"},
			Doc: "What a run does with flaky tests: fail leaves the package's mutants untested and names the tests; skip tests them without the flaky tests, so more may survive, and lists them after the score; their results are cached like any other.",
		},
		{
			Name: "test_selection", Kind: KindEnum, Default: "package", Enum: []string{"package", "covering"},
			Doc: "Which tests run against a mutant: package runs every test of its package; covering runs only those that cover its line, mapped once per package by running each test with a coverage profile, and a line no test covers makes the mutant not covered. It assumes no test depends on what another one leaves behind.",
		},
		{
			Name: "timeout_factor", Kind: KindInt, Default: 10, Min: new(0),
			Doc: "Derives each package's mutant timeout from how long its tests take without any mutation: this many times as long, times run.parallel as that many mutants share the machine, at least 30 seconds and at most run.mutation_timeout, so a mutant that loops forever stops early in a fast suite. The baseline rebuilds the package and its tests as each mutant does, so the build counts too. With run.baseline_runs above 1 the slowest run counts. 0 uses run.mutation_timeout for every mutant. A mutant that times out is stored like any result.",
		},
		{
			Name: "diff_coverage", Kind: KindBool, Default: false,
			Doc: "In a --diff run, run each package's tests once with a coverage profile and report mutants on lines no test runs as not covered without testing them. not_covered doesn't count toward threshold max_survivors, so gate those runs on the score too. A test that runs code in a subprocess without passing on its environment (GOCOVERDIR) isn't seen: use the deep-copy workspace, which leaves this out, for such tests. run.test_selection: covering maps per test instead. Stored not_covered results stay until the file or its package's tests change.",
		},
		{
			Name: "timeout_retries", Kind: KindInt, Default: 0, Min: new(0),
			Doc: "How many times a mutant that timed out is tested again before it counts as a timeout: a slow machine or a flaky test can time out once, a mutant that loops forever every time. Only a passed deadline is retried, not a memory or disk limit; each retry costs up to a mutation timeout, counted in the run's time in timeouts.",
		},
		{
			Name: "test_flags", Kind: KindStringList, Default: []string{},
			Doc: "Extra go test flags for the tests of every mutant, e.g. -short, -race, -tags=integration or -skip=TestSlow; values after =. Not -json, -count, -vet, -overlay, -c, -o or the coverage flags, which gooze sets itself or can't run with.",
		},
	}
}

// thresholdField holds the quality gates. A command that fails one exits with
// code 3; 0 turns a threshold off.
func thresholdField() Field {
	return Field{Name: "threshold", Kind: KindObject, Doc: "Quality gates: minimum mutation scores in percent and the most surviving mutants allowed; failing one, gooze exits with code 3. 0 turns a threshold off.", Children: append(
		thresholdFields("the score of all mutations", "the average of the per-file scores", "the score every file must reach"),
		Field{
			Name: "max_survivors", Kind: KindInt, Default: 0, Min: new(0),
			Doc: "Most surviving mutants allowed; a --diff run counts the ones on its changed lines, unless threshold.diff.max_survivors sets their own cap.",
		},
		Field{
			Name: "timeouts", Kind: KindEnum, Default: "survived", Enum: []string{"survived", "killed"},
			Doc: "How timed-out mutants count in the score and every gate: survived (not killed) or killed, since a test that hangs on a mutant still detects it.",
		},
		Field{
			Name: diffName, Kind: KindObject, Doc: "Thresholds for --diff runs, scored on the changed lines; they replace the scores above there.",
			Children: append(thresholdFields("the changed lines' score", "the average of the changed files' scores", "the score every changed file must reach"),
				Field{
					Name: "max_survivors", Kind: KindInt, Default: 0, Min: new(0),
					Doc: "Most surviving mutants allowed on the changed lines; 0 uses threshold.max_survivors.",
				},
			),
		},
	)}
}

func thresholdFields(total, average, file string) []Field {
	percent := func(name, doc string) Field {
		return Field{Name: name, Kind: KindFloat, Default: 0.0, Min: new(0), Max: new(100), Doc: "Minimum for " + doc + "."}
	}

	return []Field{percent("total", total), percent("average", average), percent("file", file)}
}

// diffName names the diff settings: run.diff, threshold.diff and the diff gate.
const diffName = "diff"

func reportField() Field {
	return Field{Name: "report", Kind: KindObject, Doc: "Report output settings.", Children: []Field{
		{
			Name: "format", Kind: KindEnum, Default: "text", Enum: []string{"text", "github", "gitlab", "sarif", "codeclimate", "metrics"},
			Doc: "How gooze report view writes surviving mutants: text, github (workflow annotations on the lines, then the text summary), sarif (a SARIF 2.1.0 log for code scanning), codeclimate (a Code Climate JSON report for GitLab Code Quality; gitlab is the same) or metrics (the score and counts as a GitLab metrics report).",
		},
		{
			Name: "gate", Kind: KindEnum, Default: autoValue, Enum: []string{autoValue, diffName, "total", "none"},
			Doc: "Which scope's thresholds decide exit code 3 in gooze report view and merge: the changed lines of a --diff run (diff), the whole project (total) or neither (none). auto gates every scope shown: the reports' own, or both with gooze report merge --scope diff,total.",
		},
		{
			Name: "max_per_file", Kind: KindInt, Default: 0, Min: new(0),
			Doc: "Most lines with survivors gooze report view and merge list per file in the text summary and the github annotations, with a count of the rest; 0 lists every line. The other formats, the score and the thresholds take every survivor.",
		},
		{Name: "oci", Kind: KindObject, Doc: "How gooze report push packages reports for an OCI registry.", Children: []Field{
			{
				Name: "compat", Kind: KindBool, Default: false, Unset: true,
				Doc: "Push reports with only widely accepted media types (an unknown config and an application/tar+gzip layer), for registries such as GitLab's that reject custom ones. Unset, it is on for registry.gitlab.com and the compat_hosts; true or false sets it for every registry.",
			},
			{
				Name: "compat_hosts", Kind: KindStringList, Default: []string{},
				Doc: "Registry hosts, and their subdomains, that get compat mode without report.oci.compat (registry.gitlab.com always does).",
			},
		}},
	}}
}

func logField() Field {
	return Field{Name: "log", Kind: KindObject, Doc: "Logging settings.", Children: []Field{
		{Name: "filename", Kind: KindString, Default: ".gooze.log", Doc: "Log file path."},
		{
			Name: "level", Kind: KindEnum, Default: "info", IntEnum: true,
			Enum: []string{"debug", "info", "warn", "warning", "error"},
			Doc:  "Log severity: debug, info, warn or error, or a numeric slog level (-4 debug, 0 info, 4 warn, 8 error).",
		},
		{Name: "verbose", Kind: KindBool, Default: false, Doc: "Enable debug-level logging."},
		{Name: "max_size", Kind: KindInt, Default: 10, Doc: "Max log size in MiB before rotation."},
		{Name: "max_backups", Kind: KindInt, Default: 3, Doc: "Number of rotated log files to retain."},
		{Name: "max_age", Kind: KindInt, Default: 28, Doc: "Days to keep rotated logs."},
		{Name: "compress", Kind: KindBool, Default: true, Doc: "Gzip rotated logs."},
	}}
}

// CheckInt returns an error describing the violated bound when n is outside
// the field's Min and Max, e.g. "0 is out of range: must be at least 1", and nil
// otherwise or when the field has no bounds.
func (f Field) CheckInt(n int) error {
	if (f.Min == nil || n >= *f.Min) && (f.Max == nil || n <= *f.Max) {
		return nil
	}

	return fmt.Errorf("%d is out of range: %s", n, f.boundText())
}

// CheckFloat is CheckInt for a KindFloat value, e.g. "100.5 is out of range:
// must be between 0 and 100".
func (f Field) CheckFloat(x float64) error {
	if (f.Min == nil || x >= float64(*f.Min)) && (f.Max == nil || x <= float64(*f.Max)) {
		return nil
	}

	return fmt.Errorf("%s is out of range: %s", strconv.FormatFloat(x, 'f', -1, 64), f.boundText())
}

func (f Field) boundText() string {
	switch {
	case f.Min != nil && f.Max != nil && *f.Min == *f.Max:
		return fmt.Sprintf("must be %d", *f.Min)
	case f.Min != nil && f.Max != nil:
		return fmt.Sprintf("must be between %d and %d", *f.Min, *f.Max)
	case f.Min != nil:
		return fmt.Sprintf("must be at least %d", *f.Min)
	default:
		return fmt.Sprintf("must be at most %d", *f.Max)
	}
}

// Lookup returns the field at a dotted key such as "run.parallel".
func Lookup(key string) (Field, bool) {
	field := Field{Kind: KindObject, Children: Schema()}

	for name := range strings.SplitSeq(key, ".") {
		i := slices.IndexFunc(field.Children, func(child Field) bool { return child.Name == name })
		if i < 0 {
			return Field{}, false
		}

		field = field.Children[i]
	}

	return field, true
}
