package main

import (
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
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
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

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
	f.StringVar(&opts.Format, "format", "text", "output format: text, html or json")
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
		"liquid cash account for cash runway (default: accounts.cash_assets, assets:cash)")
	f.StringVar(
		&opts.Currency,
		"currency",
		"",
		"commodity to express everything in (default: currency; if unset, the main commodity, with spending and income at cost)",
	)
	f.IntVar(&opts.Age, "age", 0,
		"your age in the current year, for the wealth ratio (default: age; 0 = skip)")
	// For the build: the HTML pages link to each other, and these say which
	// pages exist. Passed explicitly, like every other setting, so that a
	// change rebuilds the pages.
	f.StringVar(&opts.LinkYears, "link-years", "",
		"HTML: the years with reports, FIRST-LAST, to link to (default: the project's years)")
	f.BoolVar(&opts.LinkDashboard, "link-dashboard", false,
		"HTML: link each year's dashboard, {year}.html (default: reports.year.enabled)")
	_ = f.MarkHidden("link-years")
	_ = f.MarkHidden("link-dashboard")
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
	LinkYears       string
	LinkDashboard   bool
}

// periodMetrics holds one row of the metrics report: a month or a year, or
// the total of all rows.
type periodMetrics struct {
	Label    string // "2026-01", "2026", or the total's label
	Name     string // "Jan 2026" or "2026" (rows only)
	Tick     string // chart axis label: "Jan" or "2026" (rows only)
	Year     int    // the year the row falls in (rows only)
	DailyExp float64
	DailyInc float64
	NetWorth float64
	Change   float64 // in net worth over the period

	Savings    float64 // percent
	HasSavings bool    // false when take-home income is zero

	ShortRun    float64 // days
	LongRun     float64 // days
	Fire        float64
	HasSpending bool // false when there was no spending: none of the three above

	Uncategorized    float64 // percent of expense amounts, charges and refunds alike, in unknown accounts
	HasUncategorized bool    // false when nothing went through expense accounts

	Expected    float64 // expected net worth: age × annual income ÷ 10; AAW from half of it, PAW from twice it
	WealthRatio float64 // net worth ÷ Expected
	HasWealth   bool    // false without an age or an income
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
	if !changed("link-dashboard") {
		opts.LinkDashboard = cfg.Reports.Year.Enabled
	}
	if opts.File == "" {
		opts.File = cfg.MainJournal
	}
	if !slices.Contains([]string{"text", "html", "json"}, opts.Format) {
		return fmt.Errorf("unknown format %q: must be text, html or json", opts.Format)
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
		"balance", interval,
		"-e", fmt.Sprintf("%d-01-01", last+1),
		"-O", "csv", "--layout=tidy", "-N", "--depth", "1",
	}
	// Balances start a period early: the one before the first is the opening
	// net worth, which the first period's change is measured from.
	flowBegin := []string{"-b", fmt.Sprintf("%d-01-01", first)}
	stockBegin := []string{"-b", openingStart(yearly, first).Format(time.DateOnly)}
	// Collapse everything into one commodity. Spending and income count at
	// what they cost (or, with a currency, valued on the day they happened);
	// balances count at market value at each month end, so investments are
	// worth what they would sell for. Without a market price, a commodity is
	// valued at its latest purchase or sale price (--infer-market-prices).
	flowValue, stockValue := "--cost", "--value=end"
	if opts.Currency != "" {
		flowValue, stockValue = "--value=then,"+opts.Currency, "--value=end,"+opts.Currency
	}
	flowArgs := slices.Concat(flowBegin, []string{flowValue})
	stockArgs := slices.Concat(stockBegin, []string{"--historical", stockValue, "--infer-market-prices"})

	queries := map[string][]string{
		"expenses":    slices.Concat([]string{"type:X"}, flowArgs, negate(opts.ExcludeExpenses)),
		"revenue":     slices.Concat([]string{"type:R"}, flowArgs, negate(opts.ExcludeRevenue)),
		"assets":      slices.Concat([]string{"type:A"}, stockArgs),
		"liabilities": slices.Concat([]string{"type:L"}, stockArgs),
		"cash":        slices.Concat([]string{opts.CashAssets}, stockArgs),
		// Spending not yet categorized. Its share counts charges and refunds
		// alike, so that a refund can't cancel out a charge (or, refunding
		// an earlier period's charge, make the share negative): the charges
		// alone, with the net amounts, give both.
		"unknown": slices.Concat([]string{"type:X", "acct:unknown"}, flowArgs, negate(opts.ExcludeExpenses)),
		"unknown_charges": slices.Concat(
			[]string{"type:X", "acct:unknown", "amt:>0"},
			flowArgs,
			negate(opts.ExcludeExpenses),
		),
		"expense_charges": slices.Concat([]string{"type:X", "amt:>0"}, flowArgs, negate(opts.ExcludeExpenses)),
	}
	// Pay deductions (eg income taxes): excluded from spending, but subtracted
	// from gross income to get take-home income.
	if excl := nonEmpty(opts.ExcludeExpenses); len(excl) > 0 {
		queries["deductions"] = slices.Concat([]string{"type:X"}, flowArgs, excl)
	}

	results, txns, err := runMetricsQueries(ctx, cfg.HledgerBinary, opts.File, baseArgs, queries)
	if err != nil {
		return err
	}

	commodity, ignored := chooseCommodity(opts.Currency, results)
	rep := computeMetrics(opts, commodity, metricsPeriods(yearly, first, last), txns,
		func(name, key string) float64 { return results[name][key][commodity] })
	rep.Ignored = ignored
	rep.Converted = opts.Currency != ""

	switch opts.Format {
	case "html":
		links, err := metricsLinksFor(opts, cfg)
		if err != nil {
			return err
		}
		return renderMetricsHTML(w, rep, links)
	case "json":
		return renderMetricsJSON(w, rep)
	}
	return renderMetricsText(w, rep)
}

