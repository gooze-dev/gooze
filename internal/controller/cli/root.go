// Package cli provides the root command and CLI setup for gooze.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"log/slog"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"gooze.dev/pkg/gooze/internal/controller"
	configcmd "gooze.dev/pkg/gooze/internal/controller/cli/config"
	"gooze.dev/pkg/gooze/internal/controller/cli/report"
	"gooze.dev/pkg/gooze/internal/domain"
	m "gooze.dev/pkg/gooze/internal/model"
	"gooze.dev/pkg/gooze/pkg/config"
)

var workflow domain.Workflow
var publisher domain.ReportPublisher
var ui controller.UI

// Deps are what the commands run on: the domain's services wired on the
// adapters, and the few system facts the commands read. main builds them.
type Deps struct {
	Workflow       domain.Workflow
	Publisher      domain.ReportPublisher
	ReleaseChecker domain.ReleaseChecker
	// GoFlags returns the flags the go command reads from GOFLAGS.
	GoFlags func(ctx context.Context) string
	// MemoryLimitEnforced reports whether this system enforces
	// run.mutation_memory.
	MemoryLimitEnforced bool
	// ServeCacheProg serves the go command as its GOCACHEPROG, reading the
	// shared cache and writing gooze's own layer.
	ServeCacheProg func(in io.Reader, out io.Writer, shared, layer string) error
}

// Logging flags.
var verboseFlag bool
var logOutputFlag string

// reportsOutputDirFlag is a root-level flag shared by commands that read/write reports.
var reportsOutputDirFlag string

// noCacheFlag disables incremental caching when set.
var noCacheFlag bool

// noUpdateCheckFlagValue disables the newer-release check when set.
var noUpdateCheckFlagValue bool

// excludePatterns is a root-level flag that filters files for applicable commands.
var excludePatterns []string

func init() {
	configureRootFlags(rootCmd)

	ui = controller.NewUI(rootCmd, term.IsTerminal(os.Stdout.Fd()), term.IsTerminal(os.Stdin.Fd()))
}

// UI returns the user interface the commands report to, for main to wire
// the workflow with.
func UI() controller.UI {
	return ui
}

// setup gives the commands deps and adds those built on them to root.
func setup(root *cobra.Command, deps Deps) {
	useDeps(deps)
	addCommands(root)
}

// useDeps gives the commands deps.
func useDeps(deps Deps) {
	workflow, publisher, releaseChecker = deps.Workflow, deps.Publisher, deps.ReleaseChecker
	goFlags, memoryLimitEnforced, serveCacheProg = deps.GoFlags, deps.MemoryLimitEnforced, deps.ServeCacheProg
}

// addCommands adds to root the commands built on the deps: report, config
// and the cache program. They bind their flags to the config once.
func addCommands(root *cobra.Command) {
	root.AddCommand(report.New(report.Deps{
		Workflow:  workflow,
		Publisher: publisher,
		OutputKey: config.KeyOutput,
	}))

	root.AddCommand(newCacheProgCmd())

	root.AddCommand(configcmd.New(configcmd.Deps{
		EnvPrefix: envPrefix,
		FlagKeys: map[string]string{
			outputFlagName:    config.KeyOutput,
			noCacheFlagName:   config.KeyNoCache,
			noUpdateCheckFlag: config.KeyNoUpdateCheck,
			excludeFlagName:   config.KeyPathsExclude,
			logLevelFlagName:  config.KeyLogLevel,
		},
		Dir:      configFolderPath,
		FileName: config.FileName,
	}))
}

const pathPatternsHelp = `Supports Go-style path patterns:
  - ./...          recursively scan current directory
  - ./pkg/...      recursively scan pkg directory
  - ./cmd ./pkg    scan multiple directories`

const rootLongDescription = `Gooze is a mutation testing tool for Go that helps you assess the quality
of your test suite by introducing small changes (mutations) to your code
and verifying that your tests catch them.

` + pathPatternsHelp

const runLongDescription = `Run mutation testing for the given paths. With no paths, defaults to ./...
(the current module, recursively).

Use --estimate to list source files and applicable mutation counts without
running tests.

Use --ignored to list the mutants that //gooze:ignore directives keep from
being tested, with the reason= of each directive, then their counts by reason
and by mutagen. Paths, --mutagens, --diff and --run select them as for a run.

` + pathPatternsHelp

