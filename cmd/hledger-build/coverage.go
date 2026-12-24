package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/ratoru/hledger-build/internal/config"
	"github.com/ratoru/hledger-build/internal/passes"
	"github.com/ratoru/hledger-build/internal/runner"
)

// coverageReport says how complete the imported data is. It gives facts, not
// verdicts: a month without transactions may be a missing statement, or an
// account that was simply not used.
type coverageReport struct {
	Today   string           `json:"today"`
	Sources []sourceCoverage `json:"sources"`
	Prices  []priceCoverage  `json:"prices"`
	// Warnings are about statements that are skipped or overlap.
	Warnings []string `json:"warnings"`
}

// sourceCoverage describes the transactions converted from one source's
// statements. Hand-written entries for the same account don't count, since
// they would hide a missing statement.
type sourceCoverage struct {
	Source       string `json:"source"`
	Files        int    `json:"files"`
	Transactions int    `json:"transactions"`
	First        string `json:"first,omitempty"`
	Last         string `json:"last,omitempty"`
	DaysSince    *int   `json:"days_since_last"` // null without transactions
	// EmptyMonths are the months between First and Last with no transactions.
	EmptyMonths []string `json:"empty_months"`
	LongestGap  *dateGap `json:"longest_gap"` // null with fewer than two dates
	// EmptyFiles are statements that no transaction came from.
	EmptyFiles []string `json:"empty_files"`
}

// dateGap is the time between two consecutive transactions.
type dateGap struct {
	From string `json:"from"`
	To   string `json:"to"`
	Days int    `json:"days"`
}

// priceCoverage says how old the market price of a commodity held is.
type priceCoverage struct {
	Commodity string `json:"commodity"`
	Latest    string `json:"latest,omitempty"` // up to today
	DaysOld   *int   `json:"days_old"`         // null without a price
}

func newCoverageCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "coverage",
		Short: "Show how complete the data is: each source's dates and gaps, and price ages",
		Long: `Shows which period each source's statements cover, so that a missing one isn't
mistaken for a month without spending:

  - the first and last transaction, and how many days ago the last one was
  - months in between without transactions, and the longest gap
  - statements that no transaction came from
  - statements that are skipped, or that overlap

Only transactions converted from statements count, not hand-written ones.

It also shows the age of the latest market price of each commodity held, other
than the base currency: reports value holdings at that price, however old.

A gap isn't always a problem: some accounts are rarely used.`,
		Args:         cobra.NoArgs,
		RunE:         func(cmd *cobra.Command, _ []string) error { return runCoverage(cmd.Context(), asJSON, os.Stdout) },
		SilenceUsage: true,
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON instead of text")
	return cmd
}

func runCoverage(ctx context.Context, asJSON bool, w io.Writer) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	toolchain, err := toolchainID(ctx, cfg)
	if err != nil {
		return err
	}
	steps, err := passes.GeneratePass1Steps(ctx, cfg)
	if err != nil {
		return fmt.Errorf("finding source files: %w", err)
	}
	if err := requireBuilt(cfg, steps, toolchain); err != nil {
		return err
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	rep := coverageReport{Today: today.Format(time.DateOnly)}
	if rep.Sources, err = sourcesCoverage(ctx, cfg, steps, today); err != nil {
		return err
	}
	if rep.Prices, err = pricesCoverage(ctx, cfg, today); err != nil {
		return err
	}
	if rep.Warnings, err = inputWarnings(cfg, steps); err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	return writeCoverageText(w, rep)
}

// requireBuilt returns an error if a statement was added or changed since the
// last build, as the answer would then leave it out.
func requireBuilt(cfg *config.Config, steps []runner.Step, toolchain string) error {
	mf, err := loadManifest(manifestPath(cfg))
	if err != nil {
		return err
	}
	for _, step := range steps {
		hash, err := runner.ComputeHash(step, toolchain)
		if err != nil {
			return err
		}
		state, err := runner.CheckCache(step, hash, mf)
		if err != nil {
			return err
		}
		if state != runner.Fresh {
			return fmt.Errorf("%s is not up to date: run 'hledger-build' first", step.Output)
		}
	}
	return nil
}

// sourcesCoverage describes every source, including ones without statements.
func sourcesCoverage(
	ctx context.Context, cfg *config.Config, steps []runner.Step, today time.Time,
) ([]sourceCoverage, error) {
	covs := make([]sourceCoverage, len(cfg.DiscoveredSources))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(cfg.Jobs)
	for i, name := range cfg.DiscoveredSources {
		g.Go(func() error {
			var journals, empty []string
			for _, step := range steps {
				if step.Source != name || !step.IsIngestJournal {
					continue
				}
				journals = append(journals, step.Output)
				if has, err := hasContent(filepath.Join(cfg.ProjectRoot, step.Output)); err != nil {
					return err
				} else if !has {
					empty = append(empty, step.Deps[0])
				}
			}
			var dates []time.Time
			if len(journals) > 0 {
				var err error
				if dates, err = transactionDates(gctx, cfg, journals); err != nil {
					return err
				}
			}
			covs[i] = datesCoverage(dates, today)
			covs[i].Source, covs[i].Files = name, len(journals)
			covs[i].EmptyFiles = append(covs[i].EmptyFiles, empty...)
			return nil
		})
	}
	return covs, g.Wait()
}

