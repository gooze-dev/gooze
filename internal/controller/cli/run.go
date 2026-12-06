package cli

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"gooze.dev/pkg/gooze/internal/controller/cli/report"
	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
	"gooze.dev/pkg/gooze/pkg/config"
	mgen "gooze.dev/pkg/gooze/pkg/mutagen"
)

const mebibyteShift = 20

var mutationTimeoutFlag int64
var mutationMemoryFlag int64
var mutationDiskFlag int64
var runParallelFlag string
var runShardFlag string
var runEstimateFlag bool
var runCoverageProfileFlag string

var runCoverageConditionsFlag bool
var runDiffFlag string

// runPatternFlag (--run) and runMutagensFlag (--mutagens) narrow a run to
// some functions and mutagens. --run is a flag only, like go test -run.
var runPatternFlag string
var runMutagensFlag []string

// runMutagensFlagSet is the --mutagens flag of the last run command made: set
// on the command line it narrows the run, while run.mutagens from the config
// file or the environment names the mutagens of the project's full run.
var runMutagensFlagSet *pflag.Flag
var runWorkspaceFlag string
var runFailFastFlag string
var runDiffTestsFlag string
var runGoCacheFlag string
var runGoCacheSizeFlag int
var runGoCachePrewarmFlag bool
var runTestFlagsFlag []string

// errRunWithShard rejects --run with --shard: a run of a few functions is too
// small to split across jobs.
var errRunWithShard = errors.New("--run can't be combined with --shard: a function-level run is small, so run it in one job")

// runCmd represents the run command.
var runCmd = newRunCmd()

func newRunCmd() *cobra.Command {
	var thresholds, diffThresholds report.ThresholdFlags

	cmd := &cobra.Command{
		Use:   "run [paths...]",
		Short: "Run mutation testing",
		Long:  runLongDescription,
		RunE: func(cmd *cobra.Command, args []string) error {
			estimateArgs, testFlags, err := runScanArgs(args)
			if err != nil {
				return err
			}

			if runIgnoredFlag {
				return runIgnored(cmd, estimateArgs)
			}

			if runEstimateFlag {
				return workflow.Estimate(cmd.Context(), estimateArgs)
			}

			shardIndex, totalShards, err := parseShardFlag(runShardFlag)
			if err != nil {
				return err
			}

			if (domain.TestArgs{TotalShardCount: totalShards}).Sharded() && estimateArgs.Run != "" {
				return usageError(errRunWithShard)
			}

			minimums, err := runThresholds(cmd, estimateArgs.Diff != "", thresholds, diffThresholds)
			if err != nil {
				return err
			}

			// Only the mutants' tests ignore the overlay under coverage.
			if err := domain.CheckGoFlags(goFlags(cmd.Context())); err != nil {
				return usageError(err)
			}

			testArgs := runTestArgs(estimateArgs, shardIndex, totalShards, minimums)
			testArgs.TestFlags = testFlags

			return startTest(cmd, testArgs)
		},
	}

	thresholds, diffThresholds = configureRunFlags(cmd)
	addIgnoredFlag(cmd)
	addAridFlag(cmd)

	return cmd
}

// runTestArgs builds the arguments of a test run from the parsed flags and
// the config.
func runTestArgs(estimateArgs domain.EstimateArgs, shardIndex, totalShards int, minimums domain.Thresholds) domain.TestArgs {
	return domain.TestArgs{
		EstimateArgs:       estimateArgs,
		Reports:            estimateArgs.Reports,
		Threads:            parallelWorkers(viper.Get(config.KeyRunParallel)),
		ShardIndex:         shardIndex,
		TotalShardCount:    totalShards,
		MutationTimeout:    time.Duration(configInt(config.KeyRunMutationTimeout)) * time.Second,
		MutationMemory:     int64(configInt(config.KeyRunMutationMemory)) << mebibyteShift,
		MutationDisk:       int64(configInt(config.KeyRunMutationDisk)) << mebibyteShift,
		CoverageProfile:    m.Path(viper.GetString(config.KeyRunCoverageProfile)),
		CoverageConditions: viper.GetBool(config.KeyRunCoverageConditions),
		Workspace:          domain.WorkspaceMode(viper.GetString(config.KeyRunWorkspace)),
		Thresholds:         minimums,
		FailFast:           domain.FailFast(viper.GetString(config.KeyRunFailFast)),
		BaselineRuns:       configInt(config.KeyRunBaselineRuns),
		Flaky:              domain.FlakyPolicy(viper.GetString(config.KeyRunFlaky)),
		TestSelection:      domain.TestSelection(viper.GetString(config.KeyRunTestSelection)),
		TimeoutRetries:     configInt(config.KeyRunTimeoutRetries),
		TimeoutFactor:      configInt(config.KeyRunTimeoutFactor),
		DiffCoverage:       viper.GetBool(config.KeyRunDiffCoverage),
	}
}

