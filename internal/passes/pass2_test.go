package passes

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/runner"
	"github.com/ratoru/hledger-build/internal/testutil"
)

// makePass2Config returns a Config ready for pass2 testing: all built-in
// reports enabled and years overridden from makeConfig's defaults. It also
// writes a minimal main.journal into dir, since report steps are built from it.
func makePass2Config(t *testing.T, dir string, firstYear, currentYear int) *config.Config {
	t.Helper()
	hledger := testutil.Hledger(t)
	writeFile(t, filepath.Join(dir, "main.journal"), "include sources/imports.journal\n")
	writeFile(t, filepath.Join(dir, "sources/imports.journal"), "; generated\n")
	cfg := makeConfig(dir)
	cfg.FirstYear = firstYear
	cfg.CurrentYear = currentYear
	cfg.MainJournal = "main.journal"
	cfg.SelfBinary = "hledger-build"
	cfg.HledgerBinary = hledger
	cfg.Reports = config.Reports{
		Transactions: config.BuiltinReport{Args: []string{"print"}, Enabled: true},
		Unknown:      config.BuiltinReport{Args: []string{"print", "unknown"}, Enabled: true},
		Year: config.Dashboard{Enabled: true, Sections: [][]string{
			{"incomestatement", "--monthly", "--chart"},
			{"balancesheet", "--monthly", "--chart"},
		}},
		Overview: config.Dashboard{Enabled: true, Sections: [][]string{
			{"balancesheet", "--yearly", "--chart"},
		}},
		Budget:  config.BuiltinReport{Args: []string{"balance", "--budget"}, Enabled: false},
		Metrics: config.MetricsReport{Enabled: true, FireFactor: 25},
	}
	return cfg
}

// findStep returns the first step whose Output matches target, or (zero, false).
func findStep(steps []runner.Step, target string) (runner.Step, bool) {
	for _, s := range steps {
		if s.Output == target {
			return s, true
		}
	}
	return runner.Step{}, false
}

// stepOutputs returns a set of all step output paths.
func stepOutputs(steps []runner.Step) map[string]bool {
	m := make(map[string]bool, len(steps))
	for _, s := range steps {
		m[s.Output] = true
	}
	return m
}

func mustPass2(t *testing.T, cfg *config.Config) []runner.Step {
	t.Helper()
	steps, err := GeneratePass2Steps(context.Background(), cfg)
	if err != nil {
		t.Fatalf("GeneratePass2Steps: %v", err)
	}
	return steps
}

// ── Step sets ─────────────────────────────────────────────────────────────────

// TestPass2NoYears verifies that zero years → zero steps.
func TestPass2NoYears(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 0, 0)
	if steps := mustPass2(t, cfg); len(steps) != 0 {
		t.Errorf("expected 0 steps, got %d", len(steps))
	}
}

// TestPass2MissingMainJournal verifies a clear error when main.journal is absent.
func TestPass2MissingMainJournal(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2024, 2024)
	cfg.MainJournal = "nope.journal"
	_, err := GeneratePass2Steps(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "nope.journal") {
		t.Errorf("err = %v, want an error naming nope.journal", err)
	}
}

// TestPass2Outputs verifies the per-year and all-years outputs. There are no
// opening/closing journals any more.
func TestPass2Outputs(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2023, 2024)
	outputs := stepOutputs(mustPass2(t, cfg))

	want := []string{"reports/overview.html", "reports/metrics.html"}
	for _, y := range []string{"2023", "2024"} {
		want = append(want,
			"reports/"+y+"-all.journal",
			"reports/"+y+"-unknown.journal",
			"reports/"+y+".html",
			"reports/"+y+"-metrics.html",
		)
	}
	for _, w := range want {
		if !outputs[w] {
			t.Errorf("missing output %s", w)
		}
	}
	if len(outputs) != len(want) {
		t.Errorf("got %d outputs, want %d: %v", len(outputs), len(want), outputs)
	}
	for o := range outputs {
		if strings.Contains(o, "closing") || strings.Contains(o, "opening") {
			t.Errorf("unexpected opening/closing output %s", o)
		}
	}
}

// TestPass2AllStepsArePass2 verifies the Pass field.
func TestPass2AllStepsArePass2(t *testing.T) {
	for _, s := range mustPass2(t, makePass2Config(t, t.TempDir(), 2023, 2024)) {
		if s.Pass != 2 {
			t.Errorf("step %s has Pass %d", s.ID, s.Pass)
		}
	}
}

// ── Arguments ─────────────────────────────────────────────────────────────────

// TestPass2BuiltinArgs verifies that text reports read the main journal with
// -n and select their year with -p.
func TestPass2BuiltinArgs(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2024, 2024)
	s, ok := findStep(mustPass2(t, cfg), "reports/2024-unknown.journal")
	if !ok {
		t.Fatal("missing unknown step")
	}
	want := []string{"-n", "-f", "main.journal", "print", "unknown", "-p", "2024"}
	if !slices.Equal(s.Args, want) {
		t.Errorf("Args = %v, want %v", s.Args, want)
	}
	if !s.CaptureStdout || s.Command != "hledger" {
		t.Errorf("step = %+v, want captured hledger step", s)
	}
}

