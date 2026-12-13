package integration_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/passes"
	"github.com/ratoru/hledger-build/internal/runner"
	"github.com/ratoru/hledger-build/internal/testutil"
)

// update controls whether golden files are regenerated instead of compared.
// Usage: go test ./internal/integration/... -update.
var update = flag.Bool("update", false, "regenerate golden files in testdata/golden/")

// ── Serialisation ─────────────────────────────────────────────────────────────

// formatSteps serialises steps into a deterministic, human-readable text block
// suitable for golden file comparison. Steps are sorted by output path and deps
// are sorted alphabetically within each step.
func formatSteps(steps []runner.Step) string {
	sorted := make([]runner.Step, len(steps))
	copy(sorted, steps)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Output < sorted[j].Output
	})

	var buf strings.Builder
	for _, s := range sorted {
		deps := make([]string, len(s.Deps))
		copy(deps, s.Deps)
		sort.Strings(deps)

		fmt.Fprintf(&buf, "output: %s\n", s.Output)
		fmt.Fprintf(&buf, "command: %s\n", s.Command)
		fmt.Fprintf(&buf, "args: %s\n", strings.Join(s.Args, " "))
		fmt.Fprintf(&buf, "deps: %s\n", strings.Join(deps, " "))
		fmt.Fprintln(&buf)
	}
	return buf.String()
}

// ── Golden file helper ────────────────────────────────────────────────────────

// goldenCheck compares got against testdata/golden/<name>.txt.
// With -update it writes the file instead of comparing.
func goldenCheck(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name+".txt")

	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %q: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %q: %v", path, err)
		}
		t.Logf("updated golden file: %s", path)
		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %q (run with -update to create/refresh): %v", path, err)
	}
	if string(want) != got {
		t.Errorf("golden mismatch for %q\n"+
			"To regenerate: go test ./internal/integration/... -run %s -update\n\n"+
			"--- got ---\n%s\n--- want ---\n%s",
			name, t.Name(), got, string(want))
	}
}

// ── Pass 1 golden test ────────────────────────────────────────────────────────

// TestGoldenPass1Steps verifies that Pass 1 step generation for the standard
// 2-source × 2-year fixture produces a stable, expected set of shell commands.
//
// This catches regressions in path computation, reading raw/ directly
// when a source has no preprocess script, and the overall step structure.
func TestGoldenPass1Steps(t *testing.T) {
	dir := t.TempDir()
	setupFixture(t, dir)

	cfg := fixtureConfig(dir)

	steps, err := passes.GeneratePass1Steps(context.Background(), cfg)
	if err != nil {
		t.Fatalf("GeneratePass1Steps: %v", err)
	}

	goldenCheck(t, "pass1_steps", formatSteps(steps))
}

// ── Pass 2 golden test ────────────────────────────────────────────────────────

// TestGoldenPass2Steps verifies that Pass 2 step generation for a 2-year
// project with the default configuration produces the exact expected command
// lines and dependency lists.
//
// This catches regressions in the default reports' args, the dashboard 'run'
// command lines, and dependency propagation from the main journal.
func TestGoldenPass2Steps(t *testing.T) {
	testutil.Hledger(t)
	dir := t.TempDir()

	// A main journal like the one 'init' writes, with known includes so
	// GetIncludes returns a full dependency list for the golden file.
	mustWrite(t, filepath.Join(dir, "main.journal"),
		"include sources/_manual/*/*.journal\ninclude sources/imports.journal\n")
	mustWrite(t, filepath.Join(dir, "sources", "_manual", "2023", "opening.journal"), "; stub\n")
	var imports strings.Builder
	for _, year := range []int{2023, 2024} {
		yearStr := strconv.Itoa(year)
		for _, src := range []string{"bank1/checking", "bank2/savings"} {
			rel := filepath.ToSlash(filepath.Join(src, "journal", yearStr, "jan.journal"))
			fmt.Fprintf(&imports, "include %s\n", rel)
			mustWrite(t, filepath.Join(dir, "sources", rel), "; stub\n")
		}
	}
	mustWrite(t, filepath.Join(dir, "sources", "imports.journal"), imports.String())
	mustWrite(t, filepath.Join(dir, "hledger-build.toml"), "")

	cfg, err := config.Load(filepath.Join(dir, "hledger-build.toml"))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg.FirstYear, cfg.CurrentYear = 2023, 2024
	cfg.SelfBinary = "hledger-build"

	steps, err := passes.GeneratePass2Steps(context.Background(), cfg)
	if err != nil {
		t.Fatalf("GeneratePass2Steps: %v", err)
	}

	goldenCheck(t, "pass2_steps", formatSteps(steps))
}
