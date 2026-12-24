package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/passes"
)

func newCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Validate the main journal with --strict",
		Long: `Runs 'hledger --strict check' on the main journal to catch undeclared
accounts/commodities, balance assertion failures and lot errors. Then it
warns about bank files that are ignored or overlap, and about transactions
still in expenses:unknown; warnings don't change the exit code.

Set checks in hledger-build.toml to run more of hledger's checks, eg
checks = ["ordereddates", "recentassertions"]. An entry can also be an
assert rule, eg "assert none daily type:A balance:<0".`,
		RunE:         func(cmd *cobra.Command, args []string) error { return runCheck(cmd.Context()) },
		SilenceUsage: true,
	}
}

func runCheck(ctx context.Context) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := checkHledgerVersion(ctx, cfg.HledgerBinary); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(cfg.ProjectRoot, cfg.MainJournal)); err != nil {
		return fmt.Errorf("%s not found; create it or set main_journal in hledger-build.toml", cfg.MainJournal)
	}

	if err := runHledgerCheck(ctx, cfg); err != nil {
		return fmt.Errorf("check failed for %s", cfg.MainJournal)
	}
	if !flagQuiet {
		_, _ = color.New(color.FgGreen, color.Bold).Println("\nAll checks passed.")
	}
	pass1Steps, err := passes.GeneratePass1Steps(ctx, cfg)
	if err != nil {
		return fmt.Errorf("generating ingest steps: %w", err)
	}
	if err := warnInputs(cfg, pass1Steps); err != nil {
		return err
	}
	warnUnknownExpenses(ctx, cfg)
	return nil
}

// warnUnknownExpenses prints a yellow warning, with a count per year, if the
// main journal contains expenses:unknown postings, suggesting
// 'hledger-build unknown'.
func warnUnknownExpenses(ctx context.Context, cfg *config.Config) {
	cmd := exec.CommandContext(ctx, cfg.HledgerBinary,
		"-n", "-f", cfg.MainJournal, "register", "expenses:unknown", "-O", "csv")
	cmd.Dir = cfg.ProjectRoot
	out, err := cmd.Output()
	if err != nil {
		return
	}
	records, err := csv.NewReader(bytes.NewReader(out)).ReadAll()
	if err != nil || len(records) == 0 {
		return
	}
	dateCol := slices.Index(records[0], "date")
	if dateCol < 0 {
		return
	}
	counts := map[string]int{}
	var years []string
	for _, rec := range records[1:] {
		if dateCol >= len(rec) || len(rec[dateCol]) < 4 {
			continue
		}
		year := rec[dateCol][:4]
		if counts[year] == 0 {
			years = append(years, year)
		}
		counts[year]++
	}
	if len(years) == 0 || flagQuiet {
		return
	}
	parts := make([]string, len(years))
	for i, y := range years {
		parts[i] = fmt.Sprintf("%s (%d)", y, counts[y])
	}
	_, _ = color.New(color.FgYellow, color.Bold).Printf(
		"\nWarning: expenses:unknown postings found in: %s\n", strings.Join(parts, ", "))
	fmt.Println("Run 'hledger-build unknown' to list them and the rules files to categorize them in.")
}

// runHledgerCheck runs `hledger -n -f MAIN --strict check [CHECKS...]`.
func runHledgerCheck(ctx context.Context, cfg *config.Config) error {
	args := slices.Concat([]string{"-n", "-f", cfg.MainJournal, "--strict", "check"}, cfg.Checks)

	cmd := exec.CommandContext(ctx, cfg.HledgerBinary, args...)
	cmd.Dir = cfg.ProjectRoot
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if !flagQuiet {
			_, _ = color.New(color.FgRed, color.Bold).Printf("✗ %s\n", cfg.MainJournal)
			if stderr.Len() > 0 {
				_, _ = fmt.Fprintf(os.Stderr, "%s\n", strings.TrimSpace(stderr.String()))
			}
		}
		return err
	}

	if !flagQuiet {
		_, _ = color.New(color.FgGreen).Printf("✓")
		fmt.Printf(" %s\n", cfg.MainJournal)
	}
	return nil
}