// outputMarker starts a line, printed between the outputs of a 'hledger run',
// that names the query whose output follows.
const outputMarker = "@@hledger-build "

// runMetricsQueries runs every balance query, and stats for the transactions'
// dates, in a single 'hledger run', so that the journal is only read once.
func runMetricsQueries(
	ctx context.Context, hledger, file string, baseArgs []string, queries map[string][]string,
) (map[string]tidyAmounts, dateSpan, error) {
	const stats = "stats"
	args := []string{"-n", "-f", file, "run"}
	for _, name := range slices.Sorted(maps.Keys(queries)) {
		args = slices.Concat(args, []string{"--", "echo", outputMarker + name, "--"}, baseArgs, queries[name])
	}
	args = append(args, "--", "echo", outputMarker+stats, "--", stats)

	out, err := exec.CommandContext(ctx, hledger, args...).Output()
	if err != nil {
		return nil, dateSpan{}, fmt.Errorf("hledger %s: %w%s", strings.Join(args, " "), err, exitStderr(err))
	}
	outputs := splitMarked(string(out))
	results := make(map[string]tidyAmounts, len(queries))
	for name := range queries {
		text, ok := outputs[name]
		if !ok {
			return nil, dateSpan{}, fmt.Errorf("'hledger run' printed no output for %s", name)
		}
		if results[name], err = parseTidyCSV(text); err != nil {
			return nil, dateSpan{}, fmt.Errorf("parsing %s: %w", name, err)
		}
	}
	return results, parseTxnSpan(outputs[stats]), nil
}

// splitMarked splits the output of a 'hledger run' at its marker lines, into
// the text following each, by name.
func splitMarked(out string) map[string]string {
	outputs := map[string]string{}
	for part := range strings.SplitSeq("\n"+out, "\n"+outputMarker) {
		name, text, _ := strings.Cut(part, "\n")
		outputs[strings.TrimSpace(name)] = text
	}
	return outputs
}

