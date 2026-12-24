package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/manifest"
	"github.com/ratoru/hledger-build/internal/runner"
)

var version = func() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}()

// ── Global flag variables (set by persistent flags on root command) ────────────

var (
	flagConfig   string
	flagForce    bool
	flagDryRun   bool
	flagFailFast bool
	flagJobs     int
	flagVerbose  bool
	flagQuiet    bool
)

// buildRootCmd constructs the root cobra command with all subcommands.
func buildRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:     "hledger-build",
		Version: version,
		Short:   "Incremental build system for hledger personal finance plain text accounting",
		Long: `hledger-build orchestrates the processing of raw bank data into hledger
journal files and reports.

Running without a subcommand is equivalent to 'hledger-build run'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPipeline(cmd.Context(), passAll)
		},
		SilenceUsage: true,
	}
	root.CompletionOptions.HiddenDefaultCmd = true

	// Persistent (global) flags available to all subcommands.
	pf := root.PersistentFlags()
	pf.StringVar(&flagConfig, "config", "", "path to config file (default: hledger-build.toml in cwd)")
	pf.BoolVar(&flagForce, "force", false, "rebuild all targets, ignoring cached hashes")
	pf.BoolVar(&flagDryRun, "dry-run", false, "print what would run without executing")
	pf.BoolVar(&flagFailFast, "fail-fast", false, "stop on first failure")
	pf.IntVarP(&flagJobs, "jobs", "j", 0, "parallel jobs (0 = NumCPU)")
	pf.BoolVarP(&flagVerbose, "verbose", "v", false, "print subprocess stdout/stderr inline")
	pf.BoolVarP(&flagQuiet, "quiet", "q", false, "suppress all output except errors")

	root.AddCommand(newRunCmd())
	root.AddCommand(newInitCmd())
	root.AddCommand(newAddCmd())
	root.AddCommand(newCleanCmd())
	root.AddCommand(newStatusCmd())
	root.AddCommand(newCheckCmd())
	root.AddCommand(newUnknownCmd())
	root.AddCommand(newCategorizeCmd())
	root.AddCommand(newConsolidateCmd())
	root.AddCommand(newMetricsCmd())

	return root
}

// ── Shared helpers ─────────────────────────────────────────────────────────────

// loadConfig reads the config file and applies CLI flag overrides.
func loadConfig() (*config.Config, error) {
	cfg, err := config.Load(flagConfig)
	if err != nil {
		return nil, fmt.Errorf("loading config: %w", err)
	}
	// Every path in the config and the build steps is relative to the project
	// root, so work from there, even when --config names a file elsewhere.
	if err := os.Chdir(cfg.ProjectRoot); err != nil {
		return nil, fmt.Errorf("changing to the project directory: %w", err)
	}
	// CLI flags override config-file values when explicitly set.
	if flagForce {
		cfg.Force = true
	}
	if flagDryRun {
		cfg.DryRun = true
	}
	if flagVerbose {
		cfg.Verbose = true
	}
	if flagQuiet {
		cfg.Quiet = true
	}
	if flagFailFast {
		cfg.FailFast = true
	}
	if flagJobs > 0 {
		cfg.Jobs = flagJobs
	}
	// Record the path to this binary so pass2 can invoke 'hledger-build metrics'.
	if exe, err := os.Executable(); err == nil {
		cfg.SelfBinary = exe
	}
	return cfg, nil
}

// manifestPath returns the path to the manifest file for this project.
func manifestPath(cfg *config.Config) string {
	return filepath.Join(cfg.ProjectRoot, cfg.Directories.Build, "manifest.json")
}

// loadManifest ensures the build directory exists and loads the manifest.
func loadManifest(path string) (*manifest.Manifest, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating build directory: %w", err)
	}
	mf, err := manifest.Load(path)
	if err != nil {
		return nil, fmt.Errorf("loading manifest: %w", err)
	}
	return mf, nil
}

// runOpts converts the loaded config to RunOpts for the runner.
func runOpts(cfg *config.Config) runner.RunOpts {
	return runner.RunOpts{
		Jobs:     cfg.Jobs,
		Force:    cfg.Force,
		DryRun:   cfg.DryRun,
		Verbose:  cfg.Verbose,
		Quiet:    cfg.Quiet,
		FailFast: cfg.FailFast,
	}
}

// ── hledger version check ──────────────────────────────────────────────────────

// minHledgerVersion is the oldest hledger that has everything hledger-build
// relies on: lot tracking, charts, and 'run' writing HTML. 2.0 is refused
// because it could misread large lot costs, giving wrong gains; before 2.0.2,
// 'hledger get' didn't warn about unsafe getprices scripts.
var minHledgerVersion = [3]int{2, 0, 2}

// checkHledgerVersion runs `binary --version` and returns an error if the
// reported version is too old.
func checkHledgerVersion(ctx context.Context, binary string) error {
	_, err := hledgerVersion(ctx, binary)
	return err
}

// hledgerVersion runs `binary --version`, checks that it is new enough, and
// returns its version line, eg "hledger 2.0.2, mac-aarch64".
func hledgerVersion(ctx context.Context, binary string) (string, error) {
	out, err := exec.CommandContext(ctx, binary, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("%q not found or failed to run: %w", binary, err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	ver, verStr, err := parseHledgerVersion(line)
	if err != nil {
		return "", fmt.Errorf("could not parse version from %q --version output %q: %w", binary, line, err)
	}
	if slices.Compare(ver[:], minHledgerVersion[:]) < 0 {
		return "", fmt.Errorf("%q is version %s, but hledger-build needs hledger 2 (>= %d.%d.%d); "+
			"see https://hledger.org/install.html", binary, verStr,
			minHledgerVersion[0], minHledgerVersion[1], minHledgerVersion[2])
	}
	return line, nil
}

// toolchainID identifies the tools that build the outputs: the hledger
// version and this hledger-build binary (by content, so that development
// builds count too). It goes into every step's cache key, so upgrading either
// rebuilds everything without --force. It also checks the hledger version.
func toolchainID(ctx context.Context, cfg *config.Config) (string, error) {
	hl, err := hledgerVersion(ctx, cfg.HledgerBinary)
	if err != nil {
		return "", err
	}
	self := version
	if exe, err := os.Executable(); err == nil {
		if sum, err := fileSHA256(exe); err == nil {
			self = sum
		}
	}
	return hl + " | hledger-build " + self, nil
}

// fileSHA256 returns the hex SHA-256 of a file's contents.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// parseHledgerVersion extracts major.minor.patch from a version line such as
// "hledger 1.52.4, mac-aarch64", "hledger 2.0, linux-x64" or
// "hledger 1.99.6-gc3a608c2b-20261101, mac-aarch64". It also returns the
// version as written.
func parseHledgerVersion(line string) ([3]int, string, error) {
	var ver [3]int
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return ver, "", errors.New("no version number")
	}
	verStr := strings.TrimRight(parts[1], ",")
	core, _, _ := strings.Cut(verStr, "-") // drop "-g<commit>-<date>" suffixes
	segments := strings.Split(core, ".")
	if len(segments) < 2 {
		return ver, verStr, errors.New("expected MAJOR.MINOR")
	}
	for i := 0; i < len(segments) && i < 3; i++ {
		n, err := strconv.Atoi(segments[i])
		if err != nil {
			return ver, verStr, fmt.Errorf("bad version component %q", segments[i])
		}
		ver[i] = n
	}
	return ver, verStr, nil
}

// relOrAbs returns path relative to base, falling back to absolute on error.
func relOrAbs(base, path string) string {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	return rel
}
