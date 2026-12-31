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
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/spike"
)

// pastTime is how times in the past are printed, and one of the ways -from reads them.
const pastTime = "2006-01-02 15:04:05"

// runHistory is `ecobpf history`: the minutes that used the most power, out of what the
// agent saved on disk (serve -history), and the function behind each. It only reads the
// API, so it needs no root.
func runHistory(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("history", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address")
	window := fl.Duration("window", api.DefaultHistory, "how far back to look")
	n := fl.Int("n", 10, "the most minutes to list")
	asJSON := fl.Bool("json", false, "print JSON")
	if !parseFlags(fl, args, stderr, func() error {
		if *n < 1 || *window <= 0 {
			return errors.New("-n and -window must be above 0")
		}
		return nil
	}) {
		return 2
	}
	h, err := api.NewClient(strings.TrimSuffix(*agent, "/")).History(context.Background(), api.Query{Window: *window})
	if err != nil {
		return fail(stderr, "history", err)
	}
	r := spike.Find(h.Minutes, *n)
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return fail(stderr, "history", err)
		}
		return 0
	}
	if h.Unreadable > 0 {
		fmt.Fprintf(stderr, "warn: %d saved minutes could not be read\n", h.Unreadable)
	}
	printHistory(stdout, r, *window)
	return 0
}

func printHistory(w io.Writer, r spike.Report, window time.Duration) {
	if r.Seconds == 0 {
		fmt.Fprintf(w, "Nothing was saved in the last %s. A minute is saved when it is over.\n", inWords(window))
		return
	}
	fmt.Fprintf(w, "The last %s: %s recorded, usually %.1f W.\n", inWords(window), counted(int(math.Round(r.Seconds/60)), "minute"), r.Usual.Watts)
	if len(r.Minutes) == 0 {
		fmt.Fprintf(w, "No minute stands out: none used %.0f%% more than that.\n", 100*(spike.Above-1))
		return
	}
	fmt.Fprintf(w, "The highest minutes, at least %.0f%% above that. Watts per function are ESTIMATED.\n\n", 100*(spike.Above-1))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Minute from\tPower\tHighest\tProgram that rose the most\tIts function that rose the most")
	for _, m := range r.Minutes {
		program, function := "-", "-"
		if c := m.Cause; c != nil {
			program = c.Comm
			if c.ProgramWatts > 0 {
				program += fmt.Sprintf(": %.1f W, usually %.1f W", c.ProgramWatts, c.ProgramUsualWatts)
			}
			if c.Function != "" {
				function = c.Function
				if c.Caller != "" {
					function += ", called by " + c.Caller
				}
				function += fmt.Sprintf(": %.1f W, usually %.1f W", c.Watts, c.UsualWatts)
			}
		}
		fmt.Fprintf(tw, "%s\t%.1f W\t%.1f W\t%s\t%s\n", m.From.Local().Format(pastTime), m.Watts, m.PeakWatts, program, function)
	}
	tw.Flush()
	fmt.Fprintln(w, "\nWhat did the first one do differently from a usual minute?")
	for _, m := range []struct {
		file string
		spike.Minute
	}{{"usual.json", r.Usual}, {"spike.json", r.Minutes[0]}} {
		fmt.Fprintf(w, "  ecobpf record -from %q -for %v %s\n", m.From.Local().Format(pastTime), m.To.Sub(m.From).Round(time.Second), m.file)
	}
	fmt.Fprintln(w, "  ecobpf compare usual.json spike.json")
}

// parsePast reads a time in the past: a clock time (the last time it was that late), or a
// date with a time. Both are local. RFC 3339 works too.
func parsePast(s string, now time.Time) (time.Time, error) {
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			year, month, day := now.Date()
			t = time.Date(year, month, day, t.Hour(), t.Minute(), t.Second(), 0, now.Location())
			if t.After(now) {
				t = t.AddDate(0, 0, -1)
			}
			return t, nil
		}
	}
	for _, layout := range []string{"2006-01-02 15:04", pastTime, time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("-from %q: want a time such as 07:34 or %q", s, pastTime)
}
