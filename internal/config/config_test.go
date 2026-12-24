package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatalf("mkdirAll %s: %v", path, err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mkdirAll(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("writeFile %s: %v", path, err)
	}
}

// TestDefaults verifies that Load returns correct defaults with no config file.
func TestDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HledgerBinary != "hledger" {
		t.Errorf("HledgerBinary = %q, want %q", cfg.HledgerBinary, "hledger")
	}
	if cfg.MainJournal != "main.journal" {
		t.Errorf("MainJournal = %q, want main.journal", cfg.MainJournal)
	}
	if cfg.Directories.Prices != "prices" {
		t.Errorf("Directories.Prices = %q, want prices", cfg.Directories.Prices)
	}
	if !cfg.Reports.Year.Enabled || len(cfg.Reports.Year.Sections) == 0 {
		t.Errorf("Reports.Year = %+v, want enabled with default sections", cfg.Reports.Year)
	}
	if !cfg.Reports.Overview.Enabled || len(cfg.Reports.Overview.Sections) == 0 {
		t.Errorf("Reports.Overview = %+v, want enabled with default sections", cfg.Reports.Overview)
	}
	if cfg.Reports.Budget.Enabled {
		t.Error("Reports.Budget should be disabled by default")
	}

	if cfg.Directories.Sources != "sources" {
		t.Errorf("Directories.Sources = %q", cfg.Directories.Sources)
	}
	if cfg.Directories.Build != ".build" {
		t.Errorf("Directories.Build = %q", cfg.Directories.Build)
	}
	if cfg.Directories.Manual != "_manual" {
		t.Errorf("Directories.Manual = %q", cfg.Directories.Manual)
	}
	if len(cfg.Reports.Transactions.Args) == 0 {
		t.Error("Reports.Transactions should have default args")
	}
	if cfg.Jobs <= 0 {
		t.Error("Jobs should be > 0 (resolved from NumCPU)")
	}
	if !cfg.Reports.Metrics.Enabled {
		t.Error("Reports.Metrics.Enabled should default to true")
	}
	if cfg.Reports.Metrics.FireFactor != 25 {
		t.Errorf("Reports.Metrics.FireFactor = %d, want 25", cfg.Reports.Metrics.FireFactor)
	}
	if len(cfg.Reports.Metrics.Accounts.ExcludeExpenses) != 1 ||
		cfg.Reports.Metrics.Accounts.ExcludeExpenses[0] != "expenses:taxes" {
		t.Errorf("Reports.Metrics.Accounts.ExcludeExpenses = %v, want [expenses:taxes]",
			cfg.Reports.Metrics.Accounts.ExcludeExpenses)
	}
	if got := cfg.Reports.Metrics.Accounts.ExcludeRevenue; len(got) != 2 ||
		got[0] != "revenue:gift" || got[1] != "type:G" {
		t.Errorf("Reports.Metrics.Accounts.ExcludeRevenue = %v, want [revenue:gift type:G]", got)
	}
	if cfg.Reports.Metrics.Accounts.CashAssets != "assets:cash" {
		t.Errorf("Reports.Metrics.Accounts.CashAssets = %q, want %q",
			cfg.Reports.Metrics.Accounts.CashAssets, "assets:cash")
	}
}