// TestPass2YearDashboardArgs verifies the 'hledger run' command line: one
// section per configured command, separated by "--", for the given year.
func TestPass2YearDashboardArgs(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2024, 2024)
	s, ok := findStep(mustPass2(t, cfg), "reports/2024.html")
	if !ok {
		t.Fatal("missing dashboard step")
	}
	want := []string{
		"-n", "-f", "main.journal", "run", "-p", "2024", "-O", "html",
		"--", "echo", "Finances 2024",
		"--", "incomestatement", "--monthly", "--chart",
		"--", "balancesheet", "--monthly", "--chart",
	}
	if !slices.Equal(s.Args, want) {
		t.Errorf("Args =\n  %v\nwant\n  %v", s.Args, want)
	}
}

// TestPass2BudgetSection verifies that an enabled budget report becomes the
// last section of the year dashboard.
func TestPass2BudgetSection(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2024, 2024)
	cfg.Reports.Budget.Enabled = true
	s, _ := findStep(mustPass2(t, cfg), "reports/2024.html")
	tail := s.Args[len(s.Args)-3:]
	if !slices.Equal(tail, []string{"--", "balance", "--budget"}) {
		t.Errorf("dashboard Args end with %v, want the budget section", tail)
	}
}

// TestPass2OverviewSpan verifies that the overview has an explicit period, so
// its content doesn't depend on today's date.
func TestPass2OverviewSpan(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2022, 2024)
	s, ok := findStep(mustPass2(t, cfg), "reports/overview.html")
	if !ok {
		t.Fatal("missing overview step")
	}
	if i := slices.Index(s.Args, "-e"); i < 0 || s.Args[i+1] != "2025" {
		t.Errorf("overview Args %v, want -e 2025", s.Args)
	}
}

// TestPass2MetricsArgs verifies the metrics step reads the main journal and
// renders HTML.
func TestPass2MetricsArgs(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2024, 2024)
	s, ok := findStep(mustPass2(t, cfg), "reports/2024-metrics.html")
	if !ok {
		t.Fatal("missing metrics step")
	}
	for _, pair := range [][2]string{{"--file", "main.journal"}, {"--year", "2024"}, {"--format", "html"}} {
		i := slices.Index(s.Args, pair[0])
		if i < 0 || i+1 >= len(s.Args) || s.Args[i+1] != pair[1] {
			t.Errorf("metrics Args %v missing %s %s", s.Args, pair[0], pair[1])
		}
	}
}

// TestPass2AllYearsMetricsArgs verifies that the all-years metrics page names
// its years, so it is rebuilt when a year is added.
func TestPass2AllYearsMetricsArgs(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2023, 2024)
	s, ok := findStep(mustPass2(t, cfg), "reports/metrics.html")
	if !ok {
		t.Fatal("missing all-years metrics step")
	}
	if i := slices.Index(s.Args, "--years"); i < 0 || s.Args[i+1] != "2023-2024" {
		t.Errorf("metrics Args %v, want --years 2023-2024", s.Args)
	}
	if slices.Contains(s.Args, "--year") {
		t.Errorf("metrics Args %v: want no --year", s.Args)
	}
}

// TestPass2DisabledReports verifies that disabled reports produce no steps.
func TestPass2DisabledReports(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2024, 2024)
	cfg.Reports.Unknown.Enabled = false
	cfg.Reports.Year.Enabled = false
	cfg.Reports.Overview.Enabled = false
	cfg.Reports.Metrics.Enabled = false
	outputs := stepOutputs(mustPass2(t, cfg))
	if len(outputs) != 1 || !outputs["reports/2024-all.journal"] {
		t.Errorf("outputs = %v, want only reports/2024-all.journal", outputs)
	}
}

// ── Dependencies ──────────────────────────────────────────────────────────────

// TestPass2DepsFromMainJournal verifies that every report depends on the main
// journal and everything it includes, whatever its year.
func TestPass2DepsFromMainJournal(t *testing.T) {
	dir := t.TempDir()
	cfg := makePass2Config(t, dir, 2023, 2024)
	writeFile(t, filepath.Join(dir, "main.journal"),
		"include sources/_manual/*/*.journal\ninclude sources/imports.journal\n")
	writeFile(t, filepath.Join(dir, "sources/_manual/2024/opening.journal"), "")
	writeFile(t, filepath.Join(dir, "sources/imports.journal"),
		"include bank/journal/2024/stmt.journal\n")
	writeFile(t, filepath.Join(dir, "sources/bank/journal/2024/stmt.journal"), "")

	for _, s := range mustPass2(t, cfg) {
		for _, want := range []string{
			"main.journal",
			"sources/_manual/2024/opening.journal",
			"sources/imports.journal",
			"sources/bank/journal/2024/stmt.journal",
		} {
			if !containsStr(s.Deps, want) {
				t.Errorf("step %q: Deps %v missing %s", s.ID, s.Deps, want)
			}
		}
	}
}

