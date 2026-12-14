package main

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/ratoru/hledger-build/internal/config"
)

func newMetricsCmd() *cobra.Command {
	var opts metricsOptions
	cmd := &cobra.Command{
		Use:   "metrics",
		Short: "Compute monthly personal finance metrics for a single year",
		Long: `Compute monthly personal finance metrics for a single year.

Options not given on the command line come from [reports.metrics] in
hledger-build.toml, so the output matches the {year}-metrics.html report.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMetrics(cmd.Context(), opts, cmd.Flags().Changed, os.Stdout)
		},
		SilenceUsage: true,
	}
	f := cmd.Flags()
	f.StringVarP(&opts.File, "file", "f", "", "journal file (default: the main journal)")
	f.IntVar(&opts.Year, "year", 0, "year (required)")
	f.StringVar(&opts.Format, "format", "text", "output format: text or html")
	f.IntVar(&opts.FireFactor, "fire-factor", 0, "FIRE multiplier (default: fire_factor, 25)")
	f.StringSliceVar(
		&opts.ExcludeExpenses,
		"exclude-expenses",
		nil,
		"expense account queries to exclude from daily avg, comma-separated (default: accounts.exclude_expenses, expenses:taxes)",
	)
	f.StringSliceVar(
		&opts.ExcludeRevenue,
		"exclude-revenue",
		nil,
		"revenue account queries to exclude from daily avg, comma-separated (default: accounts.exclude_revenue, revenue:gift,type:G)",
	)
	f.StringVar(&opts.CashAssets, "cash-assets", "",
		"liquid cash account for short runway (default: accounts.cash_assets, assets:cash)")
	f.StringVar(
		&opts.Currency,
		"currency",
		"",
		"commodity to express everything in (default: currency; if unset, the main commodity, with spending and income at cost)",
	)
	f.IntVar(&opts.Age, "age", 0, "age for AAW/PAW thresholds (default: age; 0 = skip)")
	_ = cmd.MarkFlagRequired("year")
	return cmd
}

type metricsOptions struct {
	File            string
	Year            int
	Format          string
	FireFactor      int
	ExcludeExpenses []string
	ExcludeRevenue  []string
	CashAssets      string
	Currency        string
	Age             int
}

// monthMetrics holds one row of the metrics report (a month, or the year).
type monthMetrics struct {
	Period   string // "2026-01", or "Year"
	DailyExp float64
	DailyInc float64
	NetWorth float64

	Savings    float64 // percent
	HasSavings bool    // false when take-home income is zero

	ShortRun   float64 // days
	LongRun    float64 // days
	Fire       float64
	HasRunways bool // false when there was no spending

	AAW, PAW float64 // only meaningful when Age > 0
}

// metricsReport is everything the text and HTML renderers need.
type metricsReport struct {
	Year       int
	Commodity  string
	Ignored    []string // other commodities found, left out of the figures
	Converted  bool     // spending and income converted to a requested currency, not at cost
	Months     []monthMetrics
	Total      monthMetrics
	FireFactor int
	Age        int
}

// tidyAmounts maps "YYYY-MM" → commodity → amount.
type tidyAmounts map[string]map[string]float64

func runMetrics(ctx context.Context, opts metricsOptions, changed func(flag string) bool, w io.Writer) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	opts = withMetricsConfig(opts, cfg.Reports.Metrics, changed)
	if opts.File == "" {
		opts.File = cfg.MainJournal
	}
	if opts.Format != "text" && opts.Format != "html" {
		return fmt.Errorf("unknown format %q: must be text or html", opts.Format)
	}

	baseArgs := []string{
		"-n", "-f", opts.File,
		"balance", "-M",
		"-b", fmt.Sprintf("%d-01-01", opts.Year),
		"-e", fmt.Sprintf("%d-01-01", opts.Year+1),
		"-O", "csv", "--layout=tidy", "-N", "--depth", "1",
	}
	// Collapse everything into one commodity. Spending and income count at
	// what they cost (or, with a currency, valued on the day they happened);
	// balances count at market value at each month end, so investments are
	// worth what they would sell for. Without a market price, a commodity is
	// valued at its latest purchase or sale price (--infer-market-prices).
	flowValue, stockValue := "--cost", "--value=end"
	if opts.Currency != "" {
		flowValue, stockValue = "--value=then,"+opts.Currency, "--value=end,"+opts.Currency
	}
	stockArgs := []string{stockValue, "--infer-market-prices"}

	queries := map[string][]string{
		"expenses":    slices.Concat([]string{"type:X", flowValue}, negate(opts.ExcludeExpenses)),
		"revenue":     slices.Concat([]string{"type:R", flowValue}, negate(opts.ExcludeRevenue)),
		"assets":      slices.Concat([]string{"type:A", "--historical"}, stockArgs),
		"liabilities": slices.Concat([]string{"type:L", "--historical"}, stockArgs),
		"cash":        slices.Concat([]string{opts.CashAssets, "--historical"}, stockArgs),
	}
	// Pay deductions (eg income taxes): excluded from spending, but subtracted
	// from gross income to get take-home income.
	if excl := nonEmpty(opts.ExcludeExpenses); len(excl) > 0 {
		queries["deductions"] = slices.Concat([]string{"type:X", flowValue}, excl)
	}

	results := make(map[string]tidyAmounts, len(queries))
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	for name, q := range queries {
		g.Go(func() error {
			args := slices.Concat(baseArgs, q)
			out, err := exec.CommandContext(gctx, cfg.HledgerBinary, args...).Output()
			if err != nil {
				return fmt.Errorf("hledger %s: %w%s", strings.Join(args, " "), err, exitStderr(err))
			}
			data, err := parseTidyCSV(string(out))
			if err != nil {
				return fmt.Errorf("parsing %s: %w", name, err)
			}
			mu.Lock()
			results[name] = data
			mu.Unlock()
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	commodity, ignored := chooseCommodity(opts.Currency, results)
	rep := computeMetrics(opts, commodity, func(name, period string) float64 {
		return results[name][period][commodity]
	})
	rep.Ignored = ignored
	rep.Converted = opts.Currency != ""

	if opts.Format == "html" {
		return renderMetricsHTML(w, rep)
	}
	return renderMetricsText(w, rep)
}

// withMetricsConfig fills every option whose flag was not given from
// [reports.metrics], so running the command by hand gives the same figures as
// the {year}-metrics.html report the build makes.
func withMetricsConfig(opts metricsOptions, mc config.MetricsReport, changed func(flag string) bool) metricsOptions {
	if !changed("fire-factor") {
		opts.FireFactor = mc.FireFactor
	}
	if !changed("exclude-expenses") {
		opts.ExcludeExpenses = mc.Accounts.ExcludeExpenses
	}
	if !changed("exclude-revenue") {
		opts.ExcludeRevenue = mc.Accounts.ExcludeRevenue
	}
	if !changed("cash-assets") {
		opts.CashAssets = mc.Accounts.CashAssets
	}
	if !changed("currency") {
		opts.Currency = mc.Currency
	}
	if !changed("age") {
		opts.Age = mc.Age
	}
	return opts
}

// computeMetrics derives the monthly and yearly figures. get returns the raw
// hledger amount of a named query for a "YYYY-MM" period.
func computeMetrics(opts metricsOptions, commodity string, get func(name, period string) float64) metricsReport {
	rep := metricsReport{
		Year:       opts.Year,
		Commodity:  commodity,
		FireFactor: opts.FireFactor,
		Age:        opts.Age,
	}

	var totalExp, totalInc, totalDeductions, daysInYear float64

	for m := time.January; m <= time.December; m++ {
		period := fmt.Sprintf("%d-%02d", opts.Year, int(m))
		days := float64(daysInMonth(opts.Year, m))
		daysInYear += days

		exp := get("expenses", period)
		inc := -get("revenue", period) // revenue is negative in hledger
		deductions := get("deductions", period)

		totalExp += exp
		totalInc += inc
		totalDeductions += deductions

		rep.Months = append(rep.Months, rowMetrics(period, exp, inc, deductions,
			get("assets", period), get("liabilities", period), get("cash", period), days, opts))
	}

	// The year row uses yearly averages, and December's closing balances.
	dec := fmt.Sprintf("%d-12", opts.Year)
	rep.Total = rowMetrics("Year", totalExp, totalInc, totalDeductions,
		get("assets", dec), get("liabilities", dec), get("cash", dec), daysInYear, opts)
	return rep
}

// rowMetrics computes one row from a period's flows (exp, inc, deductions,
// over days) and its closing balances (assets, liabilities, cash).
func rowMetrics(period string, exp, inc, deductions, assets, liabilities, cash, days float64,
	opts metricsOptions,
) monthMetrics {
	row := monthMetrics{
		Period:   period,
		DailyExp: exp / days,
		DailyInc: inc / days,
		NetWorth: assets + liabilities,
	}
	if takeHome := inc - deductions; takeHome != 0 {
		row.Savings = (takeHome - exp) / takeHome * 100
		row.HasSavings = true
	}
	if row.DailyExp > 0 {
		row.ShortRun = cash / row.DailyExp
		row.LongRun = assets / row.DailyExp
		row.Fire = row.DailyExp * 365 * float64(opts.FireFactor)
		row.HasRunways = true
	}
	if opts.Age > 0 {
		annualInc := row.DailyInc * 365
		row.AAW = annualInc * float64(opts.Age) / 10 / 2
		row.PAW = annualInc * float64(opts.Age) / 10 * 2
	}
	return row
}

// chooseCommodity picks the commodity the report is expressed in: the
// requested currency, or else the commodity with the largest flows through
// expenses and revenue. It also returns the other commodities seen, which the
// report leaves out.
func chooseCommodity(currency string, results map[string]tidyAmounts) (string, []string) {
	flows := map[string]float64{} // commodity → total size of its income and spending
	for name, data := range results {
		for _, byComm := range data {
			for comm, v := range byComm {
				if name == "expenses" || name == "revenue" {
					flows[comm] += math.Abs(v)
				} else {
					flows[comm] += 0 // still seen, so it can be reported as left out
				}
			}
		}
	}

	comms := slices.Sorted(maps.Keys(flows))
	chosen := currency
	if chosen == "" && len(comms) > 0 {
		chosen = slices.MaxFunc(comms, func(a, b string) int {
			// Largest flows wins; on a tie the alphabetically first.
			return cmp.Or(cmp.Compare(flows[a], flows[b]), strings.Compare(b, a))
		})
	}
	return chosen, slices.DeleteFunc(comms, func(c string) bool { return c == chosen })
}

// parseTidyCSV parses `hledger balance -O csv --layout=tidy` output, whose
// columns are account, period, start_date, end_date, commodity, value.
// Amounts are summed per month and commodity.
func parseTidyCSV(data string) (tidyAmounts, error) {
	result := tidyAmounts{}
	data = strings.TrimSpace(data)
	if data == "" {
		return result, nil
	}
	records, err := csv.NewReader(strings.NewReader(data)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parsing CSV: %w", err)
	}
	if len(records) == 0 {
		return result, nil
	}

	col := map[string]int{}
	for i, h := range records[0] {
		col[h] = i
	}
	startIdx, ok1 := col["start_date"]
	commIdx, ok2 := col["commodity"]
	valueIdx, ok3 := col["value"]
	if !ok1 || !ok2 || !ok3 {
		return nil, fmt.Errorf("unexpected CSV header %q (is this hledger 2?)", records[0])
	}

	for _, row := range records[1:] {
		if len(row) <= max(startIdx, commIdx, valueIdx) || len(row[startIdx]) < 7 {
			continue
		}
		v, err := parseTidyValue(row[valueIdx])
		if err != nil {
			return nil, err
		}
		period := row[startIdx][:7]
		if result[period] == nil {
			result[period] = map[string]float64{}
		}
		result[period][row[commIdx]] += v
	}
	return result, nil
}

// parseTidyValue parses a bare tidy-CSV quantity such as "1950.00", "-12",
// or "1234,50" (a commodity whose decimal mark is a comma). Tidy output has
// no digit group marks, so a lone comma is the decimal mark.
func parseTidyValue(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if strings.Contains(s, ",") && !strings.Contains(s, ".") {
		s = strings.Replace(s, ",", ".", 1)
	}
	s = strings.ReplaceAll(s, ",", "")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("unexpected amount %q", s)
	}
	return v, nil
}

// negate turns account queries into exclusions ("not:QUERY").
func negate(queries []string) []string {
	var out []string
	for _, q := range nonEmpty(queries) {
		out = append(out, "not:"+q)
	}
	return out
}

func nonEmpty(ss []string) []string {
	var out []string
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// exitStderr returns ": <stderr>" for a failed command, if it printed any.
func exitStderr(err error) string {
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && len(exitErr.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(exitErr.Stderr))
	}
	return ""
}

// daysInMonth returns the number of days in the given month of the given year.
func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// ── Formatting ─────────────────────────────────────────────────────────────────

// formatMoney renders v with digit grouping and the commodity symbol, eg
// "$1,234.56", "€1,234.56" or "1,234.56 USD".
func formatMoney(v float64, commodity string, decimals int) string {
	num := groupDigits(math.Abs(v), decimals)
	sign := ""
	if v < 0 && num != groupDigits(0, decimals) {
		sign = "-"
	}
	switch {
	case commodity == "":
		return sign + num
	case utf8.RuneCountInString(commodity) == 1 && !unicode.IsLetter([]rune(commodity)[0]):
		return sign + commodity + num // a symbol like $ or €
	default:
		return sign + num + " " + commodity
	}
}

// dash returns s, or "—" when the value isn't defined (ok is false).
func dash(ok bool, s string) string {
	if ok {
		return s
	}
	return "—"
}

// groupDigits formats a non-negative number with comma digit groups.
func groupDigits(v float64, decimals int) string {
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	intPart, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if frac != "" {
		b.WriteByte('.')
		b.WriteString(frac)
	}
	return b.String()
}

func formatDays(v float64) string { return groupDigits(math.Round(v), 0) + "d" }

func formatPercent(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) + "%" }

// ── Text output ────────────────────────────────────────────────────────────────

func renderMetricsText(w io.Writer, rep metricsReport) error {
	money := func(v float64) string { return formatMoney(v, rep.Commodity, 2) }

	var b strings.Builder
	fmt.Fprintf(&b, "Financial Metrics: %d\n\n", rep.Year)

	header := fmt.Sprintf("%-10s %13s %13s %14s %9s %10s %10s %14s",
		"Month", "Daily Exp", "Daily Inc", "Net Worth", "Savings%", "Short Run", "Long Run", "FIRE#")
	widths := []int{10, 13, 13, 14, 9, 10, 10, 14}
	if rep.Age > 0 {
		header += fmt.Sprintf(" %14s %14s", "Min AAW", "Min PAW")
		widths = append(widths, 14, 14)
	}
	seps := make([]string, len(widths))
	for i, n := range widths {
		seps[i] = strings.Repeat("-", n)
	}
	sep := strings.Join(seps, " ")

	row := func(label string, m monthMetrics) {
		fmt.Fprintf(&b, "%-10s %13s %13s %14s %9s %10s %10s %14s",
			label, money(m.DailyExp), money(m.DailyInc), money(m.NetWorth),
			dash(m.HasSavings, formatPercent(m.Savings)),
			dash(m.HasRunways, formatDays(m.ShortRun)),
			dash(m.HasRunways, formatDays(m.LongRun)),
			dash(m.HasRunways, money(m.Fire)))
		if rep.Age > 0 {
			fmt.Fprintf(&b, " %14s %14s", money(m.AAW), money(m.PAW))
		}
		b.WriteByte('\n')
	}

	b.WriteString(header + "\n" + sep + "\n")
	for _, m := range rep.Months {
		row(m.Period, m)
	}
	b.WriteString(sep + "\n")
	row("Year Avg", rep.Total)

	b.WriteString("\nNotes:\n")
	for _, n := range metricsNotes(rep) {
		fmt.Fprintf(&b, "  %-14s %s\n", n.Term+":", n.Text)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

type metricsNote struct{ Term, Text string }

func metricsNotes(rep metricsReport) []metricsNote {
	notes := []metricsNote{
		{"Daily Exp/Inc", "average for the month/year, excl. pay deductions, windfalls and capital gains"},
		{"Net Worth", "assets minus liabilities at end of period"},
		{"Savings%", "(take-home income - expenses) / take-home income"},
		{"Short Runway", "liquid cash / daily expense"},
		{"Long Runway", "total assets / daily expense"},
		{"FIRE#", fmt.Sprintf("%dx annual expenses (Financial Independence, Retire Early)", rep.FireFactor)},
	}
	if rep.Age > 0 {
		notes = append(notes, metricsNote{"AAW/PAW", fmt.Sprintf(
			"target net worth benchmarks (Average/Prodigious Accumulator of Wealth) at age %d", rep.Age)})
	}
	flows := "spending and income at cost"
	if rep.Converted {
		flows = "spending and income valued on the day they happened"
	}
	notes = append(notes, metricsNote{"Valuation",
		flows + "; net worth and runways at market value at the end of each period"})
	if len(rep.Ignored) > 0 {
		notes = append(notes, metricsNote{
			"Commodities",
			fmt.Sprintf(
				"figures are in %s; amounts in %s are left out (set [reports.metrics] currency, or pass --currency, to convert them)",
				rep.Commodity,
				strings.Join(rep.Ignored, ", "),
			),
		})
	}
	return notes
}
