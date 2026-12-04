package web

import (
	"fmt"
	"strconv"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/report"
)

// BarChart is a bar chart laid out in Go and drawn as inline SVG by the "barchart"
// template (no JavaScript). Coordinates are in SVG user units.
type BarChart struct {
	Title         string
	Width, Height float64
	Left, Bottom  float64 // plot area: x from Left, y from 10 down to Bottom
	Bars          []Bar
	Grid          []GridLine
	Threshold     *GridLine // e.g. the 75% shortage line
	Tilt          bool      // many bars: labels are drawn at 45° so they do not overlap
}

// Bar is one bar.
type Bar struct {
	X, Y, W, H float64
	LabelX     float64 // centre of the bar
	Label      string  // under the bar
	Value      string  // tooltip
	Low        bool    // drawn in the warning colour
}

// GridLine is a horizontal line with its label.
type GridLine struct {
	Y     float64
	Label string
}

const (
	chartW, chartH  = 720.0, 250.0
	tiltAbove       = 10 // more bars than this: tilt the labels
	plotLeft        = 44.0
	plotTop         = 10.0
	plotBottom      = 200.0
	plotRight       = chartW - 10
	barGap          = 0.25 // share of each slot left empty
	thresholdLabel  = "75%"
	percentGridStep = 25
)

// newChart lays out one bar per value on a 0..max scale.
func newChart(title string, labels []string, values []float64, max float64, tips []string, low func(float64) bool) BarChart {
	c := BarChart{Title: title, Width: chartW, Height: chartH, Left: plotLeft, Bottom: plotBottom}
	if len(values) == 0 || max <= 0 {
		return c
	}
	c.Tilt = len(values) > tiltAbove
	slot := (plotRight - plotLeft) / float64(len(values))
	for i, v := range values {
		h := (plotBottom - plotTop) * v / max
		c.Bars = append(c.Bars, Bar{
			X: plotLeft + float64(i)*slot + slot*barGap/2, W: slot * (1 - barGap), LabelX: plotLeft + (float64(i)+0.5)*slot,
			Y: plotBottom - h, H: h, Label: labels[i], Value: tips[i], Low: low != nil && low(v),
		})
	}
	return c
}

func (c *BarChart) yOf(v, max float64) float64 { return plotBottom - (plotBottom-plotTop)*v/max }

// percentGrid adds 0/25/50/75/100% lines and the shortage threshold.
func (c *BarChart) percentGrid() {
	for p := 0; p <= 100; p += percentGridStep {
		c.Grid = append(c.Grid, GridLine{Y: c.yOf(float64(p), 100), Label: strconv.Itoa(p) + "%"})
	}
	c.Threshold = &GridLine{Y: c.yOf(report.ShortageBelow, 100), Label: thresholdLabel}
}

// dailyChart: share of the class present on each class day.
func dailyChart(days []report.Day) BarChart {
	labels, values, tips := make([]string, len(days)), make([]float64, len(days)), make([]string, len(days))
	for i, d := range days {
		labels[i], values[i] = d.Date, d.Pct
		if t, err := time.Parse(time.DateOnly, d.Date); err == nil {
			labels[i] = t.Format("2/1")
		}
		tips[i] = fmt.Sprintf("%s: %d of %d present (%.1f%%)", d.Date, d.Present, d.Total, d.Pct)
	}
	c := newChart("Attendance by class day", labels, values, 100, tips, func(v float64) bool { return v < report.ShortageBelow })
	c.percentGrid()
	return c
}

// histogramChart: how many students fall in each attendance range.
func histogramChart(hist []int) BarChart {
	max := 0
	values, tips := make([]float64, len(hist)), make([]string, len(hist))
	for i, n := range hist {
		values[i] = float64(n)
		tips[i] = fmt.Sprintf("%s: %d", report.Buckets[i], n)
		if n > max {
			max = n
		}
	}
	scale := niceMax(max)
	c := newChart("Students by attendance range", report.Buckets, values, scale, tips, nil)
	for i := range c.Bars {
		c.Bars[i].Low = i < 4 // below 75%
	}
	for _, v := range []float64{0, scale / 2, scale} {
		c.Grid = append(c.Grid, GridLine{Y: c.yOf(v, scale), Label: strconv.Itoa(int(v))})
	}
	return c
}

// courseChart: average attendance of each course (college report).
func courseChart(rows []report.CourseRow) BarChart {
	labels, values, tips := make([]string, len(rows)), make([]float64, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		labels[i], values[i] = r.Code, r.AvgPct
		tips[i] = fmt.Sprintf("%s %s: %.1f%% average, %d in shortage", r.Code, r.Title, r.AvgPct, r.Shortage)
	}
	c := newChart("Average attendance by course", labels, values, 100, tips, func(v float64) bool { return v < report.ShortageBelow })
	c.percentGrid()
	return c
}

// niceMax rounds n up to 10, 20, 50, 100, 200, ... so axis labels are round.
func niceMax(n int) float64 {
	if n <= 0 {
		return 10
	}
	for m := 10; ; m *= 10 {
		for _, f := range []int{1, 2, 5} {
			if n <= m*f {
				return float64(m * f)
			}
		}
	}
}