// parallelWorkers resolves run.parallel: a whole number uses that many workers;
// auto (or empty) uses Go's GOMAXPROCS.
func parallelWorkers(value any) int {
	if n, err := wholeNumber(value); err == nil {
		return n
	}

	return runtime.GOMAXPROCS(0)
}

func init() {
	rootCmd.AddCommand(runCmd)
}

// configureCoverageFlags adds the flags of a run with a coverage profile.
func configureCoverageFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&runCoverageProfileFlag, coverageProfileFlagName, schemaDefault[string](config.KeyRunCoverageProfile), "path to a Go coverage profile; mutations on uncovered lines are reported as not_covered without running tests")
	bindFlagToConfig(cmd.Flags().Lookup(coverageProfileFlagName), config.KeyRunCoverageProfile)
	cmd.Flags().BoolVar(&runCoverageConditionsFlag, coverageConditionsFlagName, schemaDefault[bool](config.KeyRunCoverageConditions), "with --coverage-profile, also report the mutations of a condition as not_covered when the code it guards never ran")
	bindFlagToConfig(cmd.Flags().Lookup(coverageConditionsFlagName), config.KeyRunCoverageConditions)
}

// configureDiffFlags adds the flags that set a diff run's scope.
func configureDiffFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&runDiffFlag, diffFlagName, schemaDefault[string](config.KeyRunDiff), "git ref to diff against; mutate only lines changed since its merge base with HEAD (requires git)")
	bindFlagToConfig(cmd.Flags().Lookup(diffFlagName), config.KeyRunDiff)
	cmd.Flags().StringVar(&runDiffTestsFlag, diffTestsFlagName, schemaDefault[string](config.KeyRunDiffTests), "with --diff, what a changed x_test.go puts in scope: file (all of x.go), unchanged (all of x.go only when it has no changed lines of its own) or off (changed lines only)")
	bindFlagToConfig(cmd.Flags().Lookup(diffTestsFlagName), config.KeyRunDiffTests)
}

