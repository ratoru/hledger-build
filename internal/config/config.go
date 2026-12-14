// Package config provides configuration loading and discovery for hledger-build.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

// Directories holds configurable directory name overrides.
type Directories struct {
	Sources string `mapstructure:"sources"`
	Reports string `mapstructure:"reports"`
	Raw     string `mapstructure:"raw"`
	Cleaned string `mapstructure:"cleaned"`
	Journal string `mapstructure:"journal"`
	Build   string `mapstructure:"build"`
	Prices  string `mapstructure:"prices"`
	Manual  string `mapstructure:"manual"`
}

// SourceOverride holds per-source settings.
type SourceOverride struct {
	// ExtraDeps are files (relative to the source directory) that a source's
	// preprocess or convert script reads, so changing them reconverts it.
	ExtraDeps []string `mapstructure:"extra_deps"`
}

// BuiltinReport describes a standard hledger report generated per year.
type BuiltinReport struct {
	Args    []string `mapstructure:"args"`
	Enabled bool     `mapstructure:"enabled"`
}

// Dashboard describes an HTML report page rendered by a single
// 'hledger run -O html' invocation. Each section is one hledger command line
// (without the leading "hledger"); add --chart to a section to draw it.
type Dashboard struct {
	Enabled  bool       `mapstructure:"enabled"`
	Sections [][]string `mapstructure:"sections"`
}

// MetricsAccounts holds account query strings used by the metrics report.
type MetricsAccounts struct {
	ExcludeExpenses []string `mapstructure:"exclude_expenses"`
	ExcludeRevenue  []string `mapstructure:"exclude_revenue"`
	CashAssets      string   `mapstructure:"cash_assets"`
}

// MetricsReport configures the built-in monthly financial metrics report.
type MetricsReport struct {
	Enabled    bool            `mapstructure:"enabled"`
	FireFactor int             `mapstructure:"fire_factor"`
	Age        int             `mapstructure:"age"`
	Currency   string          `mapstructure:"currency"`
	Accounts   MetricsAccounts `mapstructure:"accounts"`
}

// CustomReport is a user-defined report: a command whose stdout becomes one
// output file. It is rebuilt whenever the main journal or anything it
// includes changes. If the main journal includes the output itself (a
// generated journal, eg mortgage interest), the report is run before the
// others, which read it.
type CustomReport struct {
	Name   string   `mapstructure:"name"`
	Output string   `mapstructure:"output"` // under reports/, or project-root-relative with "./"
	Script string   `mapstructure:"script"` // "hledger" means the configured hledger binary
	Args   []string `mapstructure:"args"`
}

// Reports holds the built-in report configurations.
type Reports struct {
	// Plain-text journals, kept for reviewing changes with git diff.
	Transactions BuiltinReport `mapstructure:"transactions"` // {year}-all.journal
	Unknown      BuiltinReport `mapstructure:"unknown"`      // {year}-unknown.journal

	// HTML dashboards with charts.
	Year     Dashboard `mapstructure:"year"`     // {year}.html
	Overview Dashboard `mapstructure:"overview"` // overview.html

	// Budget is appended as a section to the year dashboard when enabled.
	Budget  BuiltinReport `mapstructure:"budget"`
	Metrics MetricsReport `mapstructure:"metrics"` // {year}-metrics.html
}

// Config is the root configuration struct.
type Config struct {
	// Overrideable via config file or CLI flags
	FirstYear     int    `mapstructure:"first_year"`
	CurrentYear   int    `mapstructure:"current_year"`
	HledgerBinary string `mapstructure:"hledger_binary"`
	MainJournal   string `mapstructure:"main_journal"`
	Jobs          int    `mapstructure:"jobs"`
	// Checks are extra 'hledger check' names (eg ordereddates) or assert
	// rules that 'hledger-build check' runs on top of --strict.
	Checks []string `mapstructure:"checks"`

	// CLI-only flags (not stored in config file)
	Force    bool `mapstructure:"-"`
	DryRun   bool `mapstructure:"-"`
	Verbose  bool `mapstructure:"-"`
	Quiet    bool `mapstructure:"-"`
	FailFast bool `mapstructure:"-"`

	Directories   Directories               `mapstructure:"directories"`
	Sources       map[string]SourceOverride `mapstructure:"sources"`
	Reports       Reports                   `mapstructure:"reports"`
	CustomReports []CustomReport            `mapstructure:"custom_reports"`

	// Computed at load time (not from config file)
	ProjectRoot       string   `mapstructure:"-"`
	DiscoveredSources []string `mapstructure:"-"`
	SelfBinary        string   `mapstructure:"-"`
}