// TestDashboardSections verifies that dashboard sections are read as lists of
// hledger command lines and replace the defaults.
func TestDashboardSections(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hledger-build.toml")
	writeFile(t, path, `
[reports.year]
sections = [
  ["balancesheet", "--chart"],
  ["accounts"],
]
[reports.overview]
enabled = false
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := [][]string{{"balancesheet", "--chart"}, {"accounts"}}
	if len(cfg.Reports.Year.Sections) != len(want) {
		t.Fatalf("Year.Sections = %v, want %v", cfg.Reports.Year.Sections, want)
	}
	for i := range want {
		if strings.Join(cfg.Reports.Year.Sections[i], " ") != strings.Join(want[i], " ") {
			t.Errorf("Year.Sections[%d] = %v, want %v", i, cfg.Reports.Year.Sections[i], want[i])
		}
	}
	if !cfg.Reports.Year.Enabled {
		t.Error("Year should stay enabled by default")
	}
	if cfg.Reports.Overview.Enabled {
		t.Error("Overview should be disabled")
	}
}

// TestChecks verifies that checks is read as a list.
func TestChecks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hledger-build.toml")
	writeFile(t, path, `checks = ["ordereddates", "assert none daily type:A balance:<0"]`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := strings.Join(cfg.Checks, "|"); got != "ordereddates|assert none daily type:A balance:<0" {
		t.Errorf("Checks = %v", cfg.Checks)
	}
}

// TestUnknownKeys verifies that an unknown setting is an error, so a typo
// can't silently do nothing.
func TestUnknownKeys(t *testing.T) {
	for _, tc := range []struct{ toml, want string }{
		{"first_yaer = 2020\n", "first_yaer"},
		{"[reports.metrics]\nfire_factr = 30\n", "fire_factr"},
		{"[[custom_reports]]\nname = \"r\"\noutput = \"r.txt\"\nscript = \"x\"\nyears = \"all\"\n", "years"},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "hledger-build.toml")
		writeFile(t, path, tc.toml)
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Load(%q): err = %v, want one containing %q", tc.toml, err, tc.want)
		}
	}
}

// TestMissingConfig: a config file named explicitly must exist.
func TestMissingConfig(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "typo.toml")); err == nil {
		t.Error("expected an error for a missing --config file")
	}
}

// TestSourceSettings: source names keep their case, and settings for a source
// that doesn't exist are an error.
func TestSourceSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	mkdirAll(t, filepath.Join(dir, "sources", "MyBank", "raw"))
	writeFile(t, path, "[sources.MyBank]\nextra_deps = [\"lookup.csv\"]\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Sources["MyBank"].ExtraDeps; len(got) != 1 || got[0] != "lookup.csv" {
		t.Errorf("ExtraDeps = %v, want [lookup.csv]", got)
	}

	writeFile(t, path, "[sources.mybank]\nextra_deps = [\"lookup.csv\"]\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "found: MyBank") {
		t.Errorf("err = %v, want one listing the sources", err)
	}
}

// TestListsReplaceDefaults: a configured list replaces the default one, even
// a shorter or an empty one.
func TestListsReplaceDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	writeFile(t, path, "[reports.metrics.accounts]\nexclude_expenses = []\nexclude_revenue = [\"revenue:x\"]\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	acc := cfg.Reports.Metrics.Accounts
	if len(acc.ExcludeExpenses) != 0 || strings.Join(acc.ExcludeRevenue, ",") != "revenue:x" {
		t.Errorf("Accounts = %+v", acc)
	}
	if acc.CashAssets != "assets:cash" || !cfg.Reports.Metrics.Enabled {
		t.Errorf("settings not given should keep their defaults: %+v", cfg.Reports.Metrics)
	}
}

// TestCustomReports verifies that custom reports are read, and that a
// missing output or script is an error.
func TestCustomReports(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hledger-build.toml")
	writeFile(t, path, `
[[custom_reports]]
name   = "interest"
output = "interest.journal"
script = "./interest.sh"
args   = ["-q"]
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := CustomReport{Name: "interest", Output: "interest.journal", Script: "./interest.sh", Args: []string{"-q"}}
	if len(cfg.CustomReports) != 1 || cfg.CustomReports[0].Name != want.Name ||
		cfg.CustomReports[0].Output != want.Output || cfg.CustomReports[0].Script != want.Script ||
		strings.Join(cfg.CustomReports[0].Args, " ") != "-q" {
		t.Errorf("CustomReports = %+v, want [%+v]", cfg.CustomReports, want)
	}

	for _, bad := range []string{
		"[[custom_reports]]\nname = \"r\"\nscript = \"x\"\n",
		"[[custom_reports]]\nname = \"r\"\noutput = \"r.txt\"\n",
	} {
		writeFile(t, path, bad)
		if _, err := Load(path); err == nil {
			t.Errorf("Load(%q): expected an error", bad)
		}
	}
}

// TestSourceDiscovery checks that sources with raw/ dirs are found.
func TestSourceDiscovery(t *testing.T) {
	dir := t.TempDir()
	// Create sources with raw/ dirs
	mkdirAll(t, filepath.Join(dir, "sources", "lloyds", "raw"))
	mkdirAll(t, filepath.Join(dir, "sources", "chase-checking", "raw"))
	// Nested source
	mkdirAll(t, filepath.Join(dir, "sources", "john", "revolut", "raw"))
	// Non-source dir (no raw/)
	mkdirAll(t, filepath.Join(dir, "sources", "notasource"))
	// Manual dir — should be skipped
	mkdirAll(t, filepath.Join(dir, "sources", "_manual", "2023"))

	t.Chdir(dir)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	found := map[string]bool{}
	for _, s := range cfg.DiscoveredSources {
		found[s] = true
	}

	if !found["lloyds"] {
		t.Error("expected to find source 'lloyds'")
	}
	if !found["chase-checking"] {
		t.Error("expected to find source 'chase-checking'")
	}
	if !found["john/revolut"] {
		t.Error("expected to find source 'john/revolut'")
	}
	if found["notasource"] {
		t.Error("'notasource' has no raw/ dir, should not be discovered")
	}
	for _, s := range cfg.DiscoveredSources {
		if s == "_manual" || s == "_manual/2023" {
			t.Errorf("manual dir should not be discovered as source: %q", s)
		}
	}
}

// TestYearDiscovery checks that years are found from raw/ and prices/ dirs.
func TestYearDiscovery(t *testing.T) {
	dir := t.TempDir()
	mkdirAll(t, filepath.Join(dir, "sources", "lloyds", "raw", "2021"))
	mkdirAll(t, filepath.Join(dir, "sources", "lloyds", "raw", "2023"))
	mkdirAll(t, filepath.Join(dir, "sources", "chase", "raw", "2022"))
	mkdirAll(t, filepath.Join(dir, "sources", "prices", "2020"))
	mkdirAll(t, filepath.Join(dir, "sources", "_manual", "2019"))

	t.Chdir(dir)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.FirstYear != 2019 {
		t.Errorf("FirstYear = %d, want 2019", cfg.FirstYear)
	}
	if cfg.CurrentYear != 2023 {
		t.Errorf("CurrentYear = %d, want 2023", cfg.CurrentYear)
	}
}

// TestYearOverride verifies that config file values override discovery.
func TestYearOverride(t *testing.T) {
	dir := t.TempDir()
	mkdirAll(t, filepath.Join(dir, "sources", "lloyds", "raw", "2019"))
	mkdirAll(t, filepath.Join(dir, "sources", "lloyds", "raw", "2023"))

	writeFile(t, filepath.Join(dir, "hledger-build.toml"),
		"first_year = 2021\ncurrent_year = 2022\n")

	t.Chdir(dir)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.FirstYear != 2021 {
		t.Errorf("FirstYear = %d, want 2021", cfg.FirstYear)
	}
	if cfg.CurrentYear != 2022 {
		t.Errorf("CurrentYear = %d, want 2022", cfg.CurrentYear)
	}
}

// TestMainRulesFile checks that the deepest main.rules from sources/ down to
// the source directory is used, or "" when there is none.
func TestMainRulesFile(t *testing.T) {
	dir := t.TempDir()
	dirs := Directories{Sources: "sources"}

	if got := MainRulesFile(dir, dirs, "john/revolut"); got != "" {
		t.Errorf("no rules: got %q, want empty", got)
	}
	writeFile(t, filepath.Join(dir, "sources", "main.rules"), "# global\n")
	if got := MainRulesFile(dir, dirs, "john/revolut"); got != "sources/main.rules" {
		t.Errorf("fallback: got %q, want sources/main.rules", got)
	}
	writeFile(t, filepath.Join(dir, "sources", "john", "main.rules"), "# john\n")
	writeFile(t, filepath.Join(dir, "sources", "john", "revolut", "main.rules"), "# revolut\n")
	if got := MainRulesFile(dir, dirs, "john/revolut"); got != "sources/john/revolut/main.rules" {
		t.Errorf("nested: got %q, want sources/john/revolut/main.rules", got)
	}
}
