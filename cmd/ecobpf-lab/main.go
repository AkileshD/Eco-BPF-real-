// Command ecobpf-lab tries out a patch for On Campus: it builds a patched copy, runs it in
// a sandbox and compares its joules per request with the original's (S39).
//
// It is a program of its own, apart from the agent: the agent needs root, and this one
// refuses it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/lab"
	"github.com/AkileshD/Eco-BPF-real-/internal/sandbox"
)

func main() {
	sandbox.Enter() // the sandboxed programs start through this one
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Geteuid(), os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, uid int, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("ecobpf-lab", flag.ContinueOnError)
	fl.SetOutput(stderr)
	fl.Usage = func() {
		fmt.Fprint(stderr, "usage: ecobpf-lab [flags] fix.patch\n\nBuilds On Campus with and without a patch (from `git diff`), and compares their\nestimated joules per request. A running agent (ecobpf serve) gives the joules.\n\n")
		fl.PrintDefaults()
	}
	src := fl.String("src", ".", "the EcoBPF repository")
	agent := fl.String("agent", "http://127.0.0.1:7070", "the running agent's address")
	mixFlag := fl.String("mix", "search=1", "what the load asks for, such as search=4,report=1")
	rate := fl.Float64("rate", 40, "requests per second, the same for both copies")
	users := fl.Int("users", 8, "fake students at the same time")
	students := fl.Int("students", load.DefaultStudents, "students in the database")
	settle := fl.Duration("settle", 3*time.Second, "load before counting starts")
	length := fl.Duration("run", 20*time.Second, "how long each run of a copy is counted")
	runs := fl.Int("runs", 1, "how often each copy runs. 5 can tell a small difference from chance")
	asJSON := fl.Bool("json", false, "print JSON")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	mix, err := load.ParseMix(*mixFlag)
	switch {
	case err != nil:
	case fl.NArg() != 1:
		err = errors.New("want one patch file")
	case *rate <= 0 || *users < 1 || *students < 1 || *runs < 1 || *settle < 0 || *length < time.Second:
		err = errors.New("-rate, -users, -students and -runs must be above 0, and -run at least 1s")
	}
	if err != nil {
		fmt.Fprintln(stderr, "ecobpf-lab:", err)
		return 2
	}
	if uid == 0 {
		fmt.Fprintln(stderr, "ecobpf-lab: run it as a normal user: nobody has checked the code in a patch")
		return 2
	}
	say := func(s string) { fmt.Fprintln(stderr, "# "+s) }
	race := lab.Race{Agent: api.NewClient(strings.TrimSuffix(*agent, "/")), Settle: *settle, Run: *length, Runs: *runs, Progress: say,
		Load: load.Config{Users: *users, Mix: mix, Rate: *rate, Students: *students, Seed: 1}}
	res, err := try(ctx, race, *src, fl.Arg(0), say)
	if err != nil {
		fmt.Fprintln(stderr, "ecobpf-lab:", err)
		return 1
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(res); err != nil {
			fmt.Fprintln(stderr, "ecobpf-lab:", err)
			return 1
		}
		return 0
	}
	printResult(stdout, res)
	return 0
}

func try(ctx context.Context, race lab.Race, src, patch string, say func(string)) (lab.Result, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return lab.Result{}, err
	}
	dir, err := os.MkdirTemp("", "ecobpf-lab-")
	if err != nil {
		return lab.Result{}, err
	}
	defer os.RemoveAll(dir)
	copies, err := lab.Copy(ctx, src, patch, dir)
	if err != nil {
		return lab.Result{}, err
	}
	if err := copies.Download(ctx); err != nil {
		return lab.Result{}, err
	}
	var programs []string
	for _, c := range []struct{ name, folder string }{{"original", copies.Original}, {"patched", copies.Patched}} {
		say("building the " + c.name + " copy")
		p, err := lab.Build(ctx, c.folder, filepath.Join(cache, "ecobpf-lab"))
		if err != nil {
			return lab.Result{}, fmt.Errorf("the %s copy: %w", c.name, err)
		}
		programs = append(programs, p)
	}
	res, err := race.Compare(ctx, programs[0], programs[1])
	res.Changed = copies.Changed
	return res, err
}

func printResult(w io.Writer, r lab.Result) {
	fmt.Fprintf(w, "The patch changes %s.\n", strings.Join(r.Changed, ", "))
	if r.Same {
		fmt.Fprintln(w, "It answers the pages we compared in the same way.")
	} else {
		fmt.Fprintf(w, "WARNING: it answers %s differently, so the numbers below don't compare the same work.\n", r.Differs)
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "\tmJ per request, ESTIMATED\tms per request\trequests\terrors\t")
	for _, l := range []struct {
		name string
		lab.Lap
	}{{"original", r.Original}, {"patched", r.Patched}} {
		fmt.Fprintf(tw, "%s\t%.2f\t%.2f\t%.0f\t%d\t\n", l.name, 1000*l.JPerRequest, l.MsMean, l.Requests, l.Errors)
	}
	tw.Flush()
	word, saving := "fewer", r.Saving()
	if saving < 0 {
		word, saving = "MORE", -saving
	}
	fmt.Fprintf(w, "\nWith the patch, a request needs %.1f%% %s joules.", saving, word)
	switch n := len(r.Runs.Original); n {
	case 0, 1:
		fmt.Fprintln(w, " Each copy ran once: run it with -runs 5 before you trust a small difference.")
	default:
		lowO, highO := lab.Spread(r.Runs.Original)
		lowP, highP := lab.Spread(r.Runs.Patched)
		fmt.Fprintf(w, " That is the middle one of %d runs. They needed %.2f to %.2f mJ with the original, and %.2f to %.2f mJ with the patch.\n", n, 1000*lowO, 1000*highO, 1000*lowP, 1000*highP)
		if clear, known := r.Runs.Clear(); clear {
			fmt.Fprintln(w, "Every run of one copy is above every run of the other, so this is more than chance.")
		} else if known {
			fmt.Fprintln(w, "The two overlap, so this can be chance.")
		} else {
			fmt.Fprintln(w, "That is too few runs to tell it from chance: use -runs 5.")
		}
	}
	if r.Source == "mock" {
		fmt.Fprintln(w, "Note: the energy source is mock (-mock-watts). These are not real joules.")
	}
}
