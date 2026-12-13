package passes

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/runner"
	"github.com/ratoru/hledger-build/internal/testutil"
)

// helpers

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %q: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writeFile %q: %v", path, err)
	}
}

func writeScript(t *testing.T, path string) {
	t.Helper()
	writeFile(t, path, "#!/bin/sh\ncat \"$1\"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func containsStr(slice []string, s string) bool {
	return slices.Contains(slice, s)
}

// makeConfig returns a minimal Config rooted at dir, for 2023-2024, with no
// discovered sources. Tests set DiscoveredSources themselves.
func makeConfig(dir string) *config.Config {
	return &config.Config{
		ProjectRoot:   dir,
		HledgerBinary: "hledger",
		FirstYear:     2023,
		CurrentYear:   2024,
		Directories: config.Directories{
			Sources: "sources",
			Raw:     "raw",
			Cleaned: "cleaned",
			Journal: "journal",
			Build:   ".build",
			Prices:  "prices",
			Manual:  "_manual",
			Reports: "reports",
		},
		Sources: map[string]config.SourceOverride{},
	}
}

func mustPass1(t *testing.T, cfg *config.Config) []runner.Step {
	t.Helper()
	steps, err := GeneratePass1Steps(context.Background(), cfg)
	if err != nil {
		t.Fatalf("GeneratePass1Steps: %v", err)
	}
	return steps
}

func outputs(steps []runner.Step) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.Output
	}
	return out
}

// ── Tests ─────────────────────────────────────────────────────────────────────

// TestNoSources returns no steps when there are no sources.
func TestNoSources(t *testing.T) {
	if steps := mustPass1(t, makeConfig(t.TempDir())); len(steps) != 0 {
		t.Errorf("expected 0 steps, got %d", len(steps))
	}
}

// TestHledgerConvert: without scripts, each raw CSV is converted by hledger
// with the source's main.rules, straight from raw/.
func TestHledgerConvert(t *testing.T) {
	hledger := testutil.Hledger(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/jan.csv"), "")
	writeFile(t, filepath.Join(dir, "sources/bank/main.rules"), "fields date, description, amount\n")
	writeFile(t, filepath.Join(dir, "commodities.journal"), "commodity 1,000.00 USD\n")
	cfg := makeConfig(dir)
	cfg.HledgerBinary = hledger
	cfg.DiscoveredSources = []string{"bank"}

	steps := mustPass1(t, cfg)
	if len(steps) != 1 {
		t.Fatalf("expected 1 step, got %v", outputs(steps))
	}
	s := steps[0]
	if s.Output != "sources/bank/journal/2024/jan.journal" || !s.IsIngestJournal || s.Source != "bank" {
		t.Errorf("step = %+v", s)
	}
	wantArgs := []string{
		"-n", "-f", "commodities.journal", "-f", "sources/bank/raw/2024/jan.csv",
		"--rules", "sources/bank/main.rules", "print",
	}
	if s.Command != hledger || !slices.Equal(s.Args, wantArgs) {
		t.Errorf("command = %s %v, want %s %v", s.Command, s.Args, hledger, wantArgs)
	}
	for _, d := range []string{"sources/bank/raw/2024/jan.csv", "commodities.journal", "sources/bank/main.rules"} {
		if !containsStr(s.Deps, d) {
			t.Errorf("Deps %v missing %s", s.Deps, d)
		}
	}
}

// TestRulesDeps: the rules files hledger reads, including nested includes,
// are dependencies; a parent main.rules that isn't included is not.
func TestRulesDeps(t *testing.T) {
	hledger := testutil.Hledger(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/jan.csv"), "")
	writeFile(t, filepath.Join(dir, "sources/main.rules"), "# not included\n")
	writeFile(t, filepath.Join(dir, "sources/bank/main.rules"),
		"fields date, description, amount\ninclude categorization.rules\n")
	writeFile(t, filepath.Join(dir, "sources/bank/categorization.rules"),
		"if foo\n  account2 expenses:food\ninclude shared/more.rules\n")
	writeFile(t, filepath.Join(dir, "sources/bank/shared/more.rules"), "# nested\n")
	cfg := makeConfig(dir)
	cfg.HledgerBinary = hledger
	cfg.DiscoveredSources = []string{"bank"}

	deps := mustPass1(t, cfg)[0].Deps
	for _, d := range []string{
		"sources/bank/main.rules", "sources/bank/categorization.rules", "sources/bank/shared/more.rules",
	} {
		if !containsStr(deps, d) {
			t.Errorf("Deps %v missing %s", deps, d)
		}
	}
	if containsStr(deps, "sources/main.rules") {
		t.Errorf("Deps %v include sources/main.rules, which hledger doesn't read", deps)
	}
}

// TestPerFileRulesOverride: BASE.csv.rules in the source directory replaces
// main.rules for that CSV only.
func TestPerFileRulesOverride(t *testing.T) {
	hledger := testutil.Hledger(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/jan.csv"), "")
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/feb.csv"), "")
	writeFile(t, filepath.Join(dir, "sources/bank/main.rules"), "fields date, description, amount\n")
	writeFile(t, filepath.Join(dir, "sources/bank/jan.csv.rules"), "fields date, amount, description\n")
	cfg := makeConfig(dir)
	cfg.HledgerBinary = hledger
	cfg.DiscoveredSources = []string{"bank"}

	for _, s := range mustPass1(t, cfg) {
		want := "sources/bank/main.rules"
		if strings.HasSuffix(s.Output, "jan.journal") {
			want = "sources/bank/jan.csv.rules"
		}
		if i := slices.Index(s.Args, "--rules"); i < 0 || s.Args[i+1] != want {
			t.Errorf("%s: Args %v, want --rules %s", s.Output, s.Args, want)
		}
	}
}

// TestNoRulesFile: without a main.rules, hledger is run without --rules and
// finds FILE.csv.rules itself.
func TestNoRulesFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/jan.csv"), "")
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"bank"}

	s := mustPass1(t, cfg)[0]
	if want := []string{"-n", "-f", "sources/bank/raw/2024/jan.csv", "print"}; !slices.Equal(s.Args, want) {
		t.Errorf("Args = %v, want %v", s.Args, want)
	}
}

// TestPreprocess: a preprocess script cleans each raw file into cleaned/
// (same name), and the conversion reads the cleaned copy.
func TestPreprocess(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/jan.csv"), "")
	writeScript(t, filepath.Join(dir, "sources/bank/preprocess"))
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"bank"}

	steps := mustPass1(t, cfg)
	if len(steps) != 2 {
		t.Fatalf("expected 2 steps, got %v", outputs(steps))
	}
	pre, conv := steps[0], steps[1]
	if pre.Command != "./preprocess" || pre.Cwd != "sources/bank" ||
		!slices.Equal(pre.Args, []string{"raw/2024/jan.csv"}) ||
		pre.Output != "sources/bank/cleaned/2024/jan.csv" || pre.IsIngestJournal {
		t.Errorf("preprocess step = %+v", pre)
	}
	if !containsStr(conv.Deps, "sources/bank/cleaned/2024/jan.csv") ||
		!containsStr(conv.Args, "sources/bank/cleaned/2024/jan.csv") {
		t.Errorf("convert step doesn't read the cleaned file: %+v", conv)
	}
}

