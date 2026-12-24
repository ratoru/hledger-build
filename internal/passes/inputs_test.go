package passes

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ratoru/hledger-build/internal/runner"
	"github.com/ratoru/hledger-build/internal/testutil"
)

// TestSkippedInputs: data files the build ignores are reported; files that
// are used, hidden, or only kept alongside the data are not.
func TestSkippedInputs(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{
		"bank/raw/2024/used.csv", "bank/raw/2024/used.csv.rules", "bank/raw/2024/statement.pdf",
		"bank/raw/2024/.hidden.csv", "bank/raw/1999/excluded.csv",
		"bank/raw/top.csv", "bank/raw/2024/q1/deep.tsv", "bank/raw/new/odd.csv",
		"pdfonly/raw/2024/only.pdf",
		"scripted/raw/2024/fine.pdf", "scripted/raw/top.pdf",
	} {
		writeFile(t, filepath.Join(dir, "sources", f), "")
	}
	writeScript(t, filepath.Join(dir, "sources/scripted/convert"))
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"bank", "pdfonly", "scripted"}

	got, err := SkippedInputs(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"sources/bank/raw/2024/q1/deep.tsv", "sources/bank/raw/new/odd.csv", "sources/bank/raw/top.csv",
		"sources/pdfonly/raw/2024/only.pdf", "sources/scripted/raw/top.pdf",
	}
	var files []string
	for _, s := range got {
		f, _, _ := strings.Cut(s, " ")
		files = append(files, f)
	}
	if !slices.Equal(files, want) {
		t.Errorf("skipped = %v, want %v", files, want)
	}
}

// TestOverlappingInputs: transactions that two files of a source share are
// reported, but not repeats within a file, or between sources.
func TestOverlappingInputs(t *testing.T) {
	const (
		coffee = "2024-01-31 Coffee\n    a  $1\n    b\n"
		rent   = "2024-02-01 Rent\n    a  $9\n    b\n"
		lunch  = "2024-02-02 Lunch\n    a  $5\n    b\n"
	)
	dir := t.TempDir()
	var steps []runner.Step
	add := func(source, name string, entries ...string) {
		out := "sources/" + source + "/journal/2024/" + name + ".journal"
		writeFile(t, filepath.Join(dir, out), strings.Join(entries, "\n"))
		steps = append(steps, runner.Step{
			Output: out, Source: source, IsIngestJournal: true, Deps: []string{name + ".csv"},
		})
	}
	add("bank", "jan", coffee, coffee, rent)
	add("bank", "feb", coffee, rent, lunch)
	add("bank", "mar", "2024-03-01 Rent\n    a  $9\n    b\n")
	add("card", "feb", lunch)
	steps = append(steps, runner.Step{Output: "not/built.journal", IsIngestJournal: true, Deps: []string{"x"}})

	got, err := OverlappingInputs(makeConfig(dir), steps)
	if err != nil {
		t.Fatal(err)
	}
	const want = "jan.csv and feb.csv have 2 identical transaction(s), dated 2024-01-31 to 2024-02-01"
	if len(got) != 1 || !strings.HasPrefix(got[0], want) {
		t.Errorf("overlaps = %q, want one starting %q", got, want)
	}
}

// TestSameNameCollision: two files that would be converted to the same
// journal are an error, rather than one of them going missing.
func TestSameNameCollision(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "sources/broker/raw/2024/t.csv"), "")
	writeFile(t, filepath.Join(dir, "sources/broker/raw/2024/t.json"), "")
	writeScript(t, filepath.Join(dir, "sources/broker/convert"))
	cfg := makeConfig(dir)
	cfg.DiscoveredSources = []string{"broker"}

	_, err := GeneratePass1Steps(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "t.csv") || !strings.Contains(err.Error(), "t.json") {
		t.Errorf("err = %v, want one naming both files", err)
	}
}

// TestRulesNextToData: without a main.rules, FILE.csv.rules next to the data
// file is used, and is a dependency along with the rules it includes.
func TestRulesNextToData(t *testing.T) {
	hledger := testutil.Hledger(t)
	dir := t.TempDir()
	raw := filepath.Join(dir, "sources/bank/raw/2024")
	writeFile(t, filepath.Join(raw, "jan.csv"), "")
	writeFile(t, filepath.Join(raw, "jan.csv.rules"), "fields date, description, amount\ninclude more.rules\n")
	writeFile(t, filepath.Join(raw, "more.rules"), "account1 assets:bank\n")
	cfg := makeConfig(dir)
	cfg.HledgerBinary = hledger
	cfg.DiscoveredSources = []string{"bank"}

	steps := mustPass1(t, cfg)
	if len(steps) != 1 {
		t.Fatalf("steps = %v, want 1", outputs(steps))
	}
	for _, d := range []string{"sources/bank/raw/2024/jan.csv.rules", "sources/bank/raw/2024/more.rules"} {
		if !containsStr(steps[0].Deps, d) {
			t.Errorf("Deps %v missing %s", steps[0].Deps, d)
		}
	}
}