// metricsLinksFor says which other report pages the HTML page can link to.
func metricsLinksFor(opts metricsOptions, cfg *config.Config) (metricsLinks, error) {
	links := metricsLinks{First: cfg.FirstYear, Last: cfg.CurrentYear, Dashboard: opts.LinkDashboard}
	if opts.LinkYears != "" {
		var err error
		if links.First, links.Last, err = parseYears(opts.LinkYears); err != nil {
			return links, fmt.Errorf("--link-years: %w", err)
		}
	}
	return links, nil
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

// openingStart is the start of the period before the report's first: its
// closing balances are the report's opening ones.
func openingStart(yearly bool, first int) time.Time {
	if yearly {
		return time.Date(first-1, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(first-1, time.December, 1, 0, 0, 0, 0, time.UTC)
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

	stock := func(key string) periodAmounts {
		return periodAmounts{assets: get("assets", key), liabilities: get("liabilities", key), cash: get("cash", key)}
	}
	opening := stock(openingStart(rep.Yearly, firstP.Year).Format(time.DateOnly)).netWorth()

	var total periodAmounts
	prev := opening
	for _, p := range periods {
		a := stock(p.Key)
		a.exp = get("expenses", p.Key)
		a.inc = -get("revenue", p.Key) // revenue is negative in hledger
		a.deductions = get("deductions", p.Key)
		a.unknown = get("unknown", p.Key)
		a.unknownCharges = get("unknown_charges", p.Key)
		a.expCharges = get("expense_charges", p.Key)
		a.days = coveredDays(p, txns)
		total = total.plusFlows(a)

		row := rowMetrics(p.Label, a, opts.FireFactor, ageIn(opts, p.Year))
		row.Name, row.Tick, row.Year = p.Name, p.Tick, p.Year
		row.Change, prev = row.NetWorth-prev, row.NetWorth
		rep.Rows = append(rep.Rows, row)
	}

	// The total uses averages over all periods, and the last closing balances.
	label := "Year"
	if rep.Yearly {
		label = "All years"
	}
	last := stock(lastP.Key)
	total.assets, total.liabilities, total.cash = last.assets, last.liabilities, last.cash
	rep.Total = rowMetrics(label, total, opts.FireFactor, rep.Age)
	rep.Total.Change = rep.Total.NetWorth - opening
	return rep
}

// periodAmounts are a period's raw figures: its flows, the days they cover,
// and its closing balances.
type periodAmounts struct {
	exp, inc, deductions, unknown float64
	expCharges, unknownCharges    float64 // exp and unknown without refunds
	days                          float64
	assets, liabilities, cash     float64
}

// plusFlows returns a with b's flows and days added.
func (a periodAmounts) plusFlows(b periodAmounts) periodAmounts {
	a.exp += b.exp
	a.inc += b.inc
	a.deductions += b.deductions
	a.unknown += b.unknown
	a.expCharges += b.expCharges
	a.unknownCharges += b.unknownCharges
	a.days += b.days
	return a
}

func (a periodAmounts) netWorth() float64 { return a.assets + a.liabilities }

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
// age (no wealth ratio).
func ageIn(opts metricsOptions, year int) int {
	if opts.Age <= 0 {
		return 0
	}
	return max(opts.Age-(cmp.Or(opts.AgeYear, year)-year), 0)
}

// rowMetrics computes one row from a period's amounts.
func rowMetrics(label string, a periodAmounts, fireFactor, age int) periodMetrics {
	row := periodMetrics{Label: label, NetWorth: a.netWorth()}
	if a.days > 0 { // else there are no transactions in the period
		row.DailyExp, row.DailyInc = a.exp/a.days, a.inc/a.days
	}
	if takeHome := a.inc - a.deductions; takeHome != 0 {
		row.Savings = (takeHome - a.exp) / takeHome * 100
		row.HasSavings = true
	}
	if row.DailyExp > 0 {
		row.ShortRun = a.cash / row.DailyExp
		row.LongRun = a.assets / row.DailyExp
		row.Fire = row.DailyExp * 365 * float64(fireFactor)
		row.HasSpending = true
	}
	// Gross amounts: charges plus refunds (net minus charges), made positive.
	if expGross := 2*a.expCharges - a.exp; expGross > 0 {
		row.Uncategorized = (2*a.unknownCharges - a.unknown) / expGross * 100
		row.HasUncategorized = true
	}
	// The Millionaire Next Door's benchmark: expected net worth is age times
	// annual income over ten. Under half of it makes an under accumulator of
	// wealth, from twice it a prodigious one (PAW).
	if age > 0 && row.DailyInc > 0 {
		row.Expected = row.DailyInc * 365 * float64(age) / 10
		row.WealthRatio = row.NetWorth / row.Expected
		row.HasWealth = true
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

// formatChange renders a change in money with its sign, eg "+$1,234".
func formatChange(v float64, commodity string, decimals int) string {
	s := formatMoney(v, commodity, decimals)
	if v > 0 && s != formatMoney(0, commodity, decimals) {
		return "+" + s
	}
	return s
}

// formatRunway renders a number of days in the unit that reads best: days,
// months, or years.
func formatRunway(days float64) string {
	unit := func(n float64, decimals int, name string) string {
		s := groupDigits(math.Abs(n), decimals)
		if n < 0 {
			s = "-" + s
		}
		if s != "1" {
			name += "s"
		}
		return s + " " + name
	}
	switch a := math.Abs(days); {
	case a < 90:
		return unit(math.Round(days), 0, "day")
	case a < 730:
		return unit(math.Round(days/30.44), 0, "month")
	case a < 3652.5:
		return unit(days/365.25, 1, "year")
	default:
		return unit(math.Round(days/365.25), 0, "year")
	}
}

func formatPercent(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) + "%" }

func formatRatio(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) + "×" }

// ── Table columns ──────────────────────────────────────────────────────────────

// The metrics' names: the same in the table, the tiles and the notes.
const (
	mDailySpending = "Daily spending"
	mDailyIncome   = "Daily income"
	mNetWorth      = "Net worth"
	mSavingsRate   = "Savings rate"
	mUncategorized = "Uncategorized"
	mCashRunway    = "Cash runway"
	mAssetRunway   = "Asset runway"
	mFireNumber    = "FIRE number"
	mMinAAW        = "Min AAW"
	mMinPAW        = "Min PAW"
	mWealthRatio   = "Wealth ratio"
)

// metricsColumn is a column of the metrics table, after the period: the same
// in the text and HTML reports.
type metricsColumn struct {
	Name string
	Cell func(m periodMetrics) string
}

func metricsColumns(rep metricsReport) []metricsColumn {
	money := func(v float64) string { return formatMoney(v, rep.Commodity, 2) }
	cols := []metricsColumn{
		{mDailySpending, func(m periodMetrics) string { return money(m.DailyExp) }},
		{mDailyIncome, func(m periodMetrics) string { return money(m.DailyInc) }},
		{mNetWorth, func(m periodMetrics) string { return money(m.NetWorth) }},
		{mSavingsRate, func(m periodMetrics) string { return dash(m.HasSavings, formatPercent(m.Savings)) }},
		{mUncategorized, func(m periodMetrics) string {
			return dash(m.HasUncategorized, formatPercent(m.Uncategorized))
		}},
		{mCashRunway, func(m periodMetrics) string { return dash(m.HasSpending, formatRunway(m.ShortRun)) }},
		{mAssetRunway, func(m periodMetrics) string { return dash(m.HasSpending, formatRunway(m.LongRun)) }},
		{mFireNumber, func(m periodMetrics) string { return dash(m.HasSpending, money(m.Fire)) }},
	}
	// A month's income, annualized, swings too much for the wealth benchmark:
	// it shows per year, and in the total.
	if rep.Yearly && rep.Age > 0 {
		cols = append(cols,
			metricsColumn{mMinAAW, func(m periodMetrics) string { return dash(m.HasWealth, money(m.Expected/2)) }},
			metricsColumn{mMinPAW, func(m periodMetrics) string { return dash(m.HasWealth, money(m.Expected*2)) }},
			metricsColumn{mWealthRatio, func(m periodMetrics) string {
				return dash(m.HasWealth, formatRatio(m.WealthRatio))
			}},
		)
	}
	return cols
}

func periodHeader(rep metricsReport) string { return cases(rep.Yearly, "Year", "Month") }

// ── Text output ────────────────────────────────────────────────────────────────

func renderMetricsText(w io.Writer, rep metricsReport) error {
	cols := metricsColumns(rep)
	line := func(period string, m periodMetrics) []string {
		cells := []string{period}
		for _, c := range cols {
			cells = append(cells, c.Cell(m))
		}
		return cells
	}
	header := []string{periodHeader(rep)}
	for _, c := range cols {
		header = append(header, c.Name)
	}
	body := make([][]string, 0, len(rep.Rows))
	for _, m := range rep.Rows {
		body = append(body, line(m.Name, m))
	}
	total := line(rep.Total.Label, rep.Total)

	widths := make([]int, len(header))
	for _, cells := range slices.Concat([][]string{header, total}, body) {
		for i, c := range cells {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	var b strings.Builder
	write := func(cells []string) {
		for i, c := range cells {
			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c))
			if i == 0 {
				b.WriteString(c + pad) // the period, left-aligned
			} else {
				b.WriteString("  " + pad + c)
			}
		}
		b.WriteByte('\n')
	}
	sep := make([]string, len(widths))
	for i, n := range widths {
		sep[i] = strings.Repeat("-", n)
	}

	fmt.Fprintf(&b, "Financial metrics %s\n\n", rep.Span)
	write(header)
	write(sep)
	for _, cells := range body {
		write(cells)
	}
	write(sep)
	write(total)

	notes := metricsNotes(rep)
	termWidth := 0
	for _, n := range notes {
		termWidth = max(termWidth, utf8.RuneCountInString(n.Term))
	}
	b.WriteString("\nNotes:\n")
	for _, n := range notes {
		fmt.Fprintf(&b, "  %-*s  %s\n", termWidth+1, n.Term+":", n.Text)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// ── JSON output ────────────────────────────────────────────────────────────────

// metricsJSON is the report for programs (and AI agents). Money is in the
// report's commodity; null marks a figure that isn't defined, eg a savings
// rate without income.
type metricsJSON struct {
	Span       string           `json:"span"`
	Unit       string           `json:"unit"` // what a row is: "month" or "year"
	Commodity  string           `json:"commodity"`
	Ignored    []string         `json:"ignored_commodities,omitempty"`
	FireFactor int              `json:"fire_factor"`
	Age        int              `json:"age,omitempty"`
	Rows       []metricsJSONRow `json:"rows"`
	Total      metricsJSONRow   `json:"total"`
	Notes      []metricsNote    `json:"notes"`
}

type metricsJSONRow struct {
	Period           string   `json:"period"`
	DailySpending    float64  `json:"daily_spending"`
	DailyIncome      float64  `json:"daily_income"`
	NetWorth         float64  `json:"net_worth"`
	NetWorthChange   float64  `json:"net_worth_change"`
	SavingsRate      *float64 `json:"savings_rate_pct"`
	Uncategorized    *float64 `json:"uncategorized_pct"`
	CashRunwayDays   *float64 `json:"cash_runway_days"`
	AssetRunwayDays  *float64 `json:"asset_runway_days"`
	FireNumber       *float64 `json:"fire_number"`
	ExpectedNetWorth *float64 `json:"expected_net_worth,omitempty"`
	MinAAW           *float64 `json:"min_aaw,omitempty"`
	MinPAW           *float64 `json:"min_paw,omitempty"`
	WealthRatio      *float64 `json:"wealth_ratio,omitempty"`
}

func renderMetricsJSON(w io.Writer, rep metricsReport) error {
	opt := func(ok bool, v float64) *float64 {
		if !ok {
			return nil
		}
		v = math.Round(v*100) / 100
		return &v
	}
	row := func(period string, m periodMetrics, wealth bool) metricsJSONRow {
		return metricsJSONRow{
			Period:           period,
			DailySpending:    *opt(true, m.DailyExp),
			DailyIncome:      *opt(true, m.DailyInc),
			NetWorth:         *opt(true, m.NetWorth),
			NetWorthChange:   *opt(true, m.Change),
			SavingsRate:      opt(m.HasSavings, m.Savings),
			Uncategorized:    opt(m.HasUncategorized, m.Uncategorized),
			CashRunwayDays:   opt(m.HasSpending, m.ShortRun),
			AssetRunwayDays:  opt(m.HasSpending, m.LongRun),
			FireNumber:       opt(m.HasSpending, m.Fire),
			ExpectedNetWorth: opt(wealth && m.HasWealth, m.Expected),
			MinAAW:           opt(wealth && m.HasWealth, m.Expected/2),
			MinPAW:           opt(wealth && m.HasWealth, m.Expected*2),
			WealthRatio:      opt(wealth && m.HasWealth, m.WealthRatio),
		}
	}
	out := metricsJSON{
		Span:       rep.Span,
		Unit:       cases(rep.Yearly, "year", "month"),
		Commodity:  rep.Commodity,
		Ignored:    rep.Ignored,
		FireFactor: rep.FireFactor,
		Age:        rep.Age,
		Rows:       []metricsJSONRow{},
		Total:      row(rep.Span, rep.Total, true),
		Notes:      metricsNotes(rep),
	}
	for _, m := range rep.Rows {
		out.Rows = append(out.Rows, row(m.Label, m, rep.Yearly))
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

type metricsNote struct {
	Term string `json:"term"`
	Text string `json:"text"`
}

// cases returns yearly for a report with one row per year, else monthly.
func cases(isYearly bool, yearly, monthly string) string {
	if isYearly {
		return yearly
	}
	return monthly
}

// metricsNotes explains the figures. Each term is a column's name.
func metricsNotes(rep metricsReport) []metricsNote {
	per := cases(rep.Yearly, "year (or all years)", "month (or year)")
	notes := []metricsNote{
		{mDailySpending, "average per day over the " + per + ", excluding pay deductions such as income taxes"},
		{mDailyIncome, "average per day over the " + per + ", excluding windfalls and capital gains"},
		{mNetWorth, "assets minus liabilities at the end of the period"},
		{mSavingsRate, "(take-home income − spending) ÷ take-home income"},
		{mUncategorized, "share of the amounts through expense accounts, charges and refunds alike, " +
			"still in unknown accounts. They may be transfers or refunds rather than spending, " +
			"which would skew every figure here. Uncategorized income isn't counted"},
		{mCashRunway, "liquid cash ÷ daily spending: how long cash alone would last"},
		{mAssetRunway, "total assets ÷ daily spending"},
		{mFireNumber, fmt.Sprintf("%dx annual spending (Financial Independence, Retire Early)", rep.FireFactor)},
	}
	if rep.Age > 0 {
		at := fmt.Sprintf("at age %d", rep.Age)
		if rep.Yearly {
			at = fmt.Sprintf("at your age each year (%d in %s)", rep.Age, rep.Rows[len(rep.Rows)-1].Label)
		}
		notes = append(notes,
			metricsNote{mMinAAW + ", " + mMinPAW, "the net worth from which you're an Average or a Prodigious " +
				"Accumulator of Wealth (The Millionaire Next Door): half, or twice, the expected net worth, " +
				"which is age × annual income ÷ 10, " + at},
			metricsNote{mWealthRatio, "net worth ÷ expected net worth: from 0.5× an AAW, from 2× a PAW"})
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
