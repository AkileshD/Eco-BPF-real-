package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// runXray is `ecobpf xray`: when the requests for a page of a Go web server use their energy,
// before the answer or after it. It only reads the API, so it needs no root.
func runXray(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("xray", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address; it needs serve -xray")
	window := fl.Duration("window", api.DefaultWindow, "how far back to look")
	comm := fl.String("comm", "", "only the servers with this program name, such as caddy")
	n := fl.Int("n", 3, "the most pages to show, if several match")
	asJSON := fl.Bool("json", false, "print the API's JSON")
	if !parseFlags(fl, args, stderr, func() error {
		if *window <= 0 || *n < 1 {
			return errors.New("-window must be above 0, and -n at least 1")
		}
		return nil
	}) {
		return 2
	}
	c, ctx := api.NewClient(strings.TrimSuffix(*agent, "/")), context.Background()
	health, err := c.Health(ctx)
	if err != nil {
		return fail(stderr, "xray", err)
	}
	q := api.Query{Window: *window, Comm: *comm, N: *n}
	q.Method, q.Host, q.Path = splitPage(fl.Arg(0))
	r, err := c.Xray(ctx, q)
	if err != nil {
		return fail(stderr, "xray", err)
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return fail(stderr, "xray", err)
		}
		return 0
	}
	printXray(stdout, r, fl.Arg(0), health.Source)
	return 0
}

// splitPage reads a page as `ecobpf requests` prints it: "GET shop.example/search". The method
// and the host can be left out: "/search".
func splitPage(page string) (method, host, path string) {
	if before, after, ok := strings.Cut(page, " "); ok {
		method, page = before, strings.TrimSpace(after)
	}
	if i := strings.Index(page, "/"); i >= 0 {
		return method, page[:i], page[i:]
	}
	return method, page, ""
}

func printXray(w io.Writer, r api.XrayResponse, page, source string) {
	seconds := r.Window.To.Sub(r.Window.From).Seconds() // what there is, which can be less than asked for
	if seconds <= 0 {
		fmt.Fprintln(w, "The agent has nothing yet. Try again in a few seconds.")
		return
	}
	if len(r.Pages) == 0 {
		fmt.Fprintf(w, "No request for %s in the last %.0f s. 'ecobpf requests' lists the pages.\n", page, seconds)
		return
	}
	beside := false
	for _, x := range r.Pages {
		fmt.Fprintf(w, "%s on %s (pid %d, %s)\n", strings.TrimSpace(x.Method+" "+x.Host+x.Path), x.Comm, x.PID, x.Name)
		samples, whole := x.Before.Samples+x.After.Samples+x.Meanwhile.Samples, x.Before.EnergyJ+x.After.EnergyJ+x.Meanwhile.EnergyJ
		if samples == 0 {
			fmt.Fprintf(w, "%d requests in %.0f s, but no sample that says when. A longer -window can help. If the agent\nwarned that there is no X-ray of this program, nothing does.\n\n", x.Requests, seconds)
			continue
		}
		if whole == 0 {
			fmt.Fprintf(w, "%d samples, but no energy above idle in %.0f s: the idle baseline is too high (ecobpf calibrate).\n\n", samples, seconds)
			continue
		}
		fmt.Fprintf(w, "The average of %d requests in %.0f s, ESTIMATED from %d samples:\n", x.Requests, seconds, samples)
		each := 1000 / float64(x.Requests) // from the joules of all to the millijoules of one
		most := 0.0
		for _, s := range append(x.Before.Steps[:len(x.Before.Steps):len(x.Before.Steps)], x.After.Steps...) {
			most = max(most, s.RequestJ+s.BesideJ)
		}
		beside = printPhase(w, "BEFORE THE ANSWER", x.Before, each, most, whole/100) || beside
		beside = printPhase(w, "AFTER THE ANSWER", x.After, each, most, whole/100) || beside
		if x.Meanwhile.EnergyJ > 0 {
			printPhase(w, "BEFORE OR AFTER, WHILE OTHER REQUESTS RAN", x.Meanwhile, each, most, whole/100)
		}
		fmt.Fprintf(w, "\n  %s\n\n", lateWork(x))
	}
	if more := r.Count - len(r.Pages); more > 0 {
		fmt.Fprintf(w, "and %d more pages (-n %d)\n", more, r.Count)
	}
	if beside {
		fmt.Fprintln(w, "█ ran on the goroutine that answers the request, ░ on other goroutines of the server. ░ is for the")
		fmt.Fprintln(w, "page that runs the function that started it. If the names don't show that, or several pages run it,")
		fmt.Fprintln(w, "EcoBPF only knows which request was the last one: with many at once, it can be work for another one.")
	}
	if source == "mock" {
		fmt.Fprintln(w, "Note: the energy source is mock (-mock-watts). These are not real joules.")
	}
}

