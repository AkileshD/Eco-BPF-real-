package chance

import (
	"math"
	"math/rand/v2"
	"testing"
)

// A made-up machine: every function has a share of the cycles. One of its CPUs is almost
// idle. Its samples stand for fewer cycles, as in the kernel, which aims at 99 samples a
// second on every CPU.
var shares = []float64{0.55, 0.25, 0.12, 0.05, 0.02, 0.0095, 0.0005}

const smallWeight = 0.15 // of a sample on the almost idle CPU

// record samples one recording and returns every function's energy and basis, out of 100 J.
func record(rng *rand.Rand, samples int) (energy []float64, basis []Basis, all Basis) {
	type key struct{ function, cpu int }
	weight, count := map[key]float64{}, map[key]uint64{}
	sum := 0.0
	for i := range samples {
		k, r := key{cpu: i % 2}, rng.Float64()
		for ; k.function < len(shares)-1 && r >= shares[k.function]; k.function++ {
			r -= shares[k.function]
		}
		w := 1.0
		if k.cpu == 1 {
			w = smallWeight
		}
		weight[k] += w
		count[k]++
		sum += w
	}
	energy, basis = make([]float64, len(shares)), make([]Basis, len(shares))
	for k, w := range weight {
		e := 100 * w / sum
		energy[k.function] += e
		basis[k.function].Add(Of(e, count[k]))
		all.Add(Of(e, count[k]))
	}
	return energy, basis, all
}

// TestMarginHolds records the same work many times. The true value has to be inside the ± in
// about 19 of 20 recordings, and so has the difference between two of them.
func TestMarginHolds(t *testing.T) {
	const times = 4000
	rng := rand.New(rand.NewPCG(48, 1))
	for _, samples := range []int{200, 1000, 6000} {
		inside, same := make([]int, len(shares)), make([]int, len(shares))
		var before []float64
		var beforeMargin []float64
		for range times {
			energy, basis, all := record(rng, samples)
			margins := make([]float64, len(shares))
			for f, share := range shares {
				margins[f] = Margin(energy[f], basis[f], 100, all)
				if math.Abs(energy[f]-100*share) <= margins[f] {
					inside[f]++
				}
				if before != nil && math.Abs(energy[f]-before[f]) <= Change(beforeMargin[f], margins[f]) {
					same[f]++
				}
			}
			before, beforeMargin = energy, margins
		}
		for f, share := range shares {
			in, s := 100*float64(inside[f])/times, 100*float64(same[f])/(times-1)
			t.Logf("%4d samples, share %5.2f%%: inside the ± %.1f%%, two recordings agree %.1f%%", samples, 100*share, in, s)
			// Something rare is found three times or not at all. No single ± fits that well.
			if share*float64(samples) < 5 {
				if in < 85 || s < 92.5 {
					t.Errorf("%d samples, share %.2f%%: got %.1f%% and %.1f%%", samples, 100*share, in, s)
				}
				continue
			}
			if in < 92.5 || in > 97.5 || s < 92.5 || s > 97.5 {
				t.Errorf("%d samples, share %.2f%%: want about 95%%, got %.1f%% and %.1f%%", samples, 100*share, in, s)
			}
		}
	}
}

func TestMargin(t *testing.T) {
	near := func(got, want float64) bool { return math.Abs(got-want) < 1e-9*(1+math.Abs(want)) }
	all := Of(100, 1000) // 0.1 J for each sample
	for _, c := range []struct {
		part    float64
		samples uint64
		want    float64 // in samples
	}{
		{25, 250, 1.96 * math.Sqrt(250*0.75+1)},
		{0.1, 1, 1.96 * math.Sqrt(1*0.999+1)},
		{0, 0, 1.96},      // never seen: up to two samples of it can have been missed
		{100, 1000, 1.96}, // all there is: chance can't make it more or less
	} {
		if got := Margin(c.part, Of(c.part, c.samples), 100, all); !near(got, 0.1*c.want) {
			t.Errorf("%v J of 100 J, %d of 1000 samples: ± %v, want %v", c.part, c.samples, got, 0.1*c.want)
		}
	}
	if got := Margin(5, Basis{}, 100, Basis{}); got != 0 {
		t.Errorf("without a number of samples there is no ±, got %v", got)
	}
	// The unit does not matter, and two halves are the whole.
	half := Of(12.5, 125)
	sum := half
	sum.Add(half)
	if got, want := Margin(25e6, sum.In(1e6), 100e6, all.In(1e6)), 1e6*Margin(25, Of(25, 250), 100, all); !near(got, want) {
		t.Errorf("in µJ: %v, want %v", got, want)
	}
	if got := sum.Equal(25); got != 250 {
		t.Errorf("equal samples: worth %d, want 250", got)
	}
	uneven := Of(9, 9)
	uneven.Add(Of(1, 9))
	if got := uneven.Equal(10); uneven.Samples != 18 || got != 11 { // 10² / (9²/9 + 1²/9)
		t.Errorf("9 big and 9 small samples are worth %d equal ones, want 11", got)
	}
	if Change(3, 4) != 5 || Change(0, 4) != 0 {
		t.Error("the ± of a change is √(a² + b²), and unknown if one of them is")
	}
}
