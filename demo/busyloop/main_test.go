package main

import "testing"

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
	round(10)
	if sink == 0 {
		t.Error("round did not update sink")
	}
}
