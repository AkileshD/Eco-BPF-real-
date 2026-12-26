package main

import (
	"math/rand/v2"
	"testing"
)

// hot and warm must do the same work per iteration, or the 70/30 split is not 70/30.
func TestSameBody(t *testing.T) {
	for _, n := range []int{0, 1, 1000} {
		if hot(n) != warm(n) {
			t.Errorf("hot(%d) != warm(%d)", n, n)
		}
	}
	if hotShare+warmShare != 10 || hotShare != 7 {
		t.Errorf("shares %d/%d, want 7/3", hotShare, warmShare)
	}
	sum := 0
	for i, p := range parts {
		sum += p.share
		if p.run(1000) != hot(1000) {
			t.Errorf("part%d does other work than hot", i+1)
		}
	}
	if sum != 100 {
		t.Errorf("the parts have %d%% of the work, want 100%%", sum)
	}
	left := 50
	if spread(rand.New(rand.NewPCG(1, 0)), func() bool { left--; return left >= 0 }) == 0 {
		t.Error("spread did no work")
	}
	round(10)
	if sink == 0 {
		t.Error("round did not update sink")
	}
}