// TestConvertScript: a convert script replaces hledger, runs from the source
// directory, and reads every non-hidden file type.
func TestConvertScript(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/broker/raw/2024/statement.pdf"), "")
	writeFile(t, filepath.Join(dir, "sources/broker/raw/2024/trades.json"), "")
	writeFile(t, filepath.Join(dir, "sources/broker/raw/2024/.DS_Store"), "")
	writeScript(t, filepath.Join(dir, "sources/broker/convert"))
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"broker"}

	steps := mustPass1(t, cfg)
	want := []string{"sources/broker/journal/2024/statement.journal", "sources/broker/journal/2024/trades.journal"}
	if !slices.Equal(outputs(steps), want) {
		t.Fatalf("outputs = %v, want %v", outputs(steps), want)
	}
	s := steps[0]
	if s.Command != "./convert" || s.Cwd != "sources/broker" ||
		!slices.Equal(s.Args, []string{"raw/2024/statement.pdf"}) || !s.IsIngestJournal {
		t.Errorf("convert step = %+v", s)
	}
}

// TestPreprocessThenConvertScript: with both scripts, the file keeps its name
// through cleaned/ and the convert script reads the cleaned copy.
func TestPreprocessThenConvertScript(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/broker/raw/2024/trades.json"), "")
	writeScript(t, filepath.Join(dir, "sources/broker/preprocess"))
	writeScript(t, filepath.Join(dir, "sources/broker/convert"))
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"broker"}

	steps := mustPass1(t, cfg)
	want := []string{"sources/broker/cleaned/2024/trades.json", "sources/broker/journal/2024/trades.journal"}
	if !slices.Equal(outputs(steps), want) {
		t.Fatalf("outputs = %v, want %v", outputs(steps), want)
	}
	if !slices.Equal(steps[1].Args, []string{"cleaned/2024/trades.json"}) {
		t.Errorf("convert Args = %v, want [cleaned/2024/trades.json]", steps[1].Args)
	}
}

// TestOnlyCSVWithoutConvertScript: hledger converts only CSV files; other
// files and hidden files in raw/ are ignored.
func TestOnlyCSVWithoutConvertScript(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/jan.csv"), "")
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/feb.CSV"), "")
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/notes.txt"), "")
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/.hidden.csv"), "")
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"bank"}

	want := []string{"sources/bank/journal/2024/feb.journal", "sources/bank/journal/2024/jan.journal"}
	if got := outputs(mustPass1(t, cfg)); !slices.Equal(got, want) {
		t.Errorf("outputs = %v, want %v", got, want)
	}
}

// TestExtraDeps: a source's extra_deps (relative to the source directory)
// are added to every one of its steps.
func TestExtraDeps(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/bank/raw/2024/jan.csv"), "")
	writeScript(t, filepath.Join(dir, "sources/bank/preprocess"))
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"bank"}
	cfg.Sources["bank"] = config.SourceOverride{ExtraDeps: []string{"lookup.csv"}}

	for _, s := range mustPass1(t, cfg) {
		if !containsStr(s.Deps, "sources/bank/lookup.csv") {
			t.Errorf("%s: Deps %v missing sources/bank/lookup.csv", s.Output, s.Deps)
		}
	}
}

// TestYearsFilesAndSources: one step per file, per year in the range, per
// source; years outside the range are ignored.
func TestYearsFilesAndSources(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{
		"sources/a/raw/2023/x.csv", "sources/a/raw/2024/x.csv", "sources/a/raw/2024/y.csv",
		"sources/b/sub/raw/2024/z.csv", "sources/a/raw/2022/old.csv",
	} {
		writeFile(t, filepath.Join(dir, f), "")
	}
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"a", "b/sub"}

	want := []string{
		"sources/a/journal/2023/x.journal",
		"sources/a/journal/2024/x.journal",
		"sources/a/journal/2024/y.journal",
		"sources/b/sub/journal/2024/z.journal",
	}
	if got := outputs(mustPass1(t, cfg)); !slices.Equal(got, want) {
		t.Errorf("outputs = %v, want %v", got, want)
	}
}
