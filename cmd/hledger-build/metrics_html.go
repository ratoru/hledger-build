package main

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// The metrics page is static: inline SVG, no scripts. Hovering a month shows
// its value (an SVG <title> on a hit area covering the whole month column),
// and the table repeats every value, so nothing depends on hovering.

//go:embed metrics.html.tmpl
var metricsTemplateText string

// Chart geometry (SVG user units).
const (
	chartW      = 720.0
	chartH      = 220.0
	plotLeft    = 64.0
	plotRight   = chartW - 16
	plotTop     = 24.0
	plotBottom  = chartH - 28
	barMaxWidth = 24.0
	barRadius   = 4.0
)

type svgTick struct {
	Y     float64
	Label string
}

type svgMonth struct {
	X, HitX, HitW float64
	Label         string
	Tip           string
}

type svgLabel struct {
	X, Y float64
	Text string
}

type svgChart struct {
	Title, Subtitle string
	W, H            float64
	PlotLeft        float64
	PlotRight       float64
	PlotTop         float64
	PlotBottom      float64
	Ticks           []svgTick
	Months          []svgMonth
	BaselineY       float64
	Line, Area      string   // net worth chart
	Bars            []string // savings chart: one path per bar
	EndDot          *svgLabel
	Label           *svgLabel
}

type statTile struct{ Label, Value, Note string }

type metricsRow struct {
	Period                                string
	DailyExp, DailyInc, NetWorth, Savings string
	ShortRun, LongRun, Fire, AAW, PAW     string
}

type metricsPage struct {
	Year     int
	Subtitle string
	Tiles    []statTile
	Charts   []svgChart
	ShowAge  bool
	Rows     []metricsRow
	Total    metricsRow
	Notes    []metricsNote
}

func renderMetricsHTML(w io.Writer, rep metricsReport) error {
	money := func(v float64) string { return formatMoney(v, rep.Commodity, 2) }
	toRow := func(label string, m monthMetrics) metricsRow {
		return metricsRow{
			Period:   label,
			DailyExp: money(m.DailyExp),
			DailyInc: money(m.DailyInc),
			NetWorth: money(m.NetWorth),
			Savings:  dash(m.HasSavings, formatPercent(m.Savings)),
			ShortRun: dash(m.HasRunways, formatDays(m.ShortRun)),
			LongRun:  dash(m.HasRunways, formatDays(m.LongRun)),
			Fire:     dash(m.HasRunways, money(m.Fire)),
			AAW:      money(m.AAW),
			PAW:      money(m.PAW),
		}
	}

	t := rep.Total
	page := metricsPage{
		Year:     rep.Year,
		Subtitle: metricsSubtitle(rep),
		Tiles: []statTile{
			{"Net worth", formatMoney(t.NetWorth, rep.Commodity, 0), "at year end"},
			{"Savings rate", dash(t.HasSavings, formatPercent(t.Savings)), "of take-home income"},
			{"Daily spending", money(t.DailyExp), "yearly average"},
			{"Cash runway", dash(t.HasRunways, formatDays(t.ShortRun)), "liquid cash at year end"},
			{"FIRE number", dash(t.HasRunways, formatMoney(t.Fire, rep.Commodity, 0)),
				fmt.Sprintf("%dx annual spending", rep.FireFactor)},
		},
		Charts: []svgChart{
			netWorthChart(rep),
			savingsChart(rep),
		},
		ShowAge: rep.Age > 0,
		Total:   toRow("Year", t),
		Notes:   metricsNotes(rep),
	}
	for _, m := range rep.Months {
		page.Rows = append(page.Rows, toRow(monthLabel(m.Period), m))
	}
	tmpl, err := template.New("metrics").Parse(metricsTemplateText)
	if err != nil {
		return fmt.Errorf("parsing metrics template: %w", err)
	}
	return tmpl.Execute(w, page)
}

func metricsSubtitle(rep metricsReport) string {
	if rep.Commodity == "" {
		return "No data"
	}
	return "Amounts in " + rep.Commodity + "; balances at market value"
}

// monthLabel turns "2026-03" into "Mar 2026".
func monthLabel(period string) string {
	t, err := time.Parse("2006-01", period)
	if err != nil {
		return period
	}
	return t.Format("Jan 2006")
}

// monthSlots lays out the twelve month columns across the plot.
func monthSlots(rep metricsReport, tip func(m monthMetrics) string) []svgMonth {
	n := float64(len(rep.Months))
	slot := (plotRight - plotLeft) / n
	months := make([]svgMonth, len(rep.Months))
	for i, m := range rep.Months {
		x0 := plotLeft + slot*float64(i)
		months[i] = svgMonth{
			X:     round1(x0 + slot/2),
			HitX:  round1(x0),
			HitW:  round1(slot),
			Label: monthLabel(m.Period)[:3],
			Tip:   monthLabel(m.Period) + " · " + tip(m),
		}
	}
	return months
}

