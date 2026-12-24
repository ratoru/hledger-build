package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ratoru/hledger-build/internal/config"
)

// ── Parsing hledger's tidy CSV ────────────────────────────────────────────────

func TestParseTidyValue(t *testing.T) {
	tests := []struct {
		input string
		want  float64
	}{
		{"100.00", 100},
		{"-50.25", -50.25},
		{"0", 0},
		{"", 0},
		{"1234,50", 1234.5}, // decimal-comma commodity
		{"-0,5", -0.5},
		{"5", 5},
	}
	for _, tc := range tests {
		got, err := parseTidyValue(tc.input)
		if err != nil {
			t.Errorf("parseTidyValue(%q) error: %v", tc.input, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseTidyValue(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}
	if _, err := parseTidyValue("$12"); err == nil {
		t.Error("parseTidyValue($12): want error for a non-bare amount")
	}
}

func TestParseTidyCSV(t *testing.T) {
	csv := `"account","period","start_date","end_date","commodity","value"
"assets","2026-01","2026-01-01","2026-01-31","$","1950.00"
"assets","2026-01","2026-01-01","2026-01-31","VTI","5"
"assets","2026-01","2026-01-01","2026-01-31","EUR","1234,50"
"assets:b","2026-01","2026-01-01","2026-01-31","$","50.00"
"assets","2026-02","2026-02-01","2026-02-28","$","2000.00"
`
	got, err := parseTidyCSV(csv)
	if err != nil {
		t.Fatalf("parseTidyCSV: %v", err)
	}
	checks := []struct {
		period, comm string
		want         float64
	}{
		{"2026-01-01", "$", 2000}, // summed across accounts
		{"2026-01-01", "VTI", 5},
		{"2026-01-01", "EUR", 1234.5},
		{"2026-02-01", "$", 2000},
	}
	for _, c := range checks {
		if v := got[c.period][c.comm]; v != c.want {
			t.Errorf("%s %s = %v, want %v", c.period, c.comm, v, c.want)
		}
	}

	if empty, err := parseTidyCSV(""); err != nil || len(empty) != 0 {
		t.Errorf("empty input = %v, %v; want empty map", empty, err)
	}
	if _, err := parseTidyCSV(`"account","2026-01"` + "\n" + `"assets","$5"`); err == nil {
		t.Error("want an error for non-tidy CSV")
	}
}

// ── Choosing the report commodity ─────────────────────────────────────────────

func TestChooseCommodity(t *testing.T) {
	results := map[string]tidyAmounts{
		"expenses": {"2026-01": {"$": 300, "EUR": 20}},
		"revenue":  {"2026-01": {"$": -3000}},
		"assets":   {"2026-01": {"$": 5000, "VTI": 3}},
	}

	got, ignored := chooseCommodity("", results)
	if got != "$" {
		t.Errorf("chosen = %q, want $ (largest income/expense flows)", got)
	}
	if !slices.Equal(ignored, []string{"EUR", "VTI"}) {
		t.Errorf("ignored = %v, want [EUR VTI]", ignored)
	}

	got, ignored = chooseCommodity("EUR", results)
	if got != "EUR" || !slices.Equal(ignored, []string{"$", "VTI"}) {
		t.Errorf("with currency: chosen %q ignored %v", got, ignored)
	}
}

// ── Computing the metrics ─────────────────────────────────────────────────────

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestComputeMetrics(t *testing.T) {
	// January 2026 only: $3,100 spent, $4,000 gross pay, $400 tax deducted,
	// $10,000 assets ($1,000 of it cash), $2,000 owed.
	data := map[string]map[string]float64{
		"expenses":    {"2026-01-01": 3100},
		"revenue":     {"2026-01-01": -4000},
		"deductions":  {"2026-01-01": 400},
		"assets":      {"2026-01-01": 10000},
		"liabilities": {"2026-01-01": -2000},
		"cash":        {"2026-01-01": 1000},
	}
	get := func(name, key string) float64 {
		if key == "2026-01-01" {
			return data[name][key]
		}
		// Later months: no flows, balances carried forward.
		switch name {
		case "assets", "liabilities", "cash":
			return data[name]["2026-01-01"]
		}
		return 0
	}
	opts := metricsOptions{Year: 2026, FireFactor: 25, Age: 30, AgeYear: 2026}
	rep := computeMetrics(opts, "$", metricsPeriods(false, 2026, 2026), dateSpan{}, get)

	if len(rep.Rows) != 12 || rep.Yearly || rep.Span != "2026" {
		t.Fatalf("got %d rows (yearly %v, span %q), want the 12 months of 2026", len(rep.Rows), rep.Yearly, rep.Span)
	}
	jan := rep.Rows[0]
	if jan.Label != "2026-01" || jan.Name != "Jan 2026" || jan.Tick != "Jan" {
		t.Errorf("jan labels = %q %q %q", jan.Label, jan.Name, jan.Tick)
	}
	if !approx(jan.DailyExp, 100) || !approx(jan.DailyInc, 4000.0/31) {
		t.Errorf("jan daily exp/inc = %v/%v, want 100/%v", jan.DailyExp, jan.DailyInc, 4000.0/31)
	}
	if !approx(jan.NetWorth, 8000) {
		t.Errorf("jan net worth = %v, want 8000", jan.NetWorth)
	}
	// Take-home = 4000 - 400 = 3600; saved 500 of it.
	if !jan.HasSavings || !approx(jan.Savings, 500.0/3600*100) {
		t.Errorf("jan savings = %v (%v), want %v", jan.Savings, jan.HasSavings, 500.0/3600*100)
	}
	if !jan.HasSpending || !approx(jan.ShortRun, 10) || !approx(jan.LongRun, 100) {
		t.Errorf("jan runways = %v/%v, want 10/100", jan.ShortRun, jan.LongRun)
	}
	if !approx(jan.Fire, 100*365*25) {
		t.Errorf("jan FIRE = %v", jan.Fire)
	}

	feb := rep.Rows[1]
	if feb.HasSavings || feb.HasSpending {
		t.Errorf("feb has no income or spending, want no savings/runway: %+v", feb)
	}

	year := rep.Total
	if !approx(year.DailyExp, 3100.0/365) {
		t.Errorf("year daily exp = %v", year.DailyExp)
	}
	if !approx(year.NetWorth, 8000) {
		t.Errorf("year net worth = %v, want 8000", year.NetWorth)
	}
	// Long runway uses assets (not net worth), as documented.
	if !approx(year.LongRun, 10000/(3100.0/365)) {
		t.Errorf("year long runway = %v", year.LongRun)
	}
	// Expected net worth: age 30 × $4,000 a year ÷ 10 = $12,000.
	if !year.HasWealth || !approx(year.Expected, 12000) || !approx(year.WealthRatio, 8000.0/12000) {
		t.Errorf(
			"year expected net worth = %v, ratio %v; want 12000, %v",
			year.Expected,
			year.WealthRatio,
			8000.0/12000,
		)
	}
}

// ── Formatting ────────────────────────────────────────────────────────────────

func TestFormatMoney(t *testing.T) {
	tests := []struct {
		v        float64
		comm     string
		decimals int
		want     string
	}{
		{1234.5, "$", 2, "$1,234.50"},
		{-1234567.891, "$", 2, "-$1,234,567.89"},
		{999, "€", 0, "€999"},
		{1234.5, "USD", 2, "1,234.50 USD"},
		{-0.001, "$", 2, "$0.00"},
		{12, "", 2, "12.00"},
	}
	for _, tc := range tests {
		if got := formatMoney(tc.v, tc.comm, tc.decimals); got != tc.want {
			t.Errorf("formatMoney(%v, %q, %d) = %q, want %q", tc.v, tc.comm, tc.decimals, got, tc.want)
		}
	}
}

func TestNiceStep(t *testing.T) {
	tests := []struct{ raw, want float64 }{
		{0.7, 1}, {1.5, 2}, {2.2, 2.5}, {3, 5}, {7, 10}, {1900, 2000}, {0, 1},
	}
	for _, tc := range tests {
		if got := niceStep(tc.raw); got != tc.want {
			t.Errorf("niceStep(%v) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestNewScaleIncludesZero(t *testing.T) {
	s := newScale([]float64{7400, 7600}, true, compactNumber)
	if s.lo != 0 || s.hi < 7600 {
		t.Errorf("scale = [%v, %v], want [0, >=7600]", s.lo, s.hi)
	}
	s = newScale([]float64{-30, 80}, true, compactNumber)
	if s.lo > -30 || s.hi < 80 || !slices.Contains(s.ticks, 0) {
		t.Errorf("scale = [%v, %v] ticks %v, want to span -30..80 with a 0 tick", s.lo, s.hi, s.ticks)
	}
}

// TestNewScaleFitsData verifies that a scale without zero fits the values,
// so a line's change shows, and that a single value still gets a range.
func TestNewScaleFitsData(t *testing.T) {
	s := newScale([]float64{7516, 7681}, false, compactNumber)
	if s.lo != 7500 || s.hi != 7700 || len(s.ticks) != 5 {
		t.Errorf("scale = [%v, %v] ticks %v, want [7500, 7700] in 5 ticks", s.lo, s.hi, s.ticks)
	}
	s = newScale([]float64{7681}, false, compactNumber)
	if s.lo >= 7681 || s.hi <= 7681 {
		t.Errorf("scale = [%v, %v], want it around 7681", s.lo, s.hi)
	}
	c := baseChart("", "", s)
	if c.BaselineY != plotBottom {
		t.Errorf("baseline at %v, want the plot's bottom (%v): zero is below the axis", c.BaselineY, plotBottom)
	}
}

func TestFormatRunway(t *testing.T) {
	tests := []struct {
		days float64
		want string
	}{
		{1, "1 day"}, {45.4, "45 days"}, {-12, "-12 days"},
		{310, "10 months"}, {1008, "2.8 years"}, {38716, "106 years"},
	}
	for _, tc := range tests {
		if got := formatRunway(tc.days); got != tc.want {
			t.Errorf("formatRunway(%v) = %q, want %q", tc.days, got, tc.want)
		}
	}
}

func TestFormatChange(t *testing.T) {
	for v, want := range map[float64]string{3277.4: "+$3,277", -12: "-$12", 0.2: "$0"} {
		if got := formatChange(v, "$", 0); got != want {
			t.Errorf("formatChange(%v) = %q, want %q", v, got, want)
		}
	}
}

// TestComputeMetricsChangeAndUncategorized verifies the change in net worth,
// from the balances before the first period, and the share of expense
// amounts not yet categorized.
func TestComputeMetricsChangeAndUncategorized(t *testing.T) {
	get := func(name, key string) float64 {
		switch name {
		case "assets": // $1,000 at the end of 2025, then $100 more each month
			if m, _ := time.Parse(time.DateOnly, key); m.Year() == 2026 {
				return 1000 + 100*float64(m.Month())
			}
			return 1000
		case "expenses", "expense_charges":
			return 400
		case "unknown", "unknown_charges":
			return 100
		}
		return 0
	}
	rep := computeMetrics(metricsOptions{Year: 2026, FireFactor: 25}, "$",
		metricsPeriods(false, 2026, 2026), dateSpan{}, get)
	if jan := rep.Rows[0]; !approx(jan.NetWorth, 1100) || !approx(jan.Change, 100) {
		t.Errorf("jan net worth %v change %v, want 1100, 100", jan.NetWorth, jan.Change)
	}
	if !approx(rep.Total.Change, 1200) {
		t.Errorf("year change = %v, want 1200", rep.Total.Change)
	}
	if !rep.Total.HasUncategorized || !approx(rep.Total.Uncategorized, 25) {
		t.Errorf("uncategorized = %v, want 25%%", rep.Total.Uncategorized)
	}
}

// TestUncategorizedCountsRefunds verifies that refunds in unknown accounts
// count towards the uncategorized share, rather than cancelling out charges.
func TestUncategorizedCountsRefunds(t *testing.T) {
	tests := []struct {
		name                             string
		exp, expCharges, unk, unkCharges float64
		want                             float64
		defined                          bool
	}{
		// $200 of charges, and a $10 refund (of an earlier period's charge)
		// in an unknown account: $10 of $210 is uncategorized, not -$10 of $190.
		{"refund of an earlier charge", 190, 200, -10, 0, 10.0 / 210 * 100, true},
		// A $10 charge and its refund, both uncategorized: all of it, though
		// the spending nets to zero.
		{"charge and refund", 0, 10, 0, 10, 100, true},
		{"no refunds", 400, 400, 100, 100, 25, true},
		{"no expenses", 0, 0, 0, 0, 0, false},
	}
	for _, tc := range tests {
		a := periodAmounts{
			exp:            tc.exp,
			expCharges:     tc.expCharges,
			unknown:        tc.unk,
			unknownCharges: tc.unkCharges,
			days:           30,
		}
		m := rowMetrics("", a, 25, 0)
		if m.HasUncategorized != tc.defined || !approx(m.Uncategorized, tc.want) {
			t.Errorf("%s: uncategorized = %v (defined %v), want %v (%v)",
				tc.name, m.Uncategorized, m.HasUncategorized, tc.want, tc.defined)
		}
	}
}

// ── Rendering ─────────────────────────────────────────────────────────────────

func sampleReport() metricsReport {
	rep := computeMetrics(metricsOptions{Year: 2026, FireFactor: 25}, "$",
		metricsPeriods(false, 2026, 2026), dateSpan{}, sampleGet)
	rep.Ignored = []string{"<VTI>"}
	return rep
}

func sampleGet(name, _ string) float64 {
	switch name {
	case "expenses":
		return 900
	case "revenue":
		return -3000
	case "assets":
		return 5000
	case "cash":
		return 1000
	}
	return 0
}

func sampleYearlyReport() metricsReport {
	opts := metricsOptions{FireFactor: 25, Age: 40, AgeYear: 2026}
	return computeMetrics(opts, "$", metricsPeriods(true, 2024, 2026), dateSpan{}, sampleGet)
}

func TestRenderMetricsHTML(t *testing.T) {
	var buf bytes.Buffer
	links := metricsLinks{First: 2025, Last: 2026, Dashboard: true}
	if err := renderMetricsHTML(&buf, sampleReport(), links); err != nil {
		t.Fatalf("renderMetricsHTML: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"<title>Financial metrics 2026</title>",
		`<a href="metrics.html">All years</a>`,
		`<a href="2026.html">2026 dashboard</a>`,
		`<a href="2025-metrics.html">‹ 2025</a>`,
		"Amounts in $; balances at market value",
		`<svg viewBox="0 0 720 220"`,
		`class="line"`,
		`class="bar"`,
		"<title>Jan 2026 · Net worth $5,000.00 ($0.00)</title>",
		"<th>Uncategorized</th>",
		"&lt;VTI&gt;", // commodity names are escaped
		`href="index.html"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML missing %q", want)
		}
	}
	if strings.Contains(out, "<VTI>") {
		t.Error("commodity name was not escaped")
	}
	if strings.Contains(out, "2027") {
		t.Error("links to 2027, which has no page")
	}

	// Rendering is deterministic (no dates or map ordering in the output).
	var again bytes.Buffer
	_ = renderMetricsHTML(&again, sampleReport(), links)
	if again.String() != out {
		t.Error("two renders of the same report differ")
	}
}

func TestRenderMetricsText(t *testing.T) {
	var buf bytes.Buffer
	if err := renderMetricsText(&buf, sampleReport()); err != nil {
		t.Fatalf("renderMetricsText: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"Financial metrics 2026", "Jan 2026", "\nYear ", "$5,000.00", "Uncategorized", "Valuation:"} {
		if !strings.Contains(out, want) {
			t.Errorf("text output missing %q:\n%s", want, out)
		}
	}
}

// ── hledger version ───────────────────────────────────────────────────────────

func TestParseHledgerVersion(t *testing.T) {
	tests := []struct {
		line string
		want [3]int
	}{
		{"hledger 1.52.4, mac-aarch64", [3]int{1, 52, 4}},
		{"hledger 2.0, linux-x64", [3]int{2, 0, 0}},
		{"hledger 1.99.6-gc3a608c2b-20261101, mac-aarch64", [3]int{1, 99, 6}},
		{"hledger 2.1.3", [3]int{2, 1, 3}},
	}
	for _, tc := range tests {
		got, _, err := parseHledgerVersion(tc.line)
		if err != nil || got != tc.want {
			t.Errorf("parseHledgerVersion(%q) = %v, %v; want %v", tc.line, got, err, tc.want)
		}
	}
	if _, _, err := parseHledgerVersion("hledger"); err == nil {
		t.Error("want error for a line without a version")
	}
}

// TestSplitMarked: each command's output in a 'hledger run' is found by the
// marker before it, also when it is empty.
func TestSplitMarked(t *testing.T) {
	out := outputMarker + "a\n\"x\"\n\"y\"\n" + outputMarker + "empty\n" + outputMarker + "b\nz\n"
	got := splitMarked(out)
	for name, want := range map[string]string{"a": "\"x\"\n\"y\"", "empty": "", "b": "z\n"} {
		if text, ok := got[name]; !ok || text != want {
			t.Errorf("%s = %q, %v; want %q", name, text, ok, want)
		}
	}
}

func TestMinHledgerVersion(t *testing.T) {
	for _, tc := range []struct {
		v  [3]int
		ok bool
	}{
		{[3]int{1, 52, 4}, false},
		{[3]int{1, 99, 5}, false},
		{[3]int{1, 99, 6}, false},
		{[3]int{2, 0, 0}, false},
		{[3]int{2, 0, 1}, false},
		{[3]int{2, 0, 2}, true},
		{[3]int{2, 1, 0}, true},
	} {
		if got := slices.Compare(tc.v[:], minHledgerVersion[:]) >= 0; got != tc.ok {
			t.Errorf("%v accepted = %v, want %v", tc.v, got, tc.ok)
		}
	}
}

// TestBarPath checks both bar directions: rounded at the data end, square at
// the baseline.
func TestBarPath(t *testing.T) {
	up := barPath(10, 20, 50, 100)
	if want := "M10 100 V54 Q10 50 14 50 H26 Q30 50 30 54 V100 Z"; up != want {
		t.Errorf("up bar = %q, want %q", up, want)
	}
	down := barPath(10, 20, 150, 100)
	if want := "M10 100 V146 Q10 150 14 150 H26 Q30 150 30 146 V100 Z"; down != want {
		t.Errorf("down bar = %q, want %q", down, want)
	}
	if flat := barPath(10, 20, 100, 100); flat != "" {
		t.Errorf("zero-height bar = %q, want empty", flat)
	}
}

// ── Options from the config ───────────────────────────────────────────────────

// TestWithMetricsConfig verifies that options not given as flags come from
// [reports.metrics], so the command matches the built metrics report, and that
// flags still win.
func TestWithMetricsConfig(t *testing.T) {
	mc := config.MetricsReport{
		FireFactor: 30,
		Age:        40,
		Currency:   "USD",
		Accounts: config.MetricsAccounts{
			ExcludeExpenses: []string{"expenses:tax"},
			ExcludeRevenue:  []string{"revenue:gifts"},
			CashAssets:      "assets:bank",
		},
	}

	none := func(string) bool { return false }
	got := withMetricsConfig(metricsOptions{Year: 2026}, mc, none)
	want := metricsOptions{
		Year: 2026, FireFactor: 30, Age: 40, Currency: "USD",
		ExcludeExpenses: []string{"expenses:tax"},
		ExcludeRevenue:  []string{"revenue:gifts"},
		CashAssets:      "assets:bank",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("no flags: got %+v, want %+v", got, want)
	}

	flags := metricsOptions{
		Year: 2026, FireFactor: 20, Age: 0, Currency: "EUR",
		ExcludeExpenses: []string{}, ExcludeRevenue: []string{"type:G"}, CashAssets: "assets:cash",
	}
	all := func(string) bool { return true }
	if got := withMetricsConfig(flags, mc, all); !reflect.DeepEqual(got, flags) {
		t.Errorf("all flags: got %+v, want %+v", got, flags)
	}
}

// TestMetricsConfigDefaults verifies that with no config file the command
// uses the documented defaults.
func TestMetricsConfigDefaults(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	got := withMetricsConfig(metricsOptions{}, cfg.Reports.Metrics, func(string) bool { return false })
	want := metricsOptions{
		FireFactor:      25,
		ExcludeExpenses: []string{"expenses:taxes"},
		ExcludeRevenue:  []string{"revenue:gift", "type:G"},
		CashAssets:      "assets:cash",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// ── One row per year ──────────────────────────────────────────────────────────

func TestMetricsPeriodsYearly(t *testing.T) {
	ps := metricsPeriods(true, 2024, 2026)
	if len(ps) != 3 {
		t.Fatalf("got %d periods, want 3", len(ps))
	}
	p := ps[0]
	if p.Key != "2024-01-01" || p.Label != "2024" || p.Name != "2024" || p.Tick != "2024" || p.Year != 2024 {
		t.Errorf("first period = %+v", p)
	}
	if days := coveredDays(p, dateSpan{}); days != 366 {
		t.Errorf("2024 has %v days, want 366", days)
	}
}

// TestComputeMetricsYearly verifies yearly rows, the all-years total, and the
// age used for each year.
func TestComputeMetricsYearly(t *testing.T) {
	rep := sampleYearlyReport()
	if !rep.Yearly || rep.Span != "2024–2026" || len(rep.Rows) != 3 {
		t.Fatalf("yearly %v, span %q, %d rows", rep.Yearly, rep.Span, len(rep.Rows))
	}
	y24 := rep.Rows[0]
	if !approx(y24.DailyExp, 900.0/366) || !approx(y24.Savings, 70) {
		t.Errorf("2024: daily exp %v, savings %v; want %v, 70", y24.DailyExp, y24.Savings, 900.0/366)
	}
	// Age 40 in 2026, so 38 in 2024.
	if want := 3000.0 / 366 * 365 * 38 / 10; !approx(y24.Expected, want) {
		t.Errorf("2024 expected net worth = %v, want %v", y24.Expected, want)
	}
	tot := rep.Total
	if tot.Label != "All years" || !approx(tot.DailyExp, 2700.0/(366+365+365)) || !approx(tot.Savings, 70) {
		t.Errorf("total = %+v", tot)
	}
	if rep.Age != 40 {
		t.Errorf("report age = %d, want 40 (the last year's)", rep.Age)
	}
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// TestComputeMetricsTxnSpan verifies that daily figures count only the days
// with transactions, so a year in progress, or a first year whose records
// start mid-year, isn't diluted by the days without any.
func TestComputeMetricsTxnSpan(t *testing.T) {
	// Transactions from 2025-07-01 to 2026-03-09: 184 days in 2025, 68 in 2026.
	txns := dateSpan{day(2025, time.July, 1), day(2026, time.March, 10)}
	opts := metricsOptions{FireFactor: 25}
	rep := computeMetrics(opts, "$", metricsPeriods(true, 2024, 2026), txns, sampleGet)

	for i, want := range []float64{0, 900.0 / 184, 900.0 / 68} {
		if got := rep.Rows[i].DailyExp; !approx(got, want) {
			t.Errorf("%s daily exp = %v, want %v", rep.Rows[i].Label, got, want)
		}
	}
	if rep.Rows[0].HasSpending {
		t.Error("2024 has no transactions, want no runways")
	}
	// 2024 has no transactions, so it adds no days (sampleGet's flows for it
	// are left out too, but they'd be zero in a real journal).
	if got, want := rep.Total.DailyExp, 2700.0/(184+68); !approx(got, want) {
		t.Errorf("total daily exp = %v, want %v", got, want)
	}
	if rep.DataSpan != "2025-07-01 to 2026-03-09" {
		t.Errorf("DataSpan = %q", rep.DataSpan)
	}
	if notes := fmt.Sprint(
		metricsNotes(rep),
	); !strings.Contains(
		notes,
		"transactions run from 2025-07-01 to 2026-03-09",
	) {
		t.Errorf("notes don't mention the data span: %s", notes)
	}

	// Months: March counts 9 days; April, after the last transaction, none.
	monthly := computeMetrics(metricsOptions{Year: 2026, FireFactor: 25}, "$",
		metricsPeriods(false, 2026, 2026), txns, sampleGet)
	if got := monthly.Rows[2].DailyExp; !approx(got, 900.0/9) {
		t.Errorf("march daily exp = %v, want %v", got, 900.0/9)
	}
	if got := monthly.Rows[3].DailyExp; got != 0 {
		t.Errorf("april daily exp = %v, want 0", got)
	}

	// Transactions covering the whole report change nothing.
	full := computeMetrics(opts, "$", metricsPeriods(true, 2025, 2026),
		dateSpan{day(2024, time.March, 1), day(2027, time.January, 1)}, sampleGet)
	if full.DataSpan != "" || !approx(full.Rows[0].DailyExp, 900.0/365) {
		t.Errorf("DataSpan = %q, 2025 daily exp = %v; want none, %v", full.DataSpan, full.Rows[0].DailyExp, 900.0/365)
	}
}

func TestParseTxnSpan(t *testing.T) {
	stats := "Main file           : .../main.journal\n" +
		"Txns span           : 2025-01-01 to 2027-01-01 (730 days)\n" +
		"Last txn            : 2026-12-31 (18 days from now)\n"
	want := dateSpan{day(2025, time.January, 1), day(2027, time.January, 1)}
	if got := parseTxnSpan(stats); got != want {
		t.Errorf("parseTxnSpan = %v, want %v", got, want)
	}
	if got := parseTxnSpan("Txns : 0\n"); got != (dateSpan{}) {
		t.Errorf("parseTxnSpan with no transactions = %v, want zero", got)
	}
}

func TestParseYears(t *testing.T) {
	tests := []struct {
		in          string
		first, last int
		ok          bool
	}{
		{"2022-2026", 2022, 2026, true},
		{"2026", 2026, 2026, true},
		{"2026-2022", 0, 0, false},
		{"twenty", 0, 0, false},
		{"", 0, 0, false},
	}
	for _, tc := range tests {
		first, last, err := parseYears(tc.in)
		if (err == nil) != tc.ok || first != tc.first || last != tc.last {
			t.Errorf("parseYears(%q) = %d, %d, %v", tc.in, first, last, err)
		}
	}
}

func TestRenderMetricsYearly(t *testing.T) {
	var buf bytes.Buffer
	if err := renderMetricsHTML(&buf, sampleYearlyReport(), metricsLinks{First: 2025, Last: 2026}); err != nil {
		t.Fatalf("renderMetricsHTML: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"<title>Financial metrics 2024–2026</title>",
		"<h2>By year</h2>",
		"<th>Year</th>",
		"<title>2025 · Savings rate 70.0%</title>",
		"at the end of 2026",
		"<td>All years</td>",
		"at your age each year (40 in 2026)",
		"<th>Min AAW</th><th>Min PAW</th><th>Wealth ratio</th>",
		`<td><a href="2025-metrics.html">2025</a></td>`,
		"<td>2024</td>", // no page for 2024
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML missing %q", want)
		}
	}

	buf.Reset()
	if err := renderMetricsText(&buf, sampleYearlyReport()); err != nil {
		t.Fatalf("renderMetricsText: %v", err)
	}
	for _, want := range []string{"Financial metrics 2024–2026", "Year ", "\n2025 ", "All years", "Wealth ratio"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, buf.String())
		}
	}
}

// TestSavingsChartCutsOffOutliers verifies that a savings rate far below
// -100% (a year with almost no income) is cut off at -100%, so it doesn't
// flatten the other bars, and that its value is still shown.
func TestSavingsChartCutsOffOutliers(t *testing.T) {
	rates := []float64{-2580, 12, -4, 31.4}
	rep := metricsReport{Yearly: true}
	for i, r := range rates {
		y := strconv.Itoa(2023 + i)
		rep.Rows = append(rep.Rows, periodMetrics{Label: y, Name: y, Tick: y, Savings: r, HasSavings: true})
	}
	c := savingsChart(rep)

	if got := c.Ticks[0].Label; got != "-100%" {
		t.Errorf("lowest tick = %s, want -100%%", got)
	}
	if len(c.Bars) != 4 || len(c.Breaks) != 1 {
		t.Fatalf("got %d bars and %d break marks, want 4 and 1", len(c.Bars), len(c.Breaks))
	}
	if !strings.Contains(c.Subtitle, "cut off") {
		t.Errorf("subtitle %q doesn't say a bar is cut off", c.Subtitle)
	}
	if want := "2023 · Savings rate -2580.0%"; c.Slots[0].Tip != want {
		t.Errorf("tooltip = %q, want %q", c.Slots[0].Tip, want)
	}

	// Within ±100%, nothing is cut off.
	rep.Rows[0].Savings = -50
	if c := savingsChart(rep); len(c.Breaks) != 0 || strings.Contains(c.Subtitle, "cut off") {
		t.Errorf("breaks %v, subtitle %q: want none", c.Breaks, c.Subtitle)
	}
}

// TestRenderMetricsJSON verifies the JSON report: numbers rounded to cents,
// null for figures that aren't defined, and the wealth ratio only where it
// is meaningful (not for single months).
func TestRenderMetricsJSON(t *testing.T) {
	opts := metricsOptions{Year: 2026, FireFactor: 25, Age: 40, AgeYear: 2026}
	rep := computeMetrics(opts, "$", metricsPeriods(false, 2026, 2026), dateSpan{}, sampleGet)
	rep.Rows[1].HasSavings = false
	var buf bytes.Buffer
	if err := renderMetricsJSON(&buf, rep); err != nil {
		t.Fatalf("renderMetricsJSON: %v", err)
	}
	var got metricsJSON
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
	}
	if got.Unit != "month" || len(got.Rows) != 12 || got.Rows[0].Period != "2026-01" || got.Total.Period != "2026" {
		t.Fatalf("unit %q, %d rows, first %q, total %q", got.Unit, len(got.Rows), got.Rows[0].Period, got.Total.Period)
	}
	if got.Rows[0].DailySpending != 29.03 { // 900 / 31
		t.Errorf("jan daily spending = %v, want 29.03", got.Rows[0].DailySpending)
	}
	if got.Rows[1].SavingsRate != nil || !strings.Contains(buf.String(), `"savings_rate_pct": null`) {
		t.Errorf("feb savings rate = %v, want null", got.Rows[1].SavingsRate)
	}
	if got.Total.MinAAW == nil || *got.Total.MinAAW != round2(*got.Total.ExpectedNetWorth/2) {
		t.Errorf("total min AAW = %v, want half of %v", got.Total.MinAAW, got.Total.ExpectedNetWorth)
	}
	if got.Rows[0].WealthRatio != nil || got.Total.WealthRatio == nil {
		t.Errorf("wealth ratio: jan %v, total %v; want none for a month, one for the year",
			got.Rows[0].WealthRatio, got.Total.WealthRatio)
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