// lateWork says how much of a page's energy its own functions used after the answer, when nobody
// was waiting any more. Go's part, such as collecting garbage, is there with every page. What ran
// meanwhile can be before the answer or after it.
func lateWork(x api.Xray) string {
	var late float64
	var most api.XrayWork
	own := func(p api.XrayPhase) {
		for _, work := range p.Work {
			if work.Kind == "function" {
				late += work.EnergyJ
				if work.EnergyJ > most.EnergyJ {
					most = work
				}
			}
		}
	}
	whole := (x.Before.EnergyJ + x.After.EnergyJ + x.Meanwhile.EnergyJ) / 100
	own(x.After)
	least := late / whole
	own(x.Meanwhile)
	percent := fmt.Sprintf("%.0f%%", least)
	if late/whole-least >= 1 {
		percent = fmt.Sprintf("Between %.0f%% and %.0f%%", least, late/whole)
	}
	if late/whole < 1 {
		return "Hardly anything of its own runs after the answer."
	}
	return fmt.Sprintf("%s of all this is its own work after the answer: mostly %s.", percent, owner.Short(most.Name))
}

// printPhase prints one side of the answer: a bar for each step of time, then whose work it was.
// Work with less joules than small is one line together. It says whether some of all that ran on
// other goroutines.
func printPhase(w io.Writer, title string, p api.XrayPhase, each, most, small float64) (beside bool) {
	fmt.Fprintf(w, "\n  %s  %.2f ± %.2f mJ\n", title, each*p.EnergyJ, each*p.MarginJ)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	for _, s := range p.Steps {
		fmt.Fprintf(tw, "  %s\t%.2f\t  %s\n", stepLabel(s.FromMS, s.ToMS), each*(s.RequestJ+s.BesideJ), stepBar(s.RequestJ/most, s.BesideJ/most))
	}
	tw.Flush()
	tw = tabwriter.NewWriter(w, 0, 0, 1, ' ', tabwriter.AlignRight)
	rest, more := 0.0, 0
	for _, x := range p.Work {
		beside = beside || x.Kind != "request"
		if x.EnergyJ < small {
			rest, more = rest+x.EnergyJ, more+1
			continue
		}
		mark, name := "░", owner.Short(x.Name)
		if x.Kind == "request" {
			mark = "█"
		}
		if x.StartedBy != "" {
			name += ", started by " + owner.Short(x.StartedBy)
		}
		fmt.Fprintf(tw, "   %s\t%.2f\t±\t%.2f\t  %s\n", mark, each*x.EnergyJ, each*x.MarginJ, name)
	}
	if more > 0 {
		fmt.Fprintf(tw, "    \t%.2f\t\t\t  %d more, under 1%% each\n", each*rest, more)
	}
	tw.Flush()
	return beside
}

// stepLabel is "0.2 to 0.4 ms".
func stepLabel(fromMS, toMS float64) string {
	switch {
	case fromMS >= 1000:
		return fmt.Sprintf("%.1f to %.1f s", fromMS/1000, toMS/1000)
	case toMS >= 1000:
		return fmt.Sprintf("%g ms to %.1f s", fromMS, toMS/1000)
	}
	return fmt.Sprintf("%g to %g ms", fromMS, toMS)
}

// stepBar draws both parts of a step, where 1 is the biggest step of the page. What is there
// stays visible.
func stepBar(own, beside float64) string {
	const width = 40
	n := int(math.Round(width * (own + beside)))
	if n == 0 && own+beside > 0 {
		n = 1
	}
	first := 0
	if own > 0 {
		first = int(math.Round(float64(n) * own / (own + beside)))
	}
	return strings.Repeat("█", first) + strings.Repeat("░", n-first)
}