func netWorthChart(rep metricsReport) svgChart {
	vals := make([]float64, len(rep.Months))
	for i, m := range rep.Months {
		vals[i] = m.NetWorth
	}
	scale := newScale(vals, compactNumber)
	c := baseChart("Net worth", "Assets minus liabilities at each month end", scale)
	c.Months = monthSlots(rep, func(m monthMetrics) string {
		return "Net worth " + formatMoney(m.NetWorth, rep.Commodity, 2)
	})

	var line, area strings.Builder
	for i, v := range vals {
		x, y := c.Months[i].X, scale.y(v)
		if i == 0 {
			fmt.Fprintf(&line, "M%s %s", f1(x), f1(y))
			fmt.Fprintf(&area, "M%s %s L%s %s", f1(x), f1(c.BaselineY), f1(x), f1(y))
		} else {
			fmt.Fprintf(&line, " L%s %s", f1(x), f1(y))
			fmt.Fprintf(&area, " L%s %s", f1(x), f1(y))
		}
	}
	if len(vals) > 0 {
		last := len(vals) - 1
		fmt.Fprintf(&area, " L%s %s Z", f1(c.Months[last].X), f1(c.BaselineY))
		x, y := c.Months[last].X, scale.y(vals[last])
		c.EndDot = &svgLabel{X: x, Y: round1(y)}
		c.Label = &svgLabel{X: x, Y: round1(y - 10), Text: formatMoney(vals[last], rep.Commodity, 0)}
	}
	c.Line, c.Area = line.String(), area.String()
	return c
}

func savingsChart(rep metricsReport) svgChart {
	var vals []float64
	for _, m := range rep.Months {
		if m.HasSavings {
			vals = append(vals, m.Savings)
		}
	}
	scale := newScale(vals, func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) + "%" })
	c := baseChart("Savings rate", "Share of take-home income not spent, per month", scale)
	c.Months = monthSlots(rep, func(m monthMetrics) string {
		if !m.HasSavings {
			return "no take-home income"
		}
		return "Savings rate " + formatPercent(m.Savings)
	})

	width := math.Min(barMaxWidth, c.Months[0].HitW*0.6)
	lastIdx := -1
	for i, m := range rep.Months {
		if !m.HasSavings {
			continue
		}
		lastIdx = i
		c.Bars = append(c.Bars, barPath(c.Months[i].X-width/2, width, scale.y(m.Savings), c.BaselineY))
	}
	if lastIdx >= 0 {
		m := rep.Months[lastIdx]
		y := scale.y(m.Savings) - 6 // above a positive bar's cap
		if m.Savings < 0 {
			y += 20 // below a negative bar's cap
		}
		c.Label = &svgLabel{X: c.Months[lastIdx].X, Y: round1(y), Text: formatPercent(m.Savings)}
	}
	return c
}

func baseChart(title, subtitle string, s scale) svgChart {
	c := svgChart{
		Title: title, Subtitle: subtitle,
		W: chartW, H: chartH,
		PlotLeft: plotLeft, PlotRight: plotRight, PlotTop: plotTop, PlotBottom: plotBottom,
		BaselineY: round1(s.y(0)),
	}
	for _, v := range s.ticks {
		c.Ticks = append(c.Ticks, svgTick{Y: round1(s.y(v)), Label: s.format(v)})
	}
	return c
}

// barPath draws a bar from the baseline to y, with a rounded data end and a
// square end at the baseline.
func barPath(x, w, y, baseline float64) string {
	h := math.Abs(baseline - y)
	if h < 0.5 {
		return ""
	}
	r := math.Min(barRadius, math.Min(h, w/2))
	if y > baseline { // a negative bar grows down, so its corners curve the other way
		r = -r
	}
	return fmt.Sprintf("M%s %s V%s Q%s %s %s %s H%s Q%s %s %s %s V%s Z",
		f1(x), f1(baseline), f1(y+r), f1(x), f1(y), f1(x+math.Abs(r)), f1(y),
		f1(x+w-math.Abs(r)), f1(x+w), f1(y), f1(x+w), f1(y+r), f1(baseline))
}

// scale maps values to the plot's vertical range, always including zero.
type scale struct {
	lo, hi float64
	ticks  []float64
	format func(float64) string
}

func newScale(vals []float64, format func(float64) string) scale {
	lo, hi := 0.0, 0.0
	for _, v := range vals {
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	if lo == hi {
		hi = lo + 1
	}
	step := niceStep((hi - lo) / 4)
	lo = math.Floor(lo/step) * step
	hi = math.Ceil(hi/step) * step
	s := scale{lo: lo, hi: hi, format: format}
	for v := lo; v <= hi+step/2; v += step {
		s.ticks = append(s.ticks, math.Round(v/step)*step)
	}
	return s
}

func (s scale) y(v float64) float64 {
	return plotBottom - (v-s.lo)/(s.hi-s.lo)*(plotBottom-plotTop)
}

// niceStep rounds a raw tick step up to 1, 2, 2.5 or 5 times a power of ten.
func niceStep(raw float64) float64 {
	if raw <= 0 {
		return 1
	}
	pow := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if raw <= m*pow {
			return m * pow
		}
	}
	return 10 * pow
}

// compactNumber formats an axis value: full under 10,000, compact above.
func compactNumber(v float64) string {
	a := math.Abs(v)
	sign := ""
	if v < 0 {
		sign = "-"
	}
	trim := func(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }
	switch {
	case a >= 1e6:
		return sign + trim(math.Round(a/1e5)/10) + "M"
	case a >= 1e4:
		return sign + trim(math.Round(a/1e2)/10) + "K"
	default:
		return sign + groupDigits(a, 0)
	}
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func f1(v float64) string { return strconv.FormatFloat(round1(v), 'f', -1, 64) }
