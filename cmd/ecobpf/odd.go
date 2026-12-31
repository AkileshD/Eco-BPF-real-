package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/fingerprint"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// runOdd is `ecobpf odd`: the programs that use a lot of energy now and hardly ran
// before, such as a hidden miner (S36). It only reads the API, so it needs no root.
func runOdd(args []string, stdout, stderr io.Writer) int {
	rules := fingerprint.DefaultRules
	fl := flag.NewFlagSet("odd", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address")
	window := fl.Duration("window", 0, "the time to check; all that was saved before it shows what is normal\n(default: the newer half of what is saved, at most a week)")
	fl.DurationVar(&rules.Long, "for", rules.Long, "leave out programs that ran for less than this, in all")
	least := fl.Float64("least", 100*rules.Least, "leave out programs that used less than this percentage of the usual power")
	asJSON := fl.Bool("json", false, "print JSON")
	if !parseFlags(fl, args, stderr, func() error {
		if *window < 0 || rules.Long <= 0 || !(*least >= 0) { // it could be NaN
			return errors.New("-for must be above 0, and -window and -least not below 0")
		}
		return nil
	}) {
		return 2
	}
	rules.Least = *least / 100
	r, err := findOdd(context.Background(), api.NewClient(strings.TrimSuffix(*agent, "/")), *window, rules)
	if err != nil {
		return fail(stderr, "odd", err)
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return fail(stderr, "odd", err)
		}
		return 0
	}
	printOdd(stdout, r, rules, time.Now())
	return 0
}

// longestCheck is how far findOdd looks back by itself. A miner that started days ago must
// still be found, and then what was new for a while becomes normal.
const longestCheck = 7 * 24 * time.Hour

// findOdd compares the last window with everything the agent saved before it. If window is
// 0, it takes the newer half of what is saved.
func findOdd(ctx context.Context, c *api.Client, window time.Duration, rules fingerprint.Rules) (fingerprint.Report, error) {
	var none fingerprint.Report
	h, err := c.Health(ctx)
	if err != nil {
		return none, err
	}
	switch {
	case h.History == nil:
		return none, errors.New("this agent saves no history; start it with -history FOLDER")
	case h.History.Oldest == nil:
		return none, errors.New("nothing is saved yet; a minute is saved when it is over")
	}
	now, oldest := time.Now(), *h.History.Oldest
	if window == 0 {
		window = min(now.Sub(oldest)/2, longestCheck)
	}
	since := now.Add(-window)
	if !oldest.Before(since) {
		return none, fmt.Errorf("nothing was saved before the last %s, so nobody knows what is normal; use a shorter -window", inWords(window))
	}
	checked, err := c.Programs(ctx, api.Query{From: since, To: now})
	if err != nil {
		return none, err
	}
	before, err := c.Programs(ctx, api.Query{From: oldest.Add(-time.Second), To: since})
	if err != nil {
		return none, err
	}
	if before.Seconds == 0 {
		return none, errors.New("an older version of the agent saved that time, without the programs that ran; use a shorter -window")
	}
	r := fingerprint.Find(before, checked, rules)
	most := time.Duration(h.Keep) * time.Duration(h.IntervalMS) * time.Millisecond // that the agent sums up at a time
	for i := range r.Odd {
		r.Odd[i].Function = busiest(ctx, c, r.Odd[i].Program, min(time.Minute, most))
	}
	return r, nil
}

// busiest is the function that used the most in the last minute a program ran, or "".
func busiest(ctx context.Context, c *api.Client, p api.Program, minute time.Duration) string {
	r, err := c.Functions(ctx, api.Query{From: p.Last.Add(-minute), To: p.Last, Comm: p.Comm})
	if err != nil {
		return "" // the history has deleted this minute since
	}
	same := map[uint32]bool{} // another program can have the same name
	for _, f := range r.Functions {
		same[f.PID] = same[f.PID] || f.Module == strings.TrimSuffix(p.File, " (deleted)")
	}
	for _, f := range r.Functions {
		if same[f.PID] {
			return owner.Short(f.Function)
		}
	}
	return ""
}

func printOdd(w io.Writer, r fingerprint.Report, rules fingerprint.Rules, now time.Time) {
	learned, checked := seconds(r.Learned), seconds(r.Checked)
	fmt.Fprintf(w, "Compared the last %s with the %s recorded before: %d programs, %.1f W on average.\n", inWords(now.Sub(r.Since)), inWords(learned), r.Normal, r.UsualWatts)
	if learned < 24*time.Hour {
		fmt.Fprintln(w, "That is less than a day, so something that runs once a day can look new.")
	}
	if len(r.Odd) == 0 && checked < rules.Long {
		fmt.Fprintf(w, "Too early to say: %s was recorded since then, and only what ran for %s is listed (-for).\n", inWords(checked), inWords(rules.Long))
		return
	}
	if len(r.Odd) == 0 {
		fmt.Fprintf(w, "Nothing odd: no new program ran for %s and used at least %.1f W.\n", inWords(rules.Long), r.LeastWatts)
		return
	}
	fmt.Fprintf(w, "New programs that ran for at least %s and used at least %.1f W. Watts are ESTIMATED.\n", inWords(rules.Long), r.LeastWatts)
	for _, o := range r.Odd {
		until := "until " + o.Last.Local().Format("2006-01-02 15:04")
		if now.Sub(o.Last) < 2*time.Minute { // the running minute is not saved yet
			until = "still running"
		}
		fmt.Fprintf(w, "\n%s: %.1f W for %s, since %s, %s\n", printable(o.Comm), o.Watts,
			inWords(seconds(o.Seconds)), o.First.Local().Format("2006-01-02 15:04"), until)
		for _, line := range [][2]string{{"file", o.File}, {"service", strings.Join(o.Services, ", ")}, {"mostly in", o.Function}} {
			if line[1] != "" {
				fmt.Fprintf(w, "  %-9s  %s\n", line[0], printable(line[1]))
			}
		}
	}
	fmt.Fprintln(w, "\nNew software of your own is listed too. A program that was there from the start is not, and neither is one that hides inside another.")
}

// printable quotes a name that would do something to the terminal: a program chooses its
// own name, and one that wants to stay hidden could choose one that deletes its line.
func printable(name string) string {
	if strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(name)
	}
	return name
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// inWords is a duration without the zeros at its end: 24h, 1h30m, 45s.
func inWords(d time.Duration) string {
	s := d.Round(time.Second).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// counted writes a number of things: 1 minute, 2 minutes.
func counted(n int, thing string) string {
	if n != 1 {
		thing += "s"
	}
	return fmt.Sprint(n, " ", thing)
}
