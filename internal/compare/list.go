package compare

import (
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"

	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// noise is the smallest change worth showing, as a share of the smaller total.
const noise = 0.01

func (d Diff) smallest() float64 { return noise * min(d.Before, d.After) }

// WriteList prints what changed: one sentence, the n biggest changes that chance can't
// explain, and the total they add up to.
func WriteList(w io.Writer, d Diff, n int) {
	fmt.Fprintf(w, "%s\n\n", d.Summary())
	unit, size := d.unit()
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	known := d.Margin > 0
	line := func(change, margin, before, after, what string) {
		if known {
			change += "\t" + margin
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t  %s\n", change, before, after, what)
	}
	row := func(e Energy, what string) {
		line(signed(e.Change()/size), fmt.Sprintf("%.2f", e.Margin/size), amount(e.Before/size), amount(e.After/size), what)
	}
	line("CHANGE", "±", "BEFORE", "AFTER", unit+", ESTIMATED")
	rest, listed, others := Energy{}, 0, 0
	for _, r := range d.Rows {
		if listed >= n || math.Abs(r.Change()) < d.smallest() || r.ByChance() {
			rest.add(r.Energy)
			others++
			continue
		}
		row(r.Energy, r.describe(d.Name))
		listed++
	}
	rest.judge(d.whole)
	if others == 1 {
		row(rest, "1 other function")
	} else if others > 1 {
		row(rest, fmt.Sprintf("%d other functions", others))
	}
	row(d.Energy, "total")
	tw.Flush()
	if known {
		fmt.Fprintln(w, "\nA change smaller than its ± can be chance, or a load that comes and goes, so those functions\nare counted with the others. A bigger one can still come from a different load. Record twice\nbefore you believe it.")
	}
	fmt.Fprintln(w, "\nA function's energy includes the library code it calls, not your other functions.")
}

// describe names the row for a reader: "search.rankNaive, called by web.(*Server).search",
// "runtime.gcBgMarkWorker (Go's garbage collector)".
func (r Row) describe(compared string) string {
	s := owner.Short(r.Function)
	if r.Kind != "" && !strings.HasPrefix(s, "[") { // "[kernel]" says it already
		s += " (" + r.Kind + ")"
	}
	if r.Caller != "" {
		s += ", called by " + owner.Short(r.Caller)
	}
	if r.Program != compared {
		s = r.Program + ": " + s
	}
	return s
}

// amount writes one energy; "-" is none at all.
func amount(v float64) string {
	if v == 0 {
		return "-"
	}
	return fmt.Sprintf("%.2f", v)
}

// signed writes a change with its sign, and "0.00" for one too small to show.
func signed(v float64) string {
	if math.Abs(v) < 0.005 {
		return "0.00"
	}
	return fmt.Sprintf("%+.2f", v)
}

// Summary says in one sentence how the whole changed.
func (d Diff) Summary() string {
	unit, size := d.unit()
	s := fmt.Sprintf("%s: %.2f %s before, %.2f %s after", d.Name, d.Before/size, unit, d.After/size, unit)
	change := d.Change() / d.Before
	switch {
	case d.Before == 0 || d.After == 0:
		return s + "."
	case math.Abs(change) < noise:
		return s + ". That is about the same."
	case change >= 1:
		return fmt.Sprintf("%s. That is %.1f times as much.", s, d.After/d.Before)
	case change > 0:
		return fmt.Sprintf("%s. That is %.0f%% more.", s, 100*change)
	case change <= -0.995: // not "100% less", because that would be nothing
		return fmt.Sprintf("%s. That is %.1f%% less.", s, math.Floor(-1000*change)/10)
	}
	return fmt.Sprintf("%s. That is %.0f%% less.", s, -100*change)
}

// unit is the unit to show energies in, and its size: the one in which the larger total
// is a number from 1 to 1000.
func (d Diff) unit() (name string, size float64) {
	name = "W"
	if d.PerRequest {
		name = "J per request"
	}
	size = 1
	for _, prefix := range []string{"", "m", "µ"} {
		if max(d.Before, d.After) >= size || prefix == "µ" {
			return prefix + name, size
		}
		size /= 1000
	}
	return name, 1 // not reached
}

// Warnings says what makes it unfair or misleading to compare the two runs.
func Warnings(before, after Run, opt Options) []string {
	var out []string
	b, a := before.Agent, after.Agent
	if strings.Contains(b.Source+a.Source, "mock") {
		out = append(out, "the energy source is mock (-mock-watts): the same watts at any load. These are not real joules, and code that did not change can look as if it did, unless both runs kept every CPU busy")
	}
	if b.Source != a.Source || b.Event != a.Event {
		out = append(out, fmt.Sprintf("the runs were sampled differently: %s and %s before, %s and %s after", b.Source, b.Event, a.Source, a.Event))
	}
	if math.Abs(b.IdleWatts-a.IdleWatts) > 0.1 {
		out = append(out, fmt.Sprintf("the idle baseline was %.2f W before and %.2f W after, so part of the change may be idle power", b.IdleWatts, a.IdleWatts))
	}
	if opt.RateBefore <= 0 || opt.RateAfter <= 0 {
		out = append(out, "this is energy per second. If the two runs did not serve the same load, add -rps BEFORE,AFTER (requests per second) to compare per request")
	}
	return out
}
