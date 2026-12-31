package compare

import (
	"bytes"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

func list(d Diff, n int) string {
	var b bytes.Buffer
	WriteList(&b, d, n)
	return b.String()
}

func TestWriteList(t *testing.T) {
	want := `oncampus: 200.00 mJ per request before, 20.00 mJ per request after. That is 90% less.

   CHANGE  BEFORE  AFTER  mJ per request, ESTIMATED
  -180.00  180.00      -  search.rankNaive, called by web.(*Server).search
    -6.00   10.00   4.00  runtime.gcBgMarkWorker (Go's garbage collector)
    +5.00       -   5.00  search.rankOptimized, called by web.(*Server).search
    +1.00   10.00  11.00  web.(*Server).render
  -180.00  200.00  20.00  total
`
	if got := list(Compare(naive, optimized, perRequest), 10); !strings.HasPrefix(got, want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	// With -n 1 the rest is one line, and the numbers still add up.
	got := list(Compare(naive, optimized, perRequest), 1)
	if !strings.Contains(got, "-  search.rankNaive") || !strings.Contains(got, "  0.00   20.00  20.00  3 other functions") {
		t.Errorf("n=1:\n%s", got)
	}
	// Changes under 1% of the smaller total are not listed one by one.
	small := runOf(10, append([]api.Stack{stack("oncampus", 0.05, "main.a"), stack("oncampus", 0.05, "main.b")}, naive.Flame.Stacks...)...)
	if got := list(Compare(small, optimized, perRequest), 10); strings.Contains(got, "main.a") || !strings.Contains(got, "2 other functions") {
		t.Errorf("small changes:\n%s", got)
	}
	// Over the whole machine, each row names its program.
	if got := list(Compare(naive, optimized, Options{}), 10); !strings.Contains(got, "all programs: 11.00 W before") || !strings.Contains(got, "loadgen: main.worker") {
		t.Errorf("all programs:\n%s", got)
	}
}

// With the numbers of samples, every change has its ±, and what can be chance is not listed.
func TestWriteListMargins(t *testing.T) {
	got := list(Compare(counted(naive), counted(optimized), perRequest), 10)
	for _, want := range []string{
		"   CHANGE     ±  BEFORE  AFTER  mJ per request, ESTIMATED\n",
		"    -6.00  2.77   10.00   4.00  runtime.gcBgMarkWorker (Go's garbage collector)\n",
		"    +1.00  2.79   10.00  11.00  1 other function\n", // the page: less than its ±
		"A change smaller than its ± can be chance,",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

func TestSummary(t *testing.T) {
	for _, tc := range []struct {
		before, after float64
		want          string
	}{
		{9.5, 5.13, "x: 9.50 W before, 5.13 W after. That is 46% less."},
		{0.0042, 0.0050, "x: 4.20 mW before, 5.00 mW after. That is 19% more."},
		{2, 5, "x: 2.00 W before, 5.00 W after. That is 2.5 times as much."},
		{0.000002, 0.000001, "x: 2.00 µW before, 1.00 µW after. That is 50% less."},
		{10, 0.0297, "x: 10.00 W before, 0.03 W after. That is 99.7% less."},
		{100, 100.5, "x: 100.00 W before, 100.50 W after. That is about the same."},
		{0, 3, "x: 0.00 W before, 3.00 W after."},
	} {
		if got := (Diff{Name: "x", Energy: Energy{Before: tc.before, After: tc.after}}).Summary(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestWarnings(t *testing.T) {
	if w := Warnings(naive, optimized, perRequest); len(w) != 0 {
		t.Errorf("fair comparison: %q", w)
	}
	mock := optimized
	mock.Agent.Source, mock.Agent.Event, mock.Agent.IdleWatts = "mock", "cpu-clock", 0
	got := strings.Join(Warnings(naive, mock, Options{}), "\n")
	for _, want := range []string{"not real joules", "package-0 and cycles before, mock and cpu-clock after", "3.71 W before and 0.00 W after", "-rps"} {
		if !strings.Contains(got, want) {
			t.Errorf("no warning with %q in:\n%s", want, got)
		}
	}
}
