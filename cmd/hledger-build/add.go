package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

func newAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "add",
		Short:        "Scaffold new project components",
		SilenceUsage: true,
	}
	cmd.AddCommand(newAddYearCmd())
	cmd.AddCommand(newAddSourceCmd())
	return cmd
}

func newAddYearCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "year <YEAR>",
		Short: "Scaffold a new year in an existing hledger-build project",
		Long: `Scaffold a new year in an existing hledger-build project.

Creates:
  - sources/_manual/<year>/budget.journal      periodic budget rules
  - sources/_manual/<year>/valuations.journal  end-of-year investment valuations
  - sources/<source>/raw/<year>/               raw import directory for each source

The main journal needs no changes: it picks up the new year's manual
journals and imports automatically.`,
		Args:         cobra.ExactArgs(1),
		RunE:         func(cmd *cobra.Command, args []string) error { return runAddYear(cmd.Context(), args[0]) },
		SilenceUsage: true,
	}
}

func newAddSourceCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "source <name>",
		Short:        "Scaffold a new source in an existing hledger-build project",
		Args:         cobra.ExactArgs(1),
		RunE:         func(cmd *cobra.Command, args []string) error { return runAddSource(cmd.Context(), args[0]) },
		SilenceUsage: true,
	}
}

func runAddYear(_ context.Context, yearArg string) error {
	year, err := parseYear(yearArg)
	if err != nil {
		return err
	}

	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	root := cfg.ProjectRoot
	dirs := cfg.Directories

	// Guard against overwriting an existing year.
	manualYearDir := filepath.Join(root, dirs.Sources, dirs.Manual, yearArg)
	if _, err := os.Stat(manualYearDir); err == nil {
		return fmt.Errorf("%s already exists; year %d seems to be set up already", relOrAbs(root, manualYearDir), year)
	}

	// Create sources/_manual/{year}/
	if err := os.MkdirAll(manualYearDir, 0o750); err != nil {
		return fmt.Errorf("creating directory %s: %w", relOrAbs(root, manualYearDir), err)
	}
	fmt.Printf("created  %s/\n", relOrAbs(root, manualYearDir))

	// Write budget.journal — periodic transaction rules for the budget report.
	budgetPath := filepath.Join(manualYearDir, "budget.journal")
	if _, err := os.Stat(budgetPath); os.IsNotExist(err) {
		if err := os.WriteFile(budgetPath, []byte(manualBudgetContent(year)), 0o600); err != nil {
			return fmt.Errorf("writing budget.journal: %w", err)
		}
		fmt.Printf("created  %s\n", relOrAbs(root, budgetPath))
	}

	// Write valuations.journal — end-of-year investment valuation entries.
	valuationsPath := filepath.Join(manualYearDir, "valuations.journal")
	if _, err := os.Stat(valuationsPath); os.IsNotExist(err) {
		if err := os.WriteFile(valuationsPath, []byte(manualValuationsContent(year)), 0o600); err != nil {
			return fmt.Errorf("writing valuations.journal: %w", err)
		}
		fmt.Printf("created  %s\n", relOrAbs(root, valuationsPath))
	}

	// Create raw/{year}/ under each existing source.
	for _, src := range cfg.DiscoveredSources {
		rawYearDir := filepath.Join(root, dirs.Sources, filepath.FromSlash(src), dirs.Raw, yearArg)
		if err := os.MkdirAll(rawYearDir, 0o750); err != nil {
			return fmt.Errorf("creating directory %s: %w", relOrAbs(root, rawYearDir), err)
		}
		fmt.Printf("created  %s/\n", relOrAbs(root, rawYearDir))
	}

	_, _ = color.New(color.FgGreen, color.Bold).Printf("\nYear %s added. Next steps:\n", yearArg)
	fmt.Printf("  1. Drop %s CSVs into the raw/%s/ dir of each source\n", yearArg, yearArg)
	fmt.Println("  2. Run: hledger-build run")
	return nil
}

func runAddSource(_ context.Context, sourcePath string) error {
	clean := filepath.ToSlash(strings.Trim(sourcePath, "/"))
	parts := strings.Split(clean, "/")
	if slices.Contains(parts, "") {
		return fmt.Errorf("source path must not contain empty components, got %q", sourcePath)
	}

	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	root := cfg.ProjectRoot
	dirs := cfg.Directories

	// Guard against overwriting an existing source.
	sourceDir := filepath.Join(root, dirs.Sources, filepath.FromSlash(clean))
	if _, err := os.Stat(sourceDir); err == nil {
		return fmt.Errorf("source %q already exists at %s", clean, relOrAbs(root, sourceDir))
	}

	// Collect years to pre-create raw/{year}/ dirs.
	var years []string
	for y := cfg.FirstYear; y <= cfg.CurrentYear; y++ {
		years = append(years, strconv.Itoa(y))
	}

	if len(years) == 0 {
		// No years discovered; create raw/ only so discovery works after the first run.
		rawDir := filepath.Join(sourceDir, dirs.Raw)
		if err := os.MkdirAll(rawDir, 0o750); err != nil {
			return fmt.Errorf("creating directory %s: %w", relOrAbs(root, rawDir), err)
		}
		fmt.Printf("created  %s/\n", relOrAbs(root, rawDir))
	} else {
		for _, y := range years {
			rawYearDir := filepath.Join(sourceDir, dirs.Raw, y)
			if err := os.MkdirAll(rawYearDir, 0o750); err != nil {
				return fmt.Errorf("creating directory %s: %w", relOrAbs(root, rawYearDir), err)
			}
			fmt.Printf("created  %s/\n", relOrAbs(root, rawYearDir))
		}
	}

	// Write main.rules skeleton (reuses the same template as init).
	rulesPath := filepath.Join(sourceDir, "main.rules")
	if err := os.WriteFile(rulesPath, []byte(exampleRules), 0o600); err != nil {
		return fmt.Errorf("writing main.rules: %w", err)
	}
	fmt.Printf("created  %s\n", relOrAbs(root, rulesPath))

	categorizationPath := filepath.Join(sourceDir, "categorization.rules")
	if err := os.WriteFile(categorizationPath, []byte(categorizationRulesHeader), 0o600); err != nil {
		return fmt.Errorf("writing categorization.rules: %w", err)
	}
	fmt.Printf("created  %s\n", relOrAbs(root, categorizationPath))

	_, _ = color.New(color.FgGreen, color.Bold).Printf("\nSource %q added. Next steps:\n", clean)
	fmt.Printf("  1. Edit %s to match your bank's CSV format\n", relOrAbs(root, rulesPath))
	fmt.Printf("  2. Drop CSVs into %s/{year}/\n", relOrAbs(root, filepath.Join(sourceDir, dirs.Raw)))
	fmt.Println("  3. Run: hledger-build run")
	return nil
}

// parseYear validates a year string and returns its integer value.
func parseYear(s string) (int, error) {
	if len(s) != 4 {
		return 0, fmt.Errorf("year must be a 4-digit number, got %q", s)
	}
	y, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("year must be a 4-digit number, got %q", s)
	}
	return y, nil
}
