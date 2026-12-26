// Command loadgen drives On Campus with fake users: students log in, search and mark
// attendance; a teacher pulls reports. It prints the request rate every few seconds
// and a table of requests, errors, req/s and latency per action at the end.
//
// The Staff Room's Traffic section runs the same load (package load) inside the app.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("loadgen", flag.ContinueOnError)
	fl.SetOutput(stderr)
	url := fl.String("url", "http://127.0.0.1:8080", "On Campus base URL")
	users := fl.Int("users", load.DefaultUsers, "concurrent fake students")
	mixFlag := fl.String("mix", load.DefaultMix.String(), "relative weight of each action")
	duration := fl.Duration("duration", 30*time.Second, "how long to run (0 = until Ctrl+C)")
	rate := fl.Float64("rate", 0, "total requests per second over all users (0 = as fast as the app answers)")
	students := fl.Int("students", load.DefaultStudents, "seeded students to log in as (match the app's data size)")
	scope := fl.String("report", load.ScopeCollege, "report size the teacher pulls: college or course")
	seed := fl.Uint64("seed", 0, "the same number gives the same requests in the same order (0 = different ones every time)")
	every := fl.Duration("every", 5*time.Second, "progress line interval (0 = none)")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	mix, err := load.ParseMix(*mixFlag)
	if err != nil {
		fmt.Fprintln(stderr, "loadgen:", err)
		return 2
	}
	if *users <= 0 || *students <= 0 || *rate < 0 || *duration < 0 {
		fmt.Fprintln(stderr, "loadgen: -users and -students must be > 0, -rate and -duration ≥ 0")
		return 2
	}
	if *seed == 0 {
		*seed = uint64(time.Now().UnixNano())
	}
	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}
	r, err := load.Start(ctx, load.Config{BaseURL: *url, Users: *users, Mix: mix, Rate: *rate,
		Students: *students, ReportScope: *scope, Seed: *seed})
	if err != nil {
		fmt.Fprintln(stderr, "loadgen:", err)
		return 2
	}
	limit := "no rate limit"
	if *rate > 0 {
		limit = fmt.Sprintf("rate %.4g/s", *rate)
	}
	fmt.Fprintf(stdout, "# loadgen → %s: %d users, mix %s, %s, %s reports, duration %v\n",
		*url, *users, mix, limit, r.Config().ReportScope, *duration)

	var tick <-chan time.Time
	if *every > 0 {
		t := time.NewTicker(*every)
		defer t.Stop()
		tick = t.C
	}
	for done := false; !done; {
		select {
		case <-r.Done():
			done = true
		case <-tick:
			st := r.Stats()
			fmt.Fprintf(stdout, "%6.0fs  %7.1f req/s  %8d requests  %d errors\n", st.Elapsed.Seconds(), st.ReqPerSec, st.Requests, st.Errors)
		}
	}
	r.Stop()
	st := r.Stats()
	printTable(stdout, st)
	if st.Requests > 0 && st.Errors == st.Requests {
		fmt.Fprintln(stderr, "loadgen: every request failed; is On Campus running at", *url+"?")
		return 1
	}
	return 0
}

func printTable(w io.Writer, st load.Stats) {
	fmt.Fprintf(w, "\n%d requests in %.1fs (%.1f req/s), %d errors\n", st.Requests, st.Elapsed.Seconds(), st.AvgPerSec, st.Errors)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "action\trequests\terrors\treq/s\tmean\tp95\tmax\t")
	for _, a := range st.Actions {
		rps := 0.0
		if s := st.Elapsed.Seconds(); s > 0 {
			rps = float64(a.Requests) / s
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%.1f\t%s\t%s\t%s\t\n", a.Action, a.Requests, a.Errors, rps, ms(a.Mean), ms(a.P95), ms(a.Max))
	}
	tw.Flush()
	for _, a := range st.Actions {
		if a.LastError != "" {
			fmt.Fprintf(w, "last %s error: %s\n", a.Action, a.LastError)
		}
	}
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond)) }
