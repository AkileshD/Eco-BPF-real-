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

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// runServices is `ecobpf services`: the energy of every container, pod and systemd
// service of a machine. It only reads the API, so it needs no root.
func runServices(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("services", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address")
	window := fl.Duration("window", api.DefaultWindow, "how far back to look")
	n := fl.Int("n", 20, "the most services to list")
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
		return fail(stderr, "services", err)
	}
	r, err := c.Services(ctx, api.Query{Window: *window, N: *n})
	if err != nil {
		return fail(stderr, "services", err)
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return fail(stderr, "services", err)
		}
		return 0
	}
	printServices(stdout, r, health.Source)
	return 0
}

func printServices(w io.Writer, r api.ServicesResponse, source string) {
	seconds := r.Window.Covered() // what there is, which can be less than asked for
	if seconds <= 0 {
		fmt.Fprintln(w, "The agent has nothing yet. Try again in a few seconds.")
		return
	}
	fmt.Fprintf(w, "%s used %.1f J in %.0f s above idle (%.1f W), ESTIMATED per service:\n",
		r.Window.Node, r.Window.ShownJ, seconds, r.Window.ShownJ/seconds)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	for _, s := range r.Services {
		what := s.Kind
		switch {
		case s.Name == "/":
			what = "the kernel's own threads, and what is in no service"
		case s.Kind == "":
			what = "gone before its name was read, or not visible from here"
		}
		fmt.Fprintf(tw, "%.1f%%\t%.2f J\t  %s (%s)\n", s.Pct, s.EnergyJ, s.Name, what)
	}
	tw.Flush()
	if more := r.Count - len(r.Services); more > 0 {
		fmt.Fprintf(w, "and %d more (-n %d)\n", more, r.Count)
	}
	if source == "mock" {
		fmt.Fprintln(w, "Note: the energy source is mock (-mock-watts). These are not real joules.")
	}
}
