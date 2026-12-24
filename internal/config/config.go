// Package config provides configuration loading and discovery for hledger-build.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Directories holds configurable directory name overrides.
type Directories struct {
	Sources string `toml:"sources"`
	Reports string `toml:"reports"`
	Raw     string `toml:"raw"`
	Cleaned string `toml:"cleaned"`
	Journal string `toml:"journal"`
	Build   string `toml:"build"`
	Prices  string `toml:"prices"`
	Manual  string `toml:"manual"`
}

// SourceOverride holds per-source settings.
type SourceOverride struct {
	// ExtraDeps are files (relative to the source directory) that a source's
	// preprocess or convert script reads, so changing them reconverts it.
	ExtraDeps []string `toml:"extra_deps"`
}

// BuiltinReport describes a standard hledger report generated per year.
type BuiltinReport struct {
	Args    []string `toml:"args"`
	Enabled bool     `toml:"enabled"`
}

// Dashboard describes an HTML report page rendered by a single
// 'hledger run -O html' invocation. Each section is one hledger command line
// (without the leading "hledger"); add --chart to a section to draw it.
type Dashboard struct {
	Enabled  bool       `toml:"enabled"`
	Sections [][]string `toml:"sections"`
}

// MetricsAccounts holds account query strings used by the metrics report.
type MetricsAccounts struct {
	ExcludeExpenses []string `toml:"exclude_expenses"`
	ExcludeRevenue  []string `toml:"exclude_revenue"`
	CashAssets      string   `toml:"cash_assets"`
}

// MetricsReport configures the built-in monthly financial metrics report.
type MetricsReport struct {
	Enabled    bool            `toml:"enabled"`
	FireFactor int             `toml:"fire_factor"`
	Age        int             `toml:"age"`
	Currency   string          `toml:"currency"`
	Accounts   MetricsAccounts `toml:"accounts"`
}

// CustomReport is a user-defined report: a command whose stdout becomes one
// output file. It is rebuilt whenever the main journal or anything it
// includes changes. If the main journal includes the output itself (a
// generated journal, eg mortgage interest), the report is run before the
// others, which read it.
type CustomReport struct {
	Name   string   `toml:"name"`
	Output string   `toml:"output"` // under reports/, or project-root-relative with "./"
	Script string   `toml:"script"` // "hledger" means the configured hledger binary
	Args   []string `toml:"args"`
}

// Reports holds the built-in report configurations.
type Reports struct {
	// Plain-text journals, kept for reviewing changes with git diff.
	Transactions BuiltinReport `toml:"transactions"` // {year}-all.journal
	Unknown      BuiltinReport `toml:"unknown"`      // {year}-unknown.journal

	// HTML dashboards with charts.
	Year     Dashboard `toml:"year"`     // {year}.html
	Overview Dashboard `toml:"overview"` // overview.html

	// Budget is appended as a section to the year dashboard when enabled.
	Budget  BuiltinReport `toml:"budget"`
	Metrics MetricsReport `toml:"metrics"` // {year}-metrics.html
}

// Config is the root configuration struct.
type Config struct {
	// Overrideable via config file or CLI flags
	FirstYear     int    `toml:"first_year"`
	CurrentYear   int    `toml:"current_year"`
	HledgerBinary string `toml:"hledger_binary"`
	MainJournal   string `toml:"main_journal"`
	Jobs          int    `toml:"jobs"`
	// Checks are extra 'hledger check' names (eg ordereddates) or assert
	// rules that 'hledger-build check' runs on top of --strict.
	Checks []string `toml:"checks"`

	// CLI-only flags (not stored in config file)
	Force    bool `toml:"-"`
	DryRun   bool `toml:"-"`
	Verbose  bool `toml:"-"`
	Quiet    bool `toml:"-"`
	FailFast bool `toml:"-"`

	Directories   Directories               `toml:"directories"`
	Sources       map[string]SourceOverride `toml:"sources"`
	Reports       Reports                   `toml:"reports"`
	CustomReports []CustomReport            `toml:"custom_reports"`

	// Computed at load time (not from config file)
	ProjectRoot       string   `toml:"-"`
	DiscoveredSources []string `toml:"-"`
	SelfBinary        string   `toml:"-"`
}

