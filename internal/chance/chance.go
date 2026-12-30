// Package chance says how far chance can move an energy estimate (S48).
//
// EcoBPF looks at every CPU about 99 times a second and splits the energy by what it finds
// there. That is a poll: a function that was found 100 times could as well have been found
// 90 or 110 times. The ± is about this and nothing else: when the same work is recorded 20
// times, about 19 of the values are off by no more than their ±. Other errors, such as cycles
// that cost more than others, are not in it.
package chance

import "math"

// Basis is what an energy estimate comes from. It adds up over stacks, processes and
// intervals, like the energy itself.
type Basis struct {
	Samples uint64 `json:"samples"`
	// Variance is the sum of the squared energies of the single samples: few big samples move
	// a value more than many small ones. Its unit is the square of the energy's.
	Variance float64 `json:"variance_j2"`
}

// Of is the basis of an energy that n samples have in equal parts. The parts of one entry of
// the sampler's map are about equal: it is one thread with one stack for one interval.
func Of(energy float64, n uint64) Basis {
	if n == 0 {
		return Basis{} // not known: recorded before the sampler counted its samples
	}
	return Basis{Samples: n, Variance: energy * energy / float64(n)}
}

// Add adds the basis of another part of the energy.
func (b *Basis) Add(x Basis) {
	b.Samples += x.Samples
	b.Variance += x.Variance
}

// In is the basis of the same energy in another unit, which is factor times as many.
func (b Basis) In(factor float64) Basis {
	return Basis{b.Samples, b.Variance * factor * factor}
}

// Equal is how many samples of one size this energy is worth: as many as there are, or fewer
// if some are bigger than others.
func (b Basis) Equal(energy float64) uint64 {
	if b.Variance == 0 {
		return b.Samples
	}
	return uint64(math.Round(energy * energy / b.Variance))
}

// Margin is the ± of a part of the energy that was split, all of it with the basis b and whole
// with the basis all. It is 0 if nobody knows how many samples there were.
//
// Chance can add a sample to the part or take one away. It can also do that to the rest, and
// then the part's share changes too, because the whole is fixed: the processor counts it. For
// n of N equal samples, that makes the well-known 1.96·√(n·(1 − n/N)) samples.
func Margin(part float64, b Basis, whole float64, all Basis) float64 {
	if all.Samples == 0 || whole <= 0 {
		return 0
	}
	share := part / whole
	variance := (1-share)*(1-share)*b.Variance + share*share*(all.Variance-b.Variance)
	// One sample more than there is. Without it, what was found once would look almost sure,
	// and what was never found completely sure (Agresti and Caffo do the same, 2000).
	variance += all.Variance / float64(all.Samples)
	return 1.96 * math.Sqrt(max(0, variance))
}

// Spread is the ± of an energy by how much it differed from one part of the time to the next:
// work that comes and goes is less sure than work that is always there. What chance does is in
// it as well, because it does that in every part. 0 if there are fewer than three parts.
//
// Each part is compared with what it would have at the same power all the time.
func Spread(joules, seconds []float64) float64 {
	n := len(joules)
	if n < 3 || n != len(seconds) {
		return 0
	}
	var all, time, squares float64
	for i, j := range joules {
		all += j
		time += seconds[i]
	}
	for i, j := range joules {
		d := j - all/time*seconds[i]
		squares += d * d
	}
	return student[min(n-1, len(student)-1)] * math.Sqrt(squares*float64(n)/float64(n-1))
}

// student is what stands in for 1.96 when a spread is known from only a few values: Student's
// t for 95%, by their number minus one.
var student = [...]float64{0, 12.71, 4.30, 3.18, 2.78, 2.57, 2.45, 2.36, 2.31, 2.26, 2.23, 2.20}

// Change is the ± of the difference between two values that have these margins, 0 if one of
// them is not known.
func Change(before, after float64) float64 {
	if before == 0 || after == 0 {
		return 0
	}
	return math.Hypot(before, after)
}
