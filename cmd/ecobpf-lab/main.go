// Command ecobpf-lab tries out a patch for On Campus: it builds a patched copy, runs it in
// a sandbox and compares its joules per request with the original's (S39). A language model
// on this computer can write the patch (S40).
//
// It is a program of its own, apart from the agent: the agent needs root, and this one
// refuses it.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
	"github.com/AkileshD/Eco-BPF-real-/internal/advisor"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/lab"
	"github.com/AkileshD/Eco-BPF-real-/internal/sandbox"
)

func main() {
	sandbox.Enter() // the sandboxed programs start through this one
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := run(ctx, os.Args[1:], os.Geteuid(), os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, uid int, stdin io.Reader, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("ecobpf-lab", flag.ContinueOnError)
	fl.SetOutput(stderr)
	fl.Usage = func() {
		fmt.Fprint(stderr, "usage: ecobpf-lab [flags] fix.patch\n       ecobpf-lab [flags] -suggest FUNCTION\n\nBuilds On Campus with and without a patch (from `git diff`), and compares their\nestimated joules per request. A running agent (ecobpf serve) gives the joules.\nWith -suggest, a language model on this computer (Ollama) writes the patch.\n\n")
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
	versions := fl.String("versions", "", "which versions of the hot functions run in both copies, such as search=cached,report=batched (default: the first of each)")
	runs := fl.Int("runs", 1, "how often each copy runs. 5 can tell a small difference from chance")
	asJSON := fl.Bool("json", false, "print JSON")
	s := suggestion{in: bufio.NewReader(stdin), talk: stderr}
	fl.StringVar(&s.function, "suggest", "", "let a model write the patch, for this function of On Campus, such as search.rankNaive")
	model := fl.String("model", "qwen2.5:7b", "with -suggest: one of the models that `ollama list` shows")
	ollama := fl.String("ollama", "http://127.0.0.1:11434", "with -suggest: the address of Ollama")
	fl.IntVar(&s.tries, "tries", 3, "with -suggest: how many patches the model may write until one works")
	fl.StringVar(&s.save, "o", "suggestion.patch", "with -suggest: the file for the patch")
	fl.BoolVar(&s.yes, "yes", false, "with -suggest: send the question without asking first")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	mix, err := load.ParseMix(*mixFlag)
	switch {
	case err != nil:
	case s.function == "" && fl.NArg() != 1:
		err = errors.New("want one patch file, or -suggest and a function")
	case s.function != "" && fl.NArg() != 0:
		err = errors.New("want a patch file or -suggest, not both")
	case *rate <= 0 || *users < 1 || *students < 1 || *runs < 1 || s.tries < 1 || *settle < 0 || *length < time.Second:
		err = errors.New("-rate, -users, -students, -runs and -tries must be above 0, and -run at least 1s")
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
	race := lab.Race{Agent: api.NewClient(strings.TrimSuffix(*agent, "/")), Settle: *settle, Run: *length, Runs: *runs, Versions: *versions, Progress: say,
		Load: load.Config{Users: *users, Mix: mix, Rate: *rate, Students: *students, Seed: 1}}
	w, err := newWorkshop(say)
	if err != nil {
		fmt.Fprintln(stderr, "ecobpf-lab:", err)
		return 1
	}
	defer os.RemoveAll(w.dir)
	var res lab.Result
	tried := true
	if s.function == "" {
		res, err = w.tryFile(ctx, race, *src, fl.Arg(0))
	} else {
		s.model, s.say = advisor.Ollama{URL: *ollama, Name: *model}, say
		res, tried, err = s.run(ctx, w, race, *src)
	}
	switch {
	case err != nil:
		fmt.Fprintln(stderr, "ecobpf-lab:", err)
		return 1
	case !tried:
		fmt.Fprintf(stdout, "The patch builds. This computer can't try it out: lab mode needs Linux on x86-64. On one that can:\n\n  bin/ecobpf-lab %s\n", s.save)
		return 0
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(res); err != nil {
			fmt.Fprintln(stderr, "ecobpf-lab:", err)
			return 1
		}
		return 0
	}
	printResult(stdout, res)
	if s.function != "" {
		fmt.Fprintf(stdout, "\nThe model's patch is in %s. Read it before you use it (git apply %s).\n", s.save, s.save)
	}
	return 0
}

func printResult(w io.Writer, r lab.Result) {
	fmt.Fprintf(w, "The patch changes %s.\n", strings.Join(r.Changed, ", "))
	if r.Same {
		fmt.Fprintln(w, "It answers the pages we compared in the same way. After a check-in and a roll call it shows the new data, like the original.")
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
