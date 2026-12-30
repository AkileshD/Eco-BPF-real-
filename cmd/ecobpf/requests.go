package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// runRequests is `ecobpf requests`: the energy of every page of the Go web servers on a
// machine, such as Caddy. It only reads the API, so it needs no root.
func runRequests(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("requests", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address; it needs serve -requests")
	window := fl.Duration("window", api.DefaultWindow, "how far back to look")
	since := fl.String("from", "", "look at the past instead, from this time on for the length of -window, such as 07:34 (needs serve -history)")
	comm := fl.String("comm", "", "only the servers with this program name, such as caddy")
	sites := fl.Bool("sites", false, "one line for each site instead of one for each page")
	n := fl.Int("n", 20, "the most lines for each server")
	asJSON := fl.Bool("json", false, "print the API's JSON")
	var from time.Time
	if !parseFlags(fl, args, stderr, func() (err error) {
		if *window <= 0 || *n < 1 {
			return errors.New("-window must be above 0, and -n at least 1")
		}
		if *since != "" {
			from, err = parsePast(*since, time.Now())
		}
		return err
	}) {
		return 2
	}
	c, ctx := api.NewClient(strings.TrimSuffix(*agent, "/")), context.Background()
	health, err := c.Health(ctx)
	if err != nil {
		return fail(stderr, "requests", err)
	}
	q := api.Query{Window: *window, Comm: *comm, N: *n, BySite: *sites}
	if !from.IsZero() {
		q.Window, q.From, q.To = 0, from, from.Add(*window)
	}
	r, err := c.Requests(ctx, q)
	if err == nil && !from.IsZero() && r.Window.Intervals == 0 {
		err = fmt.Errorf("the agent knows nothing about requests in the %v from %s on", *window, from.Format(pastTime))
	}
	if err != nil {
		return fail(stderr, "requests", err)
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return fail(stderr, "requests", err)
		}
		return 0
	}
	printRequests(stdout, r, health.Source, *sites)
	return 0
}

func printRequests(w io.Writer, r api.RequestsResponse, source string, sites bool) {
	seconds := r.Window.To.Sub(r.Window.From).Seconds() // what there is, which can be less than asked for
	if seconds <= 0 {
		fmt.Fprintln(w, "The agent has nothing yet. Try again in a few seconds.")
		return
	}
	if len(r.Servers) == 0 {
		fmt.Fprintf(w, "No request to a Go web server in %.0f s. Others, such as nginx, can't be told apart.\n", seconds)
		return
	}
	what, whats := "page", "pages"
	if sites {
		what, whats = "site", "sites"
	}
	for i, s := range r.Servers {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s (pid %d, %s) used %.1f J in %.0f s above idle, for %d requests. ESTIMATED per %s:\n",
			s.Comm, s.PID, s.Name, s.EnergyJ, seconds, s.Requests, what)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(tw, "J\t±\t%\trequests\tmJ each\t")
		for _, p := range s.Pages {
			each := "-" // it began before the window
			if p.Requests > 0 {
				each = fmt.Sprintf("%.1f", 1000*p.EnergyJ/float64(p.Requests))
			}
			fmt.Fprintf(tw, "%.2f\t%.2f\t%.1f\t%d\t%s\t  %s\n", p.EnergyJ, p.MarginJ, p.Pct, p.Requests, each, strings.TrimSpace(p.Method+" "+p.Host+p.Path))
		}
		rest := func(energyJ float64, what string) {
			fmt.Fprintf(tw, "%.2f\t\t%.1f\t\t\t  %s\n", energyJ, 100*energyJ/s.EnergyJ, what)
		}
		if more := s.Count - len(s.Pages); more > 0 {
			rest(s.MoreJ, fmt.Sprintf("%d more %s (-n %d)", more, whats, s.Count))
		} else if s.MoreJ > 0 {
			rest(s.MoreJ, "more "+whats+" than the agent can tell apart")
		}
		rest(s.RestJ, "for no "+what+" in particular, such as garbage collection")
		tw.Flush()
	}
	if source == "mock" {
		fmt.Fprintln(w, "Note: the energy source is mock (-mock-watts). These are not real joules.")
	}
}
