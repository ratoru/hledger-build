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
		Short: "Compute personal finance metrics: per year, or per month of one year",
		Long: `Compute personal finance metrics: savings rate, net worth, runway and more.

Without --year, there is one row per year, over all the project's years, as
in reports/metrics.html. With --year, there is one row per month of that
year, as in reports/{year}-metrics.html.

Options not given on the command line come from [reports.metrics] in
hledger-build.toml, so the output matches the reports.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMetrics(cmd.Context(), opts, cmd.Flags().Changed, os.Stdout)
		},
		SilenceUsage: true,
	}
	f := cmd.Flags()
	f.StringVarP(&opts.File, "file", "f", "", "journal file (default: the main journal)")
	f.IntVar(&opts.Year, "year", 0, "show the months of this year (default: one row per year)")
	f.StringVar(&opts.Years, "years", "",
		"with one row per year, the years to show: FIRST-LAST or YEAR (default: the project's years)")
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
	f.IntVar(&opts.Age, "age", 0,
		"your age in the current year, for AAW/PAW thresholds (default: age; 0 = skip)")
	return cmd
}

type metricsOptions struct {
	File            string
	Year            int
	Years           string // "FIRST-LAST" or "YEAR", when Year is 0
	Format          string
	FireFactor      int
	ExcludeExpenses []string
	ExcludeRevenue  []string
	CashAssets      string
	Currency        string
	Age             int // in AgeYear
	AgeYear         int // the project's current year; earlier years use a younger age
}

// periodMetrics holds one row of the metrics report: a month or a year, or
// the total of all rows.
type periodMetrics struct {
	Label    string // "2026-01", "2026", or the total's label
	Name     string // "Jan 2026" or "2026" (rows only)
	Tick     string // chart axis label: "Jan" or "2026" (rows only)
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

// metricsPeriod is one row's time span, as hledger reports it.
type metricsPeriod struct {
	Key        string    // hledger's start_date, eg "2026-01-01"
	Label      string    // "2026-01" or "2026"
	Name       string    // "Jan 2026" or "2026"
	Tick       string    // chart axis label: "Jan" or "2026"
	Year       int       // the year it falls in
	Start, End time.Time // End is exclusive
}

// metricsReport is everything the text and HTML renderers need.
type metricsReport struct {
	Yearly     bool   // one row per year, rather than per month of one year
	Span       string // "2026", or "2022–2026"
	Commodity  string
	Ignored    []string // other commodities found, left out of the figures
	Converted  bool     // spending and income converted to a requested currency, not at cost
	DataSpan   string   // the transactions' dates, when they don't cover the whole report
	Rows       []periodMetrics
	Total      periodMetrics
	FireFactor int
	Age        int // in the report's last year
}

// tidyAmounts maps a period's start date ("2026-01-01") → commodity → amount.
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

	yearly := opts.Year == 0
	first, last := opts.Year, opts.Year
	switch {
	case !yearly && opts.Years != "":
		return errors.New("--year and --years can't be used together")
	case yearly && opts.Years != "":
		if first, last, err = parseYears(opts.Years); err != nil {
			return err
		}
	case yearly:
		first, last = cfg.FirstYear, cfg.CurrentYear
		if first == 0 || last == 0 {
			return errors.New("no years found (no raw/{year} directories, and no first_year/current_year " +
				"in hledger-build.toml): pass --years or --year")
		}
	}
	opts.AgeYear = cmp.Or(cfg.CurrentYear, last)
	interval := "-M"
	if yearly {
		interval = "-Y"
	}

	baseArgs := []string{
		"-n", "-f", opts.File,
		"balance", interval,
		"-b", fmt.Sprintf("%d-01-01", first),
		"-e", fmt.Sprintf("%d-01-01", last+1),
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
	var txns dateSpan
	g.Go(func() error {
		args := []string{"-n", "-f", opts.File, "stats"}
		out, err := exec.CommandContext(gctx, cfg.HledgerBinary, args...).Output()
		if err != nil {
			return fmt.Errorf("hledger %s: %w%s", strings.Join(args, " "), err, exitStderr(err))
		}
		txns = parseTxnSpan(string(out))
		return nil
	})
	if err := g.Wait(); err != nil {
		return err
	}

	commodity, ignored := chooseCommodity(opts.Currency, results)
	rep := computeMetrics(opts, commodity, metricsPeriods(yearly, first, last), txns,
		func(name, key string) float64 { return results[name][key][commodity] })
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

// parseYears parses --years: "2022-2026", or "2026" for a single year.
func parseYears(s string) (int, int, error) {
	a, b, isRange := strings.Cut(s, "-")
	if !isRange {
		b = a
	}
	first, err1 := strconv.Atoi(strings.TrimSpace(a))
	last, err2 := strconv.Atoi(strings.TrimSpace(b))
	if err1 != nil || err2 != nil || first < 1 || last < first {
		return 0, 0, fmt.Errorf("invalid --years %q: want FIRST-LAST, eg 2022-2026, or one year", s)
	}
	return first, last, nil
}

// metricsPeriods lists the report's rows: the years first..last, or the
// months of the year first (when last is the same year).
func metricsPeriods(yearly bool, first, last int) []metricsPeriod {
	var ps []metricsPeriod
	if yearly {
		for y := first; y <= last; y++ {
			label := strconv.Itoa(y)
			ps = append(ps, metricsPeriod{
				Key: label + "-01-01", Label: label, Name: label, Tick: label, Year: y,
				Start: time.Date(y, time.January, 1, 0, 0, 0, 0, time.UTC),
				End:   time.Date(y+1, time.January, 1, 0, 0, 0, 0, time.UTC),
			})
		}
		return ps
	}
	for m := time.January; m <= time.December; m++ {
		start := time.Date(first, m, 1, 0, 0, 0, 0, time.UTC)
		ps = append(ps, metricsPeriod{
			Key:   start.Format(time.DateOnly),
			Label: start.Format("2006-01"),
			Name:  start.Format("Jan 2006"),
			Tick:  start.Format("Jan"),
			Year:  first,
			Start: start,
			End:   start.AddDate(0, 1, 0),
		})
	}
	return ps
}

// dateSpan is a span of days: Start is the first, End the day after the last.
// A zero span is unknown.
type dateSpan struct{ Start, End time.Time }

// computeMetrics derives each period's figures and their total. get returns
// the raw hledger amount of a named query for a period's key. txns spans the
// journal's transactions: daily averages count only the days in it, so a
// year still in progress, a journal not yet imported up to today, or a first
// year whose records start in June doesn't look like a frugal one.
func computeMetrics(opts metricsOptions, commodity string, periods []metricsPeriod, txns dateSpan,
	get func(name, key string) float64,
) metricsReport {
	rep := metricsReport{
		Yearly:     opts.Year == 0,
		Commodity:  commodity,
		FireFactor: opts.FireFactor,
	}
	if len(periods) == 0 {
		return rep
	}
	firstP, lastP := periods[0], periods[len(periods)-1]
	rep.Span = strconv.Itoa(firstP.Year)
	if lastP.Year != firstP.Year {
		rep.Span += "–" + strconv.Itoa(lastP.Year)
	}
	rep.Age = ageIn(opts, lastP.Year)

	if !txns.Start.IsZero() && (txns.Start.After(firstP.Start) || txns.End.Before(lastP.End)) {
		rep.DataSpan = txns.Start.Format(time.DateOnly) + " to " +
			txns.End.AddDate(0, 0, -1).Format(time.DateOnly)
	}

	var totalExp, totalInc, totalDeductions, totalDays float64
	for _, p := range periods {
		days := coveredDays(p, txns)
		exp := get("expenses", p.Key)
		inc := -get("revenue", p.Key) // revenue is negative in hledger
		deductions := get("deductions", p.Key)

		totalExp += exp
		totalInc += inc
		totalDeductions += deductions
		totalDays += days

		row := rowMetrics(p.Label, exp, inc, deductions,
			get("assets", p.Key), get("liabilities", p.Key), get("cash", p.Key), days,
			opts.FireFactor, ageIn(opts, p.Year))
		row.Name, row.Tick = p.Name, p.Tick
		rep.Rows = append(rep.Rows, row)
	}

	// The total uses averages over all periods, and the last closing balances.
	label := "Year"
	if rep.Yearly {
		label = "All years"
	}
	rep.Total = rowMetrics(label, totalExp, totalInc, totalDeductions,
		get("assets", lastP.Key), get("liabilities", lastP.Key), get("cash", lastP.Key), totalDays,
		opts.FireFactor, rep.Age)
	return rep
}

// coveredDays is the number of days of p within txns: all of them if txns
// is unknown, none if p has no transactions.
func coveredDays(p metricsPeriod, txns dateSpan) float64 {
	start, end := p.Start, p.End
	if !txns.Start.IsZero() {
		start, end = later(start, txns.Start), earlier(end, txns.End)
	}
	return max(math.Round(end.Sub(start).Hours()/24), 0)
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// ageIn returns the age in year, given the age in opts.AgeYear; 0 means no
// age (AAW/PAW are skipped).
func ageIn(opts metricsOptions, year int) int {
	if opts.Age <= 0 {
		return 0
	}
	return max(opts.Age-(cmp.Or(opts.AgeYear, year)-year), 0)
}

// rowMetrics computes one row from a period's flows (exp, inc, deductions,
// over days) and its closing balances (assets, liabilities, cash).
func rowMetrics(label string, exp, inc, deductions, assets, liabilities, cash, days float64,
	fireFactor, age int,
) periodMetrics {
	row := periodMetrics{Label: label, NetWorth: assets + liabilities}
	if days > 0 { // else there are no transactions in the period
		row.DailyExp, row.DailyInc = exp/days, inc/days
	}
	if takeHome := inc - deductions; takeHome != 0 {
		row.Savings = (takeHome - exp) / takeHome * 100
		row.HasSavings = true
	}
	if row.DailyExp > 0 {
		row.ShortRun = cash / row.DailyExp
		row.LongRun = assets / row.DailyExp
		row.Fire = row.DailyExp * 365 * float64(fireFactor)
		row.HasRunways = true
	}
	if age > 0 {
		annualInc := row.DailyInc * 365
		row.AAW = annualInc * float64(age) / 10 / 2
		row.PAW = annualInc * float64(age) / 10 * 2
	}
	return row
}

// parseTxnSpan reads the transactions' dates from `hledger stats` output
// ("Txns span : 2025-01-01 to 2027-01-01 (730 days)", the end being the day
// after the last transaction). It returns a zero span if there are none.
func parseTxnSpan(stats string) dateSpan {
	for line := range strings.Lines(stats) {
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != "Txns span" {
			continue
		}
		fields := strings.Fields(value) // "2025-01-01", "to", "2027-01-01", ...
		if len(fields) < 3 {
			break
		}
		start, err1 := time.Parse(time.DateOnly, fields[0])
		end, err2 := time.Parse(time.DateOnly, fields[2])
		if err1 == nil && err2 == nil && end.After(start) {
			return dateSpan{start, end}
		}
	}
	return dateSpan{}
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
// Amounts are summed per period (keyed by its start date) and commodity.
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
		if len(row) <= max(startIdx, commIdx, valueIdx) || row[startIdx] == "" {
			continue
		}
		v, err := parseTidyValue(row[valueIdx])
		if err != nil {
			return nil, err
		}
		period := row[startIdx]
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
	fmt.Fprintf(&b, "Financial Metrics: %s\n\n", rep.Span)

	header := fmt.Sprintf(
		"%-10s %13s %13s %14s %9s %10s %10s %14s",
		cases(
			rep.Yearly,
			"Year",
			"Month",
		),
		"Daily Exp",
		"Daily Inc",
		"Net Worth",
		"Savings%",
		"Short Run",
		"Long Run",
		"FIRE#",
	)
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

	row := func(label string, m periodMetrics) {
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
	for _, m := range rep.Rows {
		row(m.Label, m)
	}
	b.WriteString(sep + "\n")
	row(cases(rep.Yearly, "All Avg", "Year Avg"), rep.Total)

	b.WriteString("\nNotes:\n")
	for _, n := range metricsNotes(rep) {
		fmt.Fprintf(&b, "  %-14s %s\n", n.Term+":", n.Text)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

type metricsNote struct{ Term, Text string }

// cases returns yearly for a report with one row per year, else monthly.
func cases(isYearly bool, yearly, monthly string) string {
	if isYearly {
		return yearly
	}
	return monthly
}

func metricsNotes(rep metricsReport) []metricsNote {
	notes := []metricsNote{
		{"Daily Exp/Inc", "average for the " + cases(rep.Yearly, "year/all years", "month/year") +
			", excl. pay deductions, windfalls and capital gains"},
		{"Net Worth", "assets minus liabilities at end of period"},
		{"Savings%", "(take-home income - expenses) / take-home income"},
		{"Short Runway", "liquid cash / daily expense"},
		{"Long Runway", "total assets / daily expense"},
		{"FIRE#", fmt.Sprintf("%dx annual expenses (Financial Independence, Retire Early)", rep.FireFactor)},
	}
	if rep.Age > 0 {
		at := fmt.Sprintf("at age %d", rep.Age)
		if rep.Yearly {
			at = fmt.Sprintf("at your age each year (%d in %s)", rep.Age, rep.Rows[len(rep.Rows)-1].Label)
		}
		notes = append(notes, metricsNote{"AAW/PAW",
			"target net worth benchmarks (Average/Prodigious Accumulator of Wealth) " + at})
	}
	if rep.DataSpan != "" {
		notes = append(notes, metricsNote{"Data", "transactions run from " + rep.DataSpan +
			"; daily figures count only those days"})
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