// rootCmd represents the base command when called without any subcommands.
var rootCmd = baseRootCmd()

func baseRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "gooze",
		Short:   "Go mutation testing tool",
		Long:    rootLongDescription,
		Version: currentVersion(),
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			// Flags and arguments are valid by now: a later error is a runtime
			// failure, so print only the error, not the usage.
			cmd.Root().SilenceUsage = true

			configureLogger(logOutputFlag, verboseFlag || viper.GetBool(config.KeyLogVerbose))
			startUpdateCheck(cmd)

			for _, warning := range unknownConfigKeys(viper.AllKeys()) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Warning: "+warning)
			}

			return validateConfig()
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			slog.Info("No command specified. Use --help to see available commands.")
			return cmd.Help()
		},
	}

	cmd.SetVersionTemplate("{{.Version}}\n")

	return cmd
}

func configureRootFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().
		StringVarP(
			&reportsOutputDirFlag, outputFlagName, "o",
			schemaDefault[string](config.KeyOutput),
			"output directory for mutation testing reports",
		)
	bindFlagToConfig(cmd.PersistentFlags().Lookup(outputFlagName), config.KeyOutput)

	cmd.PersistentFlags().BoolVar(&noCacheFlag, noCacheFlagName, schemaDefault[bool](config.KeyNoCache), "disable cached incremental runs (re-test everything)")
	bindFlagToConfig(cmd.PersistentFlags().Lookup(noCacheFlagName), config.KeyNoCache)

	cmd.PersistentFlags().BoolVar(&noUpdateCheckFlagValue, noUpdateCheckFlag, schemaDefault[bool](config.KeyNoUpdateCheck), "skip checking for a newer gooze release")
	bindFlagToConfig(cmd.PersistentFlags().Lookup(noUpdateCheckFlag), config.KeyNoUpdateCheck)

	cmd.PersistentFlags().StringArrayVarP(&excludePatterns, excludeFlagName, "x", schemaDefault[[]string](config.KeyPathsExclude), "exclude files matching regex (can be repeated)")
	bindFlagToConfig(cmd.PersistentFlags().Lookup(excludeFlagName), config.KeyPathsExclude)

	// Add verbose and log output flags (handled directly; not bound to Viper).
	cmd.PersistentFlags().BoolVarP(&verboseFlag, "verbose", "v", false, "enable verbose logging")
	cmd.PersistentFlags().StringVar(&logOutputFlag, "log-output", "", "path to the log output file")

	cmd.PersistentFlags().String(logLevelFlagName, schemaDefault[string](config.KeyLogLevel), "log severity: debug, info, warn or error; --verbose overrides it")
	bindFlagToConfig(cmd.PersistentFlags().Lookup(logLevelFlagName), config.KeyLogLevel)
}

// bindFlagToConfig wires a Cobra flag to a Viper key so config/env values feed the flag.
func bindFlagToConfig(flag *pflag.Flag, key string) {
	if flag == nil {
		cobra.CheckErr(fmt.Errorf("flag for config key %q not found", key))
		return
	}

	cobra.CheckErr(viper.BindPFlag(key, flag))
}

// Execute gives the commands deps, runs the one the arguments name and
// returns the code the process exits with. main calls it once.
func Execute(deps Deps) int {
	setup(rootCmd, deps)

	return int(execute())
}

// execute runs the root command and returns its exit code.
func execute() m.ExitCode {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := rootCmd.ExecuteContext(ctx)

	// Root's PersistentPreRunE silences usage once cobra accepted the flags
	// and arguments, so an error while usage is still on came before any
	// command ran. The code is read before stop, which also ends ctx.
	code := exitCode(ctx, err, !rootCmd.SilenceUsage)

	printUpdateNotice(ctx, rootCmd.ErrOrStderr())

	return code
}

func parsePaths(args []string) []m.Path {
	paths := make([]m.Path, 0, len(args))
	for _, arg := range args {
		paths = append(paths, m.Path(arg))
	}

	return paths
}