// defaultReports returns built-in report definitions with their default args.
//
//nolint:goconst // a table of hledger command lines reads best with literal flags
func defaultReports() Reports {
	return Reports{
		Transactions: BuiltinReport{Args: []string{"print"}, Enabled: true},
		Unknown:      BuiltinReport{Args: []string{"print", "unknown"}, Enabled: true},
		Year: Dashboard{Enabled: true, Sections: [][]string{
			{"incomestatement", "--monthly", "--row-total", "--cost", "--chart=net"},
			{"balance", "type:X", "--depth", "2", "--sort-amount", "--cost", "--chart"},
			{"balancesheet", "--monthly", "--market", "--infer-market-prices", "--chart=net"},
			{"cashflow", "--monthly", "--chart=net"},
			{"holdings", "--chart"},
			{"transactions", "unknown"},
		}},
		Overview: Dashboard{Enabled: true, Sections: [][]string{
			{"balancesheet", "--yearly", "--market", "--infer-market-prices", "--chart=net"},
			{"incomestatement", "--yearly", "--cost", "--chart=net"},
			{"holdings", "--chart"},
		}},
		Budget: BuiltinReport{
			Args:    []string{"balance", "--budget", "--monthly", "--no-elide", "--cost", "type:X"},
			Enabled: false,
		},
	}
}

// Load reads configuration from path (or searches for hledger-build.toml in cwd
// if path is empty), applies defaults, and discovers sources/years/rules.
func Load(path string) (*Config, error) {
	v := viper.New()

	// Set defaults
	v.SetDefault("hledger_binary", "hledger")
	v.SetDefault("main_journal", "main.journal")
	v.SetDefault("jobs", 0)
	v.SetDefault("directories.sources", "sources")
	v.SetDefault("directories.reports", "reports")
	v.SetDefault("directories.raw", "raw")
	v.SetDefault("directories.cleaned", "cleaned")
	v.SetDefault("directories.journal", "journal")
	v.SetDefault("directories.build", ".build")
	v.SetDefault("directories.prices", "prices")
	v.SetDefault("directories.manual", "_manual")
	// Reports are enabled by default; users must explicitly set enabled=false to disable.
	v.SetDefault("reports.transactions.enabled", true)
	v.SetDefault("reports.unknown.enabled", true)
	v.SetDefault("reports.year.enabled", true)
	v.SetDefault("reports.overview.enabled", true)
	v.SetDefault("reports.budget.enabled", false)
	v.SetDefault("reports.metrics.enabled", true)
	v.SetDefault("reports.metrics.fire_factor", 25)
	v.SetDefault("reports.metrics.accounts.exclude_expenses", []string{"expenses:taxes"})
	// type:G excludes capital gains (hledger's Gain account type) from income.
	v.SetDefault("reports.metrics.accounts.exclude_revenue", []string{"revenue:gift", "type:G"})
	v.SetDefault("reports.metrics.accounts.cash_assets", "assets:cash")

	var projectRoot string
	if path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolving config path: %w", err)
		}
		projectRoot = filepath.Dir(abs)
		v.SetConfigFile(abs)
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("getting working directory: %w", err)
		}
		projectRoot = cwd
		v.AddConfigPath(cwd)
		v.SetConfigName("hledger-build")
		v.SetConfigType("toml")
	}

	// Read config — missing file is OK (zero-config happy path)
	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) && !os.IsNotExist(err) {
			return nil, fmt.Errorf("reading config: %w", err)
		}
	}

	// Unknown keys are errors, so a typo doesn't silently do nothing.
	var cfg Config
	if err := v.Unmarshal(&cfg, func(dc *mapstructure.DecoderConfig) { dc.ErrorUnused = true }); err != nil {
		msg := strings.ReplaceAll(err.Error(), "'config.Config' has invalid keys", "unknown settings")
		msg = strings.ReplaceAll(msg, "has invalid keys", "has unknown settings")
		return nil, fmt.Errorf("reading %s: %s", filepath.Base(v.ConfigFileUsed()), msg)
	}
	if err := validateCustomReports(cfg.CustomReports); err != nil {
		return nil, err
	}

	cfg.ProjectRoot = projectRoot

	// Apply default args for any report that doesn't have custom args.
	// Only the Args field is updated so that an explicit enabled=false in the
	// config is never silently overwritten.
	defaults := defaultReports()
	if len(cfg.Reports.Transactions.Args) == 0 {
		cfg.Reports.Transactions.Args = defaults.Transactions.Args
	}
	if len(cfg.Reports.Unknown.Args) == 0 {
		cfg.Reports.Unknown.Args = defaults.Unknown.Args
	}
	if len(cfg.Reports.Budget.Args) == 0 {
		cfg.Reports.Budget.Args = defaults.Budget.Args
	}
	if len(cfg.Reports.Year.Sections) == 0 {
		cfg.Reports.Year.Sections = defaults.Year.Sections
	}
	if len(cfg.Reports.Overview.Sections) == 0 {
		cfg.Reports.Overview.Sections = defaults.Overview.Sections
	}

	// Resolve jobs default
	if cfg.Jobs <= 0 {
		cfg.Jobs = runtime.NumCPU()
	}

	// Discover sources
	sources, err := discoverSources(projectRoot, cfg.Directories)
	if err != nil {
		return nil, fmt.Errorf("discovering sources: %w", err)
	}
	cfg.DiscoveredSources = sources

	// Discover year range if not set in config
	if cfg.FirstYear == 0 || cfg.CurrentYear == 0 {
		first, current, err := discoverYears(projectRoot, cfg.Directories, sources)
		if err != nil {
			return nil, fmt.Errorf("discovering years: %w", err)
		}
		if cfg.FirstYear == 0 {
			cfg.FirstYear = first
		}
		if cfg.CurrentYear == 0 {
			cfg.CurrentYear = current
		}
	}

	return &cfg, nil
}

