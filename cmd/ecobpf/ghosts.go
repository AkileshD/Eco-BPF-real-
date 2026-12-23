package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/compare"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/ghost"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// smallestGhost is the smallest candidate in the table, in percent of the program's
// energy. Below it are only a few samples, such as a request whose handler is missing in
// the stack. The JSON has them all.
const smallestGhost = 0.1

// ghostsAnswer is what `ecobpf ghosts -json` prints.
type ghostsAnswer struct {
	Source   string          `json:"source"` // the energy source, e.g. package-0 or mock
	Window   api.Window      `json:"window"`
	Programs []ghost.Program `json:"programs"`
}

// runGhosts is `ecobpf ghosts`: for every server, the energy it used outside its
// requests, and which of its own background functions used it. Those are candidates for
// waste, not proven waste. It only reads the API or a recorded file, so it needs no root.
func runGhosts(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("ghosts", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address")
	file := fl.String("file", "", "read a file from 'ecobpf record' instead of a running agent")
	window := fl.Duration("window", api.DefaultWindow, "how far back to look")
	comm := fl.String("comm", "", "only this program (its command name), even if it serves no requests")
	n := fl.Int("n", 10, "the most candidates to list per program")
	asJSON := fl.Bool("json", false, "print JSON")
	if !parseFlags(fl, args, stderr, func() error {
		if *n < 1 {
			return errors.New("-n must be >= 1")
		}
		if *window <= 0 {
			return errors.New("-window must be above 0")
		}
		return nil
	}) {
		return 2
	}
	run, err := lastSeconds(*file, *agent, *window)
	if err != nil {
		return fail(stderr, "ghosts", err)
	}
	a := ghostsAnswer{Source: run.Agent.Source, Window: run.Flame.Window, Programs: []ghost.Program{}}
	for _, p := range ghost.Find(run.Flame.Stacks, endpoint.Default) {
		if p.Comm == *comm || *comm == "" && p.RequestsJ > 0 {
			a.Programs = append(a.Programs, p)
		}
	}
	if *comm != "" && len(a.Programs) == 0 {
		return fail(stderr, "ghosts", fmt.Errorf("no program is called %q in this window", *comm))
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(a); err != nil {
			return fail(stderr, "ghosts", err)
		}
		return 0
	}
	printGhosts(stdout, a, run.Seconds(), *n)
	return 0
}

// lastSeconds reads a recorded file, or the last seconds of a running agent.
func lastSeconds(file, agent string, window time.Duration) (compare.Run, error) {
	if file != "" {
		return compare.Load(file)
	}
	c, ctx := api.NewClient(agent), context.Background()
	run := compare.Run{Version: compare.RunVersion}
	var err error
	if run.Agent, err = c.Health(ctx); err != nil {
		return run, err
	}
	run.Flame, err = c.Flame(ctx, api.Query{Window: window})
	return run, err
}

func printGhosts(w io.Writer, a ghostsAnswer, seconds float64, n int) {
	if len(a.Programs) == 0 {
		fmt.Fprintf(w, "No program here answered requests that EcoBPF can recognize (Go net/http servers and Caddy) in the last %.0f s.\n", seconds)
		return
	}
	found := false
	for _, p := range a.Programs {
		share := func(j float64) float64 { return 100 * j / p.EnergyJ }
		fmt.Fprintf(w, "%s: %.1f J in %.0f s, ESTIMATED. %.0f%% in requests, %.0f%% outside:\n", p.Comm, p.EnergyJ, seconds, share(p.RequestsJ), 100-share(p.RequestsJ))
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
		for _, o := range p.Outside {
			fmt.Fprintf(tw, "%.1f%%\t%.2f J\t  %s\n", share(o.EnergyJ), o.EnergyJ, o.Kind)
		}
		tw.Flush()
		if p.RequestsJ == 0 {
			fmt.Fprint(w, "It answered no requests that EcoBPF can recognize, so all of its work counts as outside.\n\n")
			continue
		}
		listed := slices.DeleteFunc(p.Candidates, func(c ghost.Candidate) bool { return share(c.EnergyJ) < smallestGhost })
		if len(listed) == 0 {
			fmt.Fprint(w, "No background work of its own above 0.1%, so no ghost joules to look for.\n\n")
			continue
		}
		found = true
		fmt.Fprintln(w, "Ghost joules? Its own background work:")
		tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
		for _, c := range listed[:min(n, len(listed))] {
			name := owner.Short(c.Function)
			if c.StartedBy != "" {
				name += ", started by " + owner.Short(c.StartedBy)
			}
			fmt.Fprintf(tw, "%.1f%%\t%.2f J\t  %s (%s)\n", share(c.EnergyJ), c.EnergyJ, name, c.Status)
		}
		tw.Flush()
		if more := len(listed) - n; more > 0 {
			fmt.Fprintf(w, "and %d more (-n %d)\n", more, len(listed))
		}
		fmt.Fprintln(w)
	}
	if found {
		fmt.Fprintln(w, "A candidate worked outside every request. Whether somebody needs the result, a stack can't show.")
		fmt.Fprintln(w, "To find out, record the program with and without it: ecobpf record, then ecobpf compare.")
	}
	if a.Source == "mock" {
		fmt.Fprintln(w, "Note: the energy source is mock (-mock-watts). These are not real joules.")
	}
}