// configureRunFlags adds run's flags and returns its threshold flags: the
// plain ones, and the ones for --diff runs.
func configureRunFlags(cmd *cobra.Command) (report.ThresholdFlags, report.ThresholdFlags) {
	cmd.Flags().Int64Var(&mutationTimeoutFlag, mutationTimeoutFlagName, int64(schemaDefault[int](config.KeyRunMutationTimeout)), "timeout duration for testing a mutation in seconds; with run.timeout_factor, the most a derived timeout can be")
	bindFlagToConfig(cmd.Flags().Lookup(mutationTimeoutFlagName), config.KeyRunMutationTimeout)

	cmd.Flags().Int64Var(&mutationMemoryFlag, mutationMemoryFlagName, int64(schemaDefault[int](config.KeyRunMutationMemory)), "memory limit of a mutation's tests in MiB, all their processes together; 0, the default, stops them at half of the memory of the machine or container (linux only)")
	bindFlagToConfig(cmd.Flags().Lookup(mutationMemoryFlagName), config.KeyRunMutationMemory)

	cmd.Flags().Int64Var(&mutationDiskFlag, mutationDiskFlagName, int64(schemaDefault[int](config.KeyRunMutationDisk)), "disk space limit of a mutation's tests in MiB, for their temp files and their build; 0, the default, is no limit")
	bindFlagToConfig(cmd.Flags().Lookup(mutationDiskFlagName), config.KeyRunMutationDisk)

	cmd.Flags().StringVarP(&runParallelFlag, runParallelFlagName, "p", schemaDefault[string](config.KeyRunParallel), "number of parallel workers for mutation testing, or auto to use Go's GOMAXPROCS")
	bindFlagToConfig(cmd.Flags().Lookup(runParallelFlagName), config.KeyRunParallel)
	cmd.Flags().StringVarP(&runShardFlag, "shard", "s", "", "shard index and total shard count in the format INDEX/TOTAL (e.g., 0/3)")
	cmd.Flags().BoolVar(&runEstimateFlag, "estimate", false, "list source files and applicable mutation counts without running tests")

	configureCoverageFlags(cmd)
	configureDiffFlags(cmd)

	cmd.Flags().StringVar(&runPatternFlag, runFlagName, "", "mutate only functions matching this regular expression, as for go test -run (matches Name, or Type.Name for methods)")

	cmd.Flags().StringSliceVar(&runMutagensFlag, mutagensFlagName, schemaDefault[[]string](config.KeyRunMutagens), "narrow the run to these mutagens, comma-separated, in place of run.mutagens; its reports go to run/: "+strings.Join(mgen.Names(), ", "))
	runMutagensFlagSet = cmd.Flags().Lookup(mutagensFlagName)
	bindFlagToConfig(runMutagensFlagSet, config.KeyRunMutagens)

	cmd.Flags().StringVar(&runWorkspaceFlag, workspaceFlagName, schemaDefault[string](config.KeyRunWorkspace), "how mutants are built: overlay (go test -overlay in the project) or deep-copy (a copy of the project per worker, for tests that build the code in a subprocess or read source files)")
	bindFlagToConfig(cmd.Flags().Lookup(workspaceFlagName), config.KeyRunWorkspace)

	cmd.Flags().StringVar(&runFailFastFlag, failFastFlagName, schemaDefault[string](config.KeyRunFailFast), "when to stop before testing every mutant: off, gate (once a --threshold-* gate can't be met), file (skip a file once it can't meet --threshold-file) or first (at the first survivor)")
	bindFlagToConfig(cmd.Flags().Lookup(failFastFlagName), config.KeyRunFailFast)

	cmd.Flags().StringVar(&runGoCacheFlag, goCacheFlagName, schemaDefault[string](config.KeyRunGoCache), "where mutant builds are cached: isolated (gooze's own cache, reading GOCACHE without writing to it) or shared (GOCACHE)")
	bindFlagToConfig(cmd.Flags().Lookup(goCacheFlagName), config.KeyRunGoCache)
	cmd.Flags().IntVar(&runGoCacheSizeFlag, goCacheSizeFlagName, schemaDefault[int](config.KeyRunGoCacheSize), "size in MB that gooze's own Go build cache is trimmed to after a run")
	bindFlagToConfig(cmd.Flags().Lookup(goCacheSizeFlagName), config.KeyRunGoCacheSize)
	cmd.Flags().BoolVar(&runGoCachePrewarmFlag, goCachePrewarmFlagName, schemaDefault[bool](config.KeyRunGoCachePrewarm), "build each package once in GOCACHE before its mutants, so their dependencies are cached there")
	bindFlagToConfig(cmd.Flags().Lookup(goCachePrewarmFlagName), config.KeyRunGoCachePrewarm)

	cmd.Flags().StringArrayVar(&runTestFlagsFlag, testFlagsFlagName, schemaDefault[[]string](config.KeyRunTestFlags), "extra go test flags for every mutant's tests, repeatable or space-separated, values after = (e.g. --test-flags \"-short -tags=integration\")")
	bindFlagToConfig(cmd.Flags().Lookup(testFlagsFlagName), config.KeyRunTestFlags)

	return report.AddThresholdFlags(cmd, "threshold", "threshold"),
		report.AddThresholdFlags(cmd, "threshold.diff", "threshold-diff")
}

// runThresholds returns the thresholds of a run, the --diff ones for a --diff run.
func runThresholds(cmd *cobra.Command, diff bool, plain, diffOnly report.ThresholdFlags) (domain.Thresholds, error) {
	minimums, diffMinimums, err := report.ReadGates(cmd, plain, diffOnly)
	if err != nil {
		return domain.Thresholds{}, err
	}

	if diff {
		return diffMinimums, nil
	}

	return minimums, nil
}

