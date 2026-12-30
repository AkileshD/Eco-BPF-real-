package main

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/whatif"
)

// The plan's own check: on the mock workload, main.hot 50% cheaper saves half of the
// joules that /functions gives it.
func TestWhatIfOnTheMockWorkload(t *testing.T) {
	energyEnv(t, nil, nil) // no eBPF: -mock-watts uses the fake workload
	r := startServe(t, "-mock-watts", "20", "-idle-watts", "5")
	r.waitSeq(t, 5)
	functions := func() api.FunctionsResponse {
		f, err := r.client.Functions(context.Background(), api.Query{Comm: "busyloop"})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	for range 100 {
		f := functions()
		out, errOut, code := runCLI("whatif", "-json", "-agent", r.base, "main.hot", "50")
		if functions().Window.LastSeq != f.Window.LastSeq {
			continue // an interval ended in between: not the same seconds
		}
		var p whatif.Prediction
		if err := json.Unmarshal([]byte(out), &p); code != 0 || err != nil {
			t.Fatalf("exit %d, %v\n%s%s", code, err, out, errOut)
		}
		i := slices.IndexFunc(f.Functions, func(f api.Function) bool { return f.Function == "main.hot" })
		if i < 0 {
			t.Fatalf("no main.hot in %+v", f.Functions)
		}
		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
		if now := f.Functions[i].TotalJ; now <= 0 || !near(p.SavedJ, now/2) || !near(p.Functions[0].Then, now/2) ||
			!near(p.ProgramJ.Now, f.Window.ShownJ) || !near(p.PackageJ.Then, f.Window.PackageJ-now/2) || !strings.HasPrefix(p.Note, "prediction") {
			t.Errorf("%+v, want half of %.6f J", p, now)
		}
		if code := r.finish(t); code != 0 {
			t.Errorf("serve exit %d", code)
		}
		return
	}
	t.Fatal("never two answers for the same seconds")
}

func TestWhatIf(t *testing.T) {
	file := recordedServer(t)
	out, errOut, code := runCLI("whatif", "-file", file, "notices.compressAll", "100")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	for _, want := range []string{
		"PREDICTION: if notices.compressAll and everything it calls were gone, oncampus would use 30.00 J less in 10 s for the same work (3.00 W).",
		"joules in 10 s, PREDICTED", "100.00  70.00   -30.0%  oncampus", "125.00  95.00   -24.0%  the whole CPU, idle included", "ecobpf compare", "not real joules",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if out, _, _ = runCLI("whatif", "-file", file, "notices.compressAll", "12.5%"); !strings.Contains(out, "got 12.5% cheaper") {
		t.Errorf("percent sign:\n%s", out)
	}
	out, errOut, code = runCLI("whatif", "-file", file, "notices.compressAll", "50", "web.(*Server).search", "100%")
	for _, want := range []string{"if notices.compressAll and everything it calls got 50% cheaper, and web.(*Server).search and everything it calls were gone, oncampus would use ", "nothing is saved twice"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("exit %d, no %q in:\n%s%s", code, want, out, errOut)
		}
	}
	if _, errOut, code = runCLI("whatif", "-file", file, "compressAll", "50"); code != 1 || !strings.Contains(errOut, "did you mean notices.compressAll?") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	for _, bad := range [][]string{{}, {"main.hot"}, {"main.hot", "50", "main.cold"}, {"main.hot", "50", "main.cold", "0"}, {"main.hot", "0"}, {"main.hot", "101"}, {"main.hot", "half"}, {"main.hot", "NaN"}, {"-window", "0s", "main.hot", "5"}} {
		if _, _, code := runCLI(append([]string{"whatif", "-file", file}, bad...)...); code != 2 {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
}
