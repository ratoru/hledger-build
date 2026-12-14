package main

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"math"
	"strconv"
	"strings"
)

// The metrics page is static: inline SVG, no scripts. Hovering a month (or a
// year) shows its value (an SVG <title> on a hit area covering its whole
// column), and the table repeats every value, so nothing depends on hovering.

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

type svgSlot struct {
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
	Slots           []svgSlot
	BaselineY       float64
	Line, Area      string   // net worth chart
	Bars            []string // savings chart: one path per bar
	Breaks          []string // savings chart: a break mark across each bar cut off at the axis's end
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
	Span     string // "2026", or "2022–2026"
	Unit     string // "month" or "year": what a row is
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
	toRow := func(label string, m periodMetrics) metricsRow {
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
	end, avg := "at year end", "yearly average"
	if rep.Yearly {
		end, avg = "at the end of "+rep.Rows[len(rep.Rows)-1].Label, "average over all years"
	}
	page := metricsPage{
		Span:     rep.Span,
		Unit:     cases(rep.Yearly, "year", "month"),
		Subtitle: metricsSubtitle(rep),
		Tiles: []statTile{
			{"Net worth", formatMoney(t.NetWorth, rep.Commodity, 0), end},
			{
				"Savings rate",
				dash(t.HasSavings, formatPercent(t.Savings)),
				"of take-home income, " + cases(rep.Yearly, "all years", "whole year"),
			},
			{"Daily spending", money(t.DailyExp), avg},
			{"Cash runway", dash(t.HasRunways, formatDays(t.ShortRun)), "liquid cash " + end},
			{"FIRE number", dash(t.HasRunways, formatMoney(t.Fire, rep.Commodity, 0)),
				fmt.Sprintf("%dx annual spending", rep.FireFactor)},
		},
		Charts: []svgChart{
			netWorthChart(rep),
			savingsChart(rep),
		},
		ShowAge: rep.Age > 0,
		Total:   toRow(t.Label, t),
		Notes:   metricsNotes(rep),
	}
	for _, m := range rep.Rows {
		page.Rows = append(page.Rows, toRow(m.Name, m))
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

// slots lays out one column per row (a month or a year) across the plot.
func slots(rep metricsReport, tip func(m periodMetrics) string) []svgSlot {
	slot := (plotRight - plotLeft) / float64(max(len(rep.Rows), 1))
	out := make([]svgSlot, len(rep.Rows))
	for i, m := range rep.Rows {
		x0 := plotLeft + slot*float64(i)
		out[i] = svgSlot{
			X:     round1(x0 + slot/2),
			HitX:  round1(x0),
			HitW:  round1(slot),
			Label: m.Tick,
			Tip:   m.Name + " · " + tip(m),
		}
	}
	return out
}

func netWorthChart(rep metricsReport) svgChart {
	vals := make([]float64, len(rep.Rows))
	for i, m := range rep.Rows {
		vals[i] = m.NetWorth
	}
	scale := newScale(vals, compactNumber)
	c := baseChart(
		"Net worth",
		"Assets minus liabilities at the end of each "+cases(rep.Yearly, "year", "month"),
		scale,
	)
	c.Slots = slots(rep, func(m periodMetrics) string {
		return "Net worth " + formatMoney(m.NetWorth, rep.Commodity, 2)
	})

	var line, area strings.Builder
	for i, v := range vals {
		x, y := c.Slots[i].X, scale.y(v)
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
		fmt.Fprintf(&area, " L%s %s Z", f1(c.Slots[last].X), f1(c.BaselineY))
		x, y := c.Slots[last].X, scale.y(vals[last])
		c.EndDot = &svgLabel{X: x, Y: round1(y)}
		c.Label = &svgLabel{X: x, Y: round1(y - 10), Text: formatMoney(vals[last], rep.Commodity, 0)}
	}
	c.Line, c.Area = line.String(), area.String()
	return c
}

// savingsLimit bounds the savings rate axis. A period with little income can
// have a rate of -2,000% (spending 21 times its take-home income), which
// would flatten every other bar; such a bar is cut off at -100% instead, and
// its value stays in the tooltip and the table.
const savingsLimit = 100.0

func savingsChart(rep metricsReport) svgChart {
	clamp := func(v float64) float64 { return math.Max(-savingsLimit, math.Min(savingsLimit, v)) }
	var vals []float64
	cut := false
	for _, m := range rep.Rows {
		if m.HasSavings {
			vals = append(vals, clamp(m.Savings))
			cut = cut || clamp(m.Savings) != m.Savings
		}
	}
	scale := newScale(vals, func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) + "%" })
	subtitle := "Share of take-home income not spent, per " + cases(rep.Yearly, "year", "month")
	if cut {
		subtitle += ". Bars past ±100% are cut off; the table has their values"
	}
	c := baseChart("Savings rate", subtitle, scale)
	c.Slots = slots(rep, func(m periodMetrics) string {
		if !m.HasSavings {
			return "no take-home income"
		}
		return "Savings rate " + formatPercent(m.Savings)
	})

	if len(c.Slots) == 0 {
		return c
	}
	width := math.Min(barMaxWidth, c.Slots[0].HitW*0.6)
	lastIdx := -1
	for i, m := range rep.Rows {
		if !m.HasSavings {
			continue
		}
		lastIdx = i
		x, y := c.Slots[i].X-width/2, scale.y(clamp(m.Savings))
		if clamp(m.Savings) == m.Savings {
			c.Bars = append(c.Bars, barPath(x, width, y, c.BaselineY))
			continue
		}
		c.Bars = append(c.Bars, flatBarPath(x, width, y, c.BaselineY))
		c.Breaks = append(c.Breaks, breakMark(x, width, y, c.BaselineY))
	}
	if lastIdx >= 0 {
		m := rep.Rows[lastIdx]
		y := scale.y(clamp(m.Savings)) - 6 // above a positive bar's cap
		switch {
		case m.Savings < -savingsLimit:
			y = c.BaselineY - 6 // above the baseline: below the cut-off end is the axis
		case m.Savings < 0:
			y += 20 // below a negative bar's cap
		}
		c.Label = &svgLabel{X: c.Slots[lastIdx].X, Y: round1(y), Text: formatPercent(m.Savings)}
	}
	return c
}

// flatBarPath draws a bar from the baseline to y with a square end: the bar
// is cut off there and goes on past the axis.
func flatBarPath(x, w, y, baseline float64) string {
	return fmt.Sprintf("M%s %s V%s H%s V%s Z", f1(x), f1(baseline), f1(y), f1(x+w), f1(baseline))
}

// breakMark draws two slanted strokes across a cut-off bar, near its end at
// y, in the surface color: the usual sign of a broken axis.
func breakMark(x, w, y, baseline float64) string {
	d := 10.0 // from the end, towards the baseline
	if y < baseline {
		d = -d
	}
	var b strings.Builder
	for _, off := range []float64{-2.5, 2.5} {
		mid := y - d + off
		fmt.Fprintf(&b, "M%s %s L%s %s ", f1(x-1), f1(mid+3), f1(x+w+1), f1(mid-3))
	}
	return strings.TrimSpace(b.String())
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