// runScanArgs returns the scan settings of a run with its go test flags,
// whose build tags select the files to mutate. A go test flag gooze sets
// itself or an unknown arid rule is a usage error.
func runScanArgs(args []string) (domain.EstimateArgs, []string, error) {
	estimateArgs := runEstimateArgs(args)

	testFlags, err := domain.ParseTestFlags(viper.GetStringSlice(config.KeyRunTestFlags))
	if err != nil {
		return estimateArgs, nil, usageError(err)
	}

	estimateArgs.BuildTags = domain.TestFlagTags(testFlags)
	estimateArgs.Arid, err = aridOptions()

	return estimateArgs, testFlags, err
}

// runEstimateArgs builds the scan settings shared by --estimate and a run
// from the path arguments and config. No paths means ./..., the current
// module recursively.
func runEstimateArgs(args []string) domain.EstimateArgs {
	if len(args) == 0 {
		args = []string{"./..."}
	}

	mutagens, projectMutagens := viper.GetStringSlice(config.KeyRunMutagens), []string(nil)
	if runMutagensFlagSet == nil || !runMutagensFlagSet.Changed {
		mutagens, projectMutagens = nil, mutagens
	}

	return domain.EstimateArgs{
		Paths:     parsePaths(args),
		Exclude:   viper.GetStringSlice(config.KeyPathsExclude),
		UseCache:  !viper.GetBool(config.KeyNoCache),
		Reports:   m.Path(viper.GetString(config.KeyOutput)),
		Diff:      viper.GetString(config.KeyRunDiff),
		DiffTests: domain.DiffTests(viper.GetString(config.KeyRunDiffTests)),
		Run:       runPatternFlag,
		Mutagens:  mutagens,

		ProjectMutagens: projectMutagens,

		EnumBounds:      viper.GetBool(config.KeyMutagenComparisonEnumBounds),
		AllReplacements: !viper.GetBool(config.KeyMutagenComparisonSubsumption),
		GoCache: domain.GoCache{
			Mode:    domain.GoCacheMode(viper.GetString(config.KeyRunGoCache)),
			SizeMB:  configInt(config.KeyRunGoCacheSize),
			Prewarm: viper.GetBool(config.KeyRunGoCachePrewarm),
		},
	}
}

// parseShardFlag parses INDEX/TOTAL; an empty value means no sharding.
func parseShardFlag(shard string) (int, int, error) {
	if shard == "" {
		return 0, 1, nil
	}

	var index, total int

	_, err := fmt.Sscanf(shard, "%d/%d", &index, &total)
	if err != nil || fmt.Sprintf("%d/%d", index, total) != strings.TrimSpace(shard) {
		return 0, 0, usageError(fmt.Errorf("invalid --shard %q: expected INDEX/TOTAL (e.g. 0/3)", shard))
	}

	if index < 0 || index >= total {
		return 0, 0, usageError(fmt.Errorf("invalid --shard %q: index must satisfy 0 <= INDEX < TOTAL", shard))
	}

	return index, total, nil
}

// startTest runs the mutation tests of testArgs, after warning about a memory
// limit this system can't enforce.
func startTest(cmd *cobra.Command, testArgs domain.TestArgs) error {
	_, _ = fmt.Fprint(cmd.ErrOrStderr(), memoryLimitWarning(testArgs.MutationMemory, memoryLimitEnforced))

	return workflow.Test(cmd.Context(), testArgs)
}

// memoryLimitEnforced reports whether this system enforces
// run.mutation_memory (see Deps); tests set it.
var memoryLimitEnforced bool

// goFlags returns the flags the go command reads from GOFLAGS (see Deps).
var goFlags = func(context.Context) string { return "" }

// memoryLimitWarning warns, once per run, that run.mutation_memory is set on a
// system that can't enforce it; "" otherwise.
func memoryLimitWarning(memory int64, enforced bool) string {
	// Equivalent mutant: run.mutation_memory is never negative.
	if memory == 0 || enforced { //gooze:ignore comparison
		return ""
	}

	return "Warning: run.mutation_memory is only enforced on Linux; on this system a mutant's tests can use all the memory until the mutation timeout. Set it to 0 to silence this.\n"
}