// hasContent reports whether a journal has anything but blank and comment lines.
func hasContent(path string) (bool, error) {
	lines, err := readLines(path)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(lines, func(l string) bool {
		l = strings.TrimSpace(l)
		return l != "" && !strings.ContainsAny(l[:1], ";#*")
	}), nil
}

// transactionDates returns the date of each transaction in the journals. -I
// skips balance assertions and lot checks: these need the whole ledger.
func transactionDates(ctx context.Context, cfg *config.Config, journals []string) ([]time.Time, error) {
	args := []string{"-n", "-I"}
	for _, j := range journals {
		args = append(args, "-f", j)
	}
	out, err := hledgerOutput(ctx, cfg, append(args, "print", "-O", "csv")...)
	if err != nil {
		return nil, err
	}
	rows, err := csvColumns(out, "txnidx", "date")
	if err != nil {
		return nil, fmt.Errorf("reading transaction dates: %w", err)
	}
	var dates []time.Time
	prev := ""
	for _, row := range rows { // one per posting
		if row[0] == prev {
			continue
		}
		prev = row[0]
		date, err := time.Parse(time.DateOnly, row[1])
		if err != nil {
			return nil, fmt.Errorf("reading transaction dates: %w", err)
		}
		dates = append(dates, date)
	}
	return dates, nil
}

// datesCoverage describes the period that transaction dates cover.
func datesCoverage(dates []time.Time, today time.Time) sourceCoverage {
	// Empty rather than nil lists, so that they are [] in JSON.
	cov := sourceCoverage{Transactions: len(dates), EmptyMonths: []string{}, EmptyFiles: []string{}}
	if len(dates) == 0 {
		return cov
	}
	dates = slices.SortedFunc(slices.Values(dates), time.Time.Compare)
	first, last := dates[0], dates[len(dates)-1]
	since := max(daysBetween(last, today), 0)
	cov.First, cov.Last, cov.DaysSince = first.Format(time.DateOnly), last.Format(time.DateOnly), &since

	const month = "2006-01"
	used := map[string]bool{}
	for i, d := range dates {
		used[d.Format(month)] = true
		if i == 0 {
			continue
		}
		if days := daysBetween(dates[i-1], d); days > 0 && (cov.LongestGap == nil || days > cov.LongestGap.Days) {
			cov.LongestGap = &dateGap{dates[i-1].Format(time.DateOnly), d.Format(time.DateOnly), days}
		}
	}
	for m := time.Date(first.Year(), first.Month(), 1, 0, 0, 0, 0, time.UTC); m.Before(last); m = m.AddDate(0, 1, 0) {
		if key := m.Format(month); !used[key] {
			cov.EmptyMonths = append(cov.EmptyMonths, key)
		}
	}
	return cov
}

func daysBetween(a, b time.Time) int { return int(b.Sub(a).Hours() / 24) }

// pricesCoverage finds the latest price, up to today, of each commodity held
// today except the base currency.
func pricesCoverage(ctx context.Context, cfg *config.Config, today time.Time) ([]priceCoverage, error) {
	const held, prices, stats = "held", "prices", "stats"
	out, err := hledgerOutput(ctx, cfg, "-n", "-f", cfg.MainJournal, "run",
		"--", "echo", outputMarker+held,
		"--", "balance", "type:AL", "--historical", "--end", today.AddDate(0, 0, 1).Format(time.DateOnly),
		"--flat", "--no-total", "--layout=bare", "-O", "csv",
		"--", "echo", outputMarker+prices, "--", "prices",
		"--", "echo", outputMarker+stats, "--", "stats")
	if err != nil {
		return nil, err
	}
	outputs := splitMarked(string(out))
	rows, err := csvColumns([]byte(outputs[held]), "commodity", "balance")
	if err != nil {
		return nil, fmt.Errorf("reading holdings: %w", err)
	}
	base := baseCurrency(outputs[stats])
	commodities := map[string]bool{}
	for _, row := range rows {
		if row[0] != "" && row[0] != base && strings.ContainsAny(row[1], "123456789") {
			commodities[row[0]] = true
		}
	}

	latest := latestPrices(outputs[prices], today)
	covs := []priceCoverage{}
	for _, c := range slices.Sorted(maps.Keys(commodities)) {
		cov := priceCoverage{Commodity: c}
		if date, ok := latest[c]; ok {
			days := daysBetween(date, today)
			cov.Latest, cov.DaysOld = date.Format(time.DateOnly), &days
		}
		covs = append(covs, cov)
	}
	return covs, nil
}

