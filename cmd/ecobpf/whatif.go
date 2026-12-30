package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
	"github.com/AkileshD/Eco-BPF-real-/internal/whatif"
)

// runWhatIf is `ecobpf whatif FUNCTION PERCENT ...`: a prediction of the energy saved if each
// function got so much cheaper. It only reads the API or a recorded file.
func runWhatIf(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("whatif", flag.ContinueOnError)
	var src source
	src.flags(fl)
	comm := fl.String("comm", "", "the program (its command name), if several have the first function")
	asJSON := fl.Bool("json", false, "print JSON")
	var changes []whatif.Cheaper
	if !parseFlags(fl, args, stderr, func() error {
		for pair := range slices.Chunk(fl.Args(), 2) {
			percent, err := parsePercent(pair[1])
			if err != nil {
				return err
			}
			changes = append(changes, whatif.Cheaper{Function: pair[0], Percent: percent})
		}
		return src.check()
	}) {
		return 2
	}
	run, err := src.read()
	if err != nil {
		return fail(stderr, "whatif", err)
	}
	p, err := whatif.Predict(run.Flame, *comm, changes...)
	if err != nil {
		return fail(stderr, "whatif", err)
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(p); err != nil {
			return fail(stderr, "whatif", err)
		}
		return 0
	}
	printPrediction(stdout, p)
	if run.Agent.Source == "mock" {
		fmt.Fprintln(stdout, "Note: the energy source is mock (-mock-watts). These are not real joules.")
	}
	return 0
}

func printPrediction(w io.Writer, p whatif.Prediction) {
	var changes []string
	for _, f := range p.Functions {
		cheaper := fmt.Sprintf("got %g%% cheaper", f.Percent)
		if f.Percent == 100 {
			cheaper = "were gone"
		}
		changes = append(changes, owner.Short(f.Function)+" and everything it calls "+cheaper)
	}
	fmt.Fprintf(w, "PREDICTION: if %s, %s would use %.2f J less in %.0f s for the same work (%.2f W).\n\n",
		strings.Join(changes, ", and "), p.Comm, p.SavedJ, p.Seconds, p.SavedJ/p.Seconds)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintf(tw, "NOW\tTHEN\tCHANGE\t  joules in %.0f s, PREDICTED\n", p.Seconds)
	row := func(name string, c whatif.Change) {
		change := 0.0
		if c.Now > 0 {
			change = 100 * (c.Then - c.Now) / c.Now
		}
		fmt.Fprintf(tw, "%.2f\t%.2f\t%.1f%%\t  %s\n", c.Now, c.Then, change, name)
	}
	for _, f := range p.Functions {
		row(owner.Short(f.Function), f.Change)
	}
	row(p.Comm, p.ProgramJ)
	row("the whole CPU, idle included", p.PackageJ)
	tw.Flush()
	if len(p.Functions) > 1 {
		fmt.Fprintln(w, "\nWhere one of the functions calls another, nothing is saved twice.")
	}
	fmt.Fprintln(w, "\nIt leaves out what else would change: less garbage to collect, a CPU that runs at another speed or sleeps more.")
	fmt.Fprintln(w, "To find out, record the program with and without the change: ecobpf record, then ecobpf compare.")
}

// parsePercent reads "50" or "50%".
func parsePercent(s string) (float64, error) {
	p, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
	if err != nil || !(p > 0 && p <= 100) {
		return 0, errors.New("PERCENT is how much cheaper the function gets, above 0 and up to 100")
	}
	return p, nil
}
