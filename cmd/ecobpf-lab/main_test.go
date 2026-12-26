package main

import (
	"context"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/lab"
)

func TestRunRefuses(t *testing.T) {
	for _, tc := range []struct {
		args []string
		uid  int
		want string
	}{
		{nil, 1000, "want one patch file"},
		{[]string{"-mix", "swim=1", "x"}, 1000, "swim"},
		{[]string{"-rate", "0", "x"}, 1000, "must be above 0"},
		{[]string{"-runs", "0", "x"}, 1000, "must be above 0"},
		{[]string{"-suggest", "search.rankNaive", "-tries", "0"}, 1000, "must be above 0"},
		{[]string{"-suggest", "search.rankNaive", "x"}, 1000, "not both"},
		{[]string{"x"}, 0, "run it as a normal user"},
	} {
		var out, errOut strings.Builder
		if code := run(context.Background(), tc.args, tc.uid, strings.NewReader(""), &out, &errOut); code != 2 || !strings.Contains(errOut.String(), tc.want) {
			t.Errorf("%v: exit %d, want %q in %q", tc.args, code, tc.want, errOut.String())
		}
	}
}

func TestPrintResult(t *testing.T) {
	r := lab.Result{Changed: []string{"demo/app/search/rank_naive.go"}, Same: true, Source: "mock",
		Original: lab.Lap{JPerRequest: 0.2, MsMean: 25, Requests: 800}, Patched: lab.Lap{JPerRequest: 0.05, MsMean: 3, Requests: 801}}
	var out strings.Builder
	printResult(&out, r)
	for _, want := range []string{"changes demo/app/search/rank_naive.go.", "in the same way", "ESTIMATED", "200.00", "50.00", "needs 75.0% fewer joules", "not real joules"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in\n%s", want, out.String())
		}
	}
	runs := func(js ...float64) (laps []lab.Lap) {
		for _, j := range js {
			laps = append(laps, lab.Lap{JPerRequest: j})
		}
		return laps
	}
	for want, r2 := range map[string]lab.Runs{
		"200.00 to 220.00 mJ with the original, and 50.00 to 60.00 mJ with the patch.\nEvery run": {Original: runs(0.2, 0.22, 0.2, 0.21), Patched: runs(0.05, 0.05, 0.06, 0.05)},
		"The two overlap, so this can be chance.":                                                 {Original: runs(0.2, 0.22, 0.2, 0.04), Patched: runs(0.05, 0.05, 0.06, 0.05)},
		"middle one of 2 runs. They needed":                                                       {Original: runs(0.2, 0.22), Patched: runs(0.05, 0.05)},
		"Each copy ran once: run it with -runs 5":                                                 {Original: runs(0.2), Patched: runs(0.05)},
	} {
		r.Runs = r2
		out.Reset()
		if printResult(&out, r); !strings.Contains(out.String(), want) {
			t.Errorf("want %q in\n%s", want, out.String())
		}
	}
	r.Same, r.Differs, r.Source, r.Patched.JPerRequest = false, "/search?q=quiz", "package-0", 0.3
	out.Reset()
	printResult(&out, r)
	if s := out.String(); !strings.Contains(s, "WARNING: it answers /search?q=quiz differently") || !strings.Contains(s, "needs 50.0% MORE joules") || strings.Contains(s, "mock") {
		t.Errorf("got\n%s", s)
	}
}