// baseCurrency reads the "Base currency : $ (USD)" line of 'hledger stats'.
func baseCurrency(stats string) string {
	for line := range strings.Lines(stats) {
		if name, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "Base currency" {
			symbol, _, _ := strings.Cut(strings.TrimSpace(value), " (")
			return strings.Trim(symbol, `"`)
		}
	}
	return ""
}

// latestPrices reads 'hledger prices' output, lines such as
// `P 2026-12-31 VTI $340.00` or `P 2026-12-31 "My Fund" 2 EUR`, and returns
// each commodity's latest price date, ignoring dates after today.
func latestPrices(prices string, today time.Time) map[string]time.Time {
	latest := map[string]time.Time{}
	for line := range strings.Lines(prices) {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 3)
		if len(fields) < 3 || fields[0] != "P" {
			continue
		}
		date, err := time.Parse(time.DateOnly, fields[1])
		if err != nil || date.After(today) {
			continue
		}
		commodity, _, _ := strings.Cut(fields[2], " ")
		if quoted, ok := strings.CutPrefix(fields[2], `"`); ok {
			commodity, _, _ = strings.Cut(quoted, `"`)
		}
		if date.After(latest[commodity]) {
			latest[commodity] = date
		}
	}
	return latest
}

// hledgerOutput runs hledger in the project directory and returns its stdout.
func hledgerOutput(ctx context.Context, cfg *config.Config, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cfg.HledgerBinary, args...)
	cmd.Dir = cfg.ProjectRoot
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("hledger %s: %w%s", strings.Join(args, " "), err, exitStderr(err))
	}
	return out, nil
}

// csvColumns returns the named columns of each row of CSV data with a header.
func csvColumns(data []byte, names ...string) ([][]string, error) {
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if errors.Is(err, io.EOF) || (err == nil && len(records) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cols := make([]int, len(names))
	for i, name := range names {
		if cols[i] = slices.Index(records[0], name); cols[i] < 0 {
			return nil, fmt.Errorf("missing column %q in %q", name, records[0])
		}
	}
	rows := make([][]string, 0, len(records)-1)
	for _, rec := range records[1:] {
		row := make([]string, len(cols))
		for i, c := range cols {
			row[i] = rec[c]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func writeCoverageText(w io.Writer, rep coverageReport) error {
	var b strings.Builder
	days := func(n *int) string {
		if n == nil {
			return "—"
		}
		return strconv.Itoa(*n)
	}

	fmt.Fprintf(&b, "Statements, as of %s:\n\n", rep.Today)
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Source\tFirst\tLast\tDays since\tTransactions\tFiles\tLongest gap")
	for _, s := range rep.Sources {
		gap := "—"
		if s.LongestGap != nil {
			gap = fmt.Sprintf("%d days, %s to %s", s.LongestGap.Days, s.LongestGap.From, s.LongestGap.To)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%d\t%s\n", s.Source,
			cmp.Or(s.First, "—"), cmp.Or(s.Last, "—"), days(s.DaysSince), s.Transactions, s.Files, gap)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	var notes []string
	for _, s := range rep.Sources {
		if len(s.EmptyMonths) > 0 {
			notes = append(notes, fmt.Sprintf("%s: no transactions in %s", s.Source, monthRanges(s.EmptyMonths)))
		}
		for _, f := range s.EmptyFiles {
			notes = append(notes, f+": no transactions came from this file")
		}
	}
	if notes = append(notes, rep.Warnings...); len(notes) > 0 {
		b.WriteString("\nCheck that nothing is missing or counted twice:\n\n")
		for _, n := range notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
	}

	if len(rep.Prices) > 0 {
		b.WriteString("\nLatest market prices of commodities held:\n\n")
		tw = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Commodity\tLatest\tDays old")
		for _, p := range rep.Prices {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Commodity, cmp.Or(p.Latest, "no price"), days(p.DaysOld))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// monthRanges shortens a sorted list of months: "2025-03, 2025-05 to 2025-08".
func monthRanges(months []string) string {
	var ranges []string
	for i := 0; i < len(months); {
		j := i
		for j+1 < len(months) && nextMonth(months[j]) == months[j+1] {
			j++
		}
		if r := months[i]; i == j {
			ranges = append(ranges, r)
		} else {
			ranges = append(ranges, r+" to "+months[j])
		}
		i = j + 1
	}
	return strings.Join(ranges, ", ")
}

func nextMonth(month string) string {
	t, err := time.Parse("2006-01", month)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 1, 0).Format("2006-01")
}
