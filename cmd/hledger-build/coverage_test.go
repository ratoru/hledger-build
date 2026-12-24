package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func parseDay(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestDatesCoverage: gaps are found whatever the order of the dates, and a
// last date in the future isn't a negative age.
func TestDatesCoverage(t *testing.T) {
	var dates []time.Time
	for _, s := range []string{"2026-03-31", "2025-11-30", "2025-11-30", "2026-01-01"} {
		dates = append(dates, parseDay(t, s))
	}
	cov := datesCoverage(dates, parseDay(t, "2026-04-10"))
	if cov.First != "2025-11-30" || cov.Last != "2026-03-31" || *cov.DaysSince != 10 || cov.Transactions != 4 {
		t.Errorf("coverage = %+v", cov)
	}
	if want := []string{"2025-12", "2026-02"}; !slices.Equal(cov.EmptyMonths, want) {
		t.Errorf("EmptyMonths = %v, want %v", cov.EmptyMonths, want)
	}
	if g := cov.LongestGap; g == nil || *g != (dateGap{"2026-01-01", "2026-03-31", 89}) {
		t.Errorf("LongestGap = %+v", g)
	}

	if got := datesCoverage(dates, parseDay(t, "2026-01-15")); *got.DaysSince != 0 {
		t.Errorf("DaysSince = %d for a future date, want 0", *got.DaysSince)
	}
	if got := datesCoverage(nil, parseDay(t, "2026-01-15")); got.DaysSince != nil || got.LongestGap != nil {
		t.Errorf("no dates: %+v", got)
	}
}

func TestLatestPrices(t *testing.T) {
	const prices = "P 2026-01-31 VTI $300.00\nP 2025-01-31 VTI $200.00\nP 2026-12-31 VTI $400.00\n" +
		"P 2026-02-28 \"My Fund\" 2 EUR\n"
	got := latestPrices(prices, parseDay(t, "2026-06-01"))
	if len(got) != 2 || !got["VTI"].Equal(parseDay(t, "2026-01-31")) ||
		!got["My Fund"].Equal(parseDay(t, "2026-02-28")) {
		t.Errorf("latestPrices = %v", got)
	}
}

func TestBaseCurrency(t *testing.T) {
	for stats, want := range map[string]string{
		"Txns : 1\nBase currency       : $ (USD)\n": "$",
		"Base currency       : EUR\n":               "EUR",
		"Txns : 1\n":                                "",
	} {
		if got := baseCurrency(stats); got != want {
			t.Errorf("baseCurrency(%q) = %q, want %q", stats, got, want)
		}
	}
}

func TestCoverageText(t *testing.T) {
	old := 400
	var b strings.Builder
	err := writeCoverageText(&b, coverageReport{
		Today: "2026-06-01",
		Sources: []sourceCoverage{
			{
				Source:      "bank",
				EmptyMonths: []string{"2025-03", "2025-11", "2025-12", "2026-01"},
				EmptyFiles:  []string{"x.csv"},
			},
		},
		Prices:   []priceCoverage{{Commodity: "VTI", Latest: "2025-04-27", DaysOld: &old}, {Commodity: "GBP"}},
		Warnings: []string{"a.csv is not converted"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"bank: no transactions in 2025-03, 2025-11 to 2026-01", "x.csv: no transactions", "a.csv is not converted",
		"VTI        2025-04-27  400", "GBP        no price",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
}