// defaultConfig returns the settings used when hledger-build.toml doesn't
// give any.
//
//nolint:goconst // a table of hledger command lines reads best with literal flags
func defaultConfig() Config {
	return Config{
		HledgerBinary: "hledger",
		MainJournal:   "main.journal",
		Directories: Directories{
			Sources: "sources",
			Reports: "reports",
			Raw:     "raw",
			Cleaned: "cleaned",
			Journal: "journal",
			Build:   ".build",
			Prices:  "prices",
			Manual:  "_manual",
		},
		Reports: Reports{
			Transactions: BuiltinReport{Args: []string{"print"}, Enabled: true},
			Unknown:      BuiltinReport{Args: []string{"print", "unknown"}, Enabled: true},
			Year: Dashboard{Enabled: true, Sections: [][]string{
				{"incomestatement", "--monthly", "--row-total", "--cost", "--chart=net"},
				{
					"balance",
					"type:X",
					"not:expenses:taxes",
					"--monthly",
					"--row-total",
					"--depth",
					"2",
					"--sort-amount",
					"--cost",
					"--chart",
				},
				{"balance", "type:X", "not:expenses:taxes", "--depth", "2", "--sort-amount", "--cost", "--chart"},
				{"balancesheet", "--monthly", "--market", "--infer-market-prices", "--chart=net"},
				{"cashflow", "--monthly", "--chart=net"},
				{"holdings", "--chart"},
				{"transactions", "unknown"},
			}},
			Overview: Dashboard{Enabled: true, Sections: [][]string{
				{"balancesheet", "--quarterly", "--market", "--infer-market-prices", "--chart=net"},
				{"incomestatement", "--yearly", "--cost", "--chart=net"},
				{
					"balance",
					"type:X",
					"not:expenses:taxes",
					"--yearly",
					"--depth",
					"2",
					"--sort-amount",
					"--cost",
					"--chart",
				},
				{"holdings", "--chart"},
			}},
			Budget: BuiltinReport{
				Args:    []string{"balance", "--budget", "--no-elide", "--cost", "type:X"},
				Enabled: false,
			},
			Metrics: MetricsReport{
				Enabled:    true,
				FireFactor: 25,
				Accounts: MetricsAccounts{
					ExcludeExpenses: []string{"expenses:taxes"},
					// type:G is hledger's Gain account type: capital gains.
					ExcludeRevenue: []string{"revenue:gift", "type:G"},
					CashAssets:     "type:C",
				},
			},
		},
	}
}

// FileName is the config file's name, in the project's root directory.
const FileName = "hledger-build.toml"

// Load reads the config file at path, or hledger-build.toml in the current
// directory if path is empty, on top of the defaults, and discovers sources
// and years. Only the default config file may be missing.
func Load(path string) (*Config, error) {
	explicit := path != ""
	if !explicit {
		path = FileName
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolving config path: %w", err)
	}
	projectRoot := filepath.Dir(abs)

	cfg := defaultConfig()
	data, err := os.ReadFile(abs)
	switch {
	case err == nil:
		if err := parseConfig(data, &cfg); err != nil {
			return nil, fmt.Errorf("reading %s: %w", filepath.Base(abs), err)
		}
	case explicit || !os.IsNotExist(err):
		return nil, fmt.Errorf("reading config: %w", err)
	}
	if err := validateCustomReports(cfg.CustomReports); err != nil {
		return nil, err
	}

	cfg.ProjectRoot = projectRoot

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
	for name := range cfg.Sources {
		if !slices.Contains(sources, name) {
			return nil, fmt.Errorf(
				"%s has settings for source %q, which doesn't exist (names are case sensitive); found: %s",
				filepath.Base(abs),
				name,
				strings.Join(sources, ", "),
			)
		}
	}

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

// parseConfig reads TOML settings into cfg, which holds the defaults. Unknown
// settings are errors, so a typo doesn't silently do nothing. An empty args or
// sections list means the default one.
func parseConfig(data []byte, cfg *Config) error {
	dec := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		if strict, ok := errors.AsType[*toml.StrictMissingError](err); ok {
			return fmt.Errorf("unknown settings:\n%s", strict.String())
		}
		if decode, ok := errors.AsType[*toml.DecodeError](err); ok {
			return fmt.Errorf("%w\n%s", err, decode.String())
		}
		return err
	}

	defaults := defaultConfig().Reports
	for _, r := range []struct{ got, def *BuiltinReport }{
		{&cfg.Reports.Transactions, &defaults.Transactions},
		{&cfg.Reports.Unknown, &defaults.Unknown},
		{&cfg.Reports.Budget, &defaults.Budget},
	} {
		if len(r.got.Args) == 0 {
			r.got.Args = r.def.Args
		}
	}
	for _, d := range []struct{ got, def *Dashboard }{
		{&cfg.Reports.Year, &defaults.Year},
		{&cfg.Reports.Overview, &defaults.Overview},
	} {
		if len(d.got.Sections) == 0 {
			d.got.Sections = d.def.Sections
		}
	}
	return nil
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