// ── Custom reports ────────────────────────────────────────────────────────────

// TestPass2CustomReport: one step per custom report, depending on the main
// journal and everything it includes; "./" outputs are project-root-relative.
func TestPass2CustomReport(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2022, 2024)
	cfg.CustomReports = []config.CustomReport{
		{Name: "tax", Output: "tax.txt", Script: "./tax.sh", Args: []string{"-v"}},
		{Name: "prices", Output: "./prices/fx.prices", Script: "./fx.sh"},
	}
	steps := mustPass2(t, cfg)
	for _, out := range []string{"reports/tax.txt", "prices/fx.prices"} {
		s, ok := findStep(steps, out)
		if !ok {
			t.Fatalf("missing step for %s", out)
		}
		if !containsStr(s.Deps, "main.journal") || !containsStr(s.Deps, "sources/imports.journal") {
			t.Errorf("%s: Deps %v missing the main journal's files", out, s.Deps)
		}
	}
	s, _ := findStep(steps, "reports/tax.txt")
	if s.Command != "./tax.sh" || !slices.Equal(s.Args, []string{"-v"}) {
		t.Errorf("tax = %s %v, want ./tax.sh [-v]", s.Command, s.Args)
	}
}

// TestPass2CustomReportHledgerScript: script = "hledger" uses the configured
// binary with -n.
func TestPass2CustomReportHledgerScript(t *testing.T) {
	cfg := makePass2Config(t, t.TempDir(), 2024, 2024)
	// A hledger under another name, as hledger_binary can name.
	target, err := exec.LookPath(cfg.HledgerBinary)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "hledger2")
	if err := os.Symlink(target, other); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cfg.HledgerBinary = other
	cfg.CustomReports = []config.CustomReport{{
		Name: "roi", Output: "roi.txt", Script: "hledger",
		Args: []string{"roi", "-f", "main.journal"},
	}}
	s, ok := findStep(mustPass2(t, cfg), "reports/roi.txt")
	if !ok {
		t.Fatal("missing roi step")
	}
	if s.Command != other || !slices.Equal(s.Args, []string{"-n", "roi", "-f", "main.journal"}) {
		t.Errorf("roi = %s %v, want %s -n roi -f main.journal", s.Command, s.Args, other)
	}
}

// TestPass2GeneratedJournal: a custom report whose output the main journal
// includes doesn't depend on itself (or other generated journals), and every
// other step depends on it.
func TestPass2GeneratedJournal(t *testing.T) {
	dir := t.TempDir()
	cfg := makePass2Config(t, dir, 2023, 2024)
	writeFile(t, filepath.Join(dir, "main.journal"),
		"include sources/imports.journal\ninclude reports/*-interest.journal\n")
	writeFile(t, filepath.Join(dir, "reports/mortgage-interest.journal"), "")
	writeFile(t, filepath.Join(dir, "reports/loan-interest.journal"), "")
	cfg.CustomReports = []config.CustomReport{
		{Name: "mortgage", Output: "mortgage-interest.journal", Script: "./mortgage.sh"},
		{Name: "loan", Output: "loan-interest.journal", Script: "./loan.sh"},
		{Name: "summary", Output: "summary.txt", Script: "./summary.sh"},
	}

	steps := mustPass2(t, cfg)
	for _, out := range []string{"reports/mortgage-interest.journal", "reports/loan-interest.journal"} {
		s, _ := findStep(steps, out)
		for _, d := range s.Deps {
			if strings.HasSuffix(d, "-interest.journal") {
				t.Errorf("%s depends on generated journal %s", out, d)
			}
		}
	}
	for _, out := range []string{"reports/2024.html", "reports/summary.txt"} {
		s, _ := findStep(steps, out)
		if !containsStr(s.Deps, "reports/mortgage-interest.journal") {
			t.Errorf("%s: Deps %v missing the generated journal", out, s.Deps)
		}
	}
	// Generated journals are syntax-checked before they're written.
	if s, _ := findStep(steps, "reports/mortgage-interest.journal"); s.CheckOutput == nil {
		t.Error("generated journal step has no CheckOutput")
	} else if err := s.CheckOutput(context.Background(), []byte("not a journal\n")); err == nil {
		t.Error("CheckOutput accepted an invalid journal")
	} else if err := s.CheckOutput(context.Background(), []byte("2024-01-01 x\n  a  1\n  b\n")); err != nil {
		t.Errorf("CheckOutput rejected a valid journal: %v", err)
	}
	if s, _ := findStep(steps, "reports/summary.txt"); s.CheckOutput != nil {
		t.Error("ordinary custom report has a CheckOutput")
	}
	if _, err := runner.TopoSort(steps); err != nil {
		t.Errorf("TopoSort: %v", err)
	}
}