// validateCustomReports checks that each custom report names its output and
// script.
func validateCustomReports(reports []CustomReport) error {
	for i, cr := range reports {
		name := cr.Name
		if name == "" {
			name = fmt.Sprintf("#%d", i+1)
		}
		if cr.Output == "" || cr.Script == "" {
			return fmt.Errorf("custom report %s: output and script are required", name)
		}
	}
	return nil
}

// discoverSources walks the sources directory for subdirs containing a raw/ dir.
// Returns source names as paths relative to sources/.
// The special _manual directory is skipped.
func discoverSources(projectRoot string, dirs Directories) ([]string, error) {
	sourcesDir := filepath.Join(projectRoot, dirs.Sources)
	manualDir := dirs.Manual

	if _, err := os.Stat(sourcesDir); os.IsNotExist(err) {
		return nil, nil
	}

	var sources []string
	err := filepath.WalkDir(sourcesDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(sourcesDir, path)
		if err != nil {
			return err
		}

		// Skip the sources root itself
		if rel == "." {
			return nil
		}

		// Skip any path containing the manual directory component
		for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
			if part == manualDir {
				return filepath.SkipDir
			}
		}

		// Check if this directory contains a raw/ subdirectory
		rawDir := filepath.Join(path, dirs.Raw)
		if info, err := os.Stat(rawDir); err == nil && info.IsDir() {
			sources = append(sources, filepath.ToSlash(rel))
			return filepath.SkipDir // don't recurse into raw/
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Strings(sources)
	return sources, nil
}

// discoverYears scans raw/{year}/, sources/_manual/{year}/, and prices/{year}/
// for 4-digit subdirectory names and returns the min and max years found.
func discoverYears(projectRoot string, dirs Directories, sources []string) (int, int, error) {
	yearSet := map[int]struct{}{}

	collectYears := func(dir string) error {
		if _, statErr := os.Stat(dir); os.IsNotExist(statErr) {
			return nil
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return readErr
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			y, parseErr := strconv.Atoi(e.Name())
			if parseErr != nil || len(e.Name()) != 4 {
				continue
			}
			yearSet[y] = struct{}{}
		}
		return nil
	}

	// Scan raw/{year}/ for each discovered source
	for _, src := range sources {
		rawDir := filepath.Join(projectRoot, dirs.Sources, src, dirs.Raw)
		if err := collectYears(rawDir); err != nil {
			return 0, 0, err
		}
	}

	// Scan sources/_manual/{year}/
	manualDir := filepath.Join(projectRoot, dirs.Sources, dirs.Manual)
	if err := collectYears(manualDir); err != nil {
		return 0, 0, err
	}

	// Scan prices/{year}/
	pricesDir := filepath.Join(projectRoot, dirs.Prices)
	if err := collectYears(pricesDir); err != nil {
		return 0, 0, err
	}

	if len(yearSet) == 0 {
		return 0, 0, nil
	}

	var first, current int
	for y := range yearSet {
		if first == 0 || y < first {
			first = y
		}
		if y > current {
			current = y
		}
	}
	return first, current, nil
}

// MainRulesFile returns the rules file hledger converts a source's CSV files
// with: the deepest main.rules from sources/ down to the source directory, as
// a project-root-relative path, or "" if there is none (hledger then looks
// for FILE.csv.rules next to each CSV). A shared main.rules higher up can be
// included by the deeper ones.
func MainRulesFile(projectRoot string, dirs Directories, sourceName string) string {
	dir := dirs.Sources
	levels := []string{dir}
	for part := range strings.SplitSeq(sourceName, "/") {
		dir = dir + "/" + part
		levels = append(levels, dir)
	}
	found := ""
	for _, d := range levels {
		rel := d + "/main.rules"
		if _, err := os.Stat(filepath.Join(projectRoot, filepath.FromSlash(rel))); err == nil {
			found = rel
		}
	}
	return found
}
