// Command busyloop burns CPU in two functions with a fixed split of work: main.hot does
// 70% of the loop iterations and main.warm 30%. It is the known workload for checking
// `ecobpf top` against `perf top` (Victus task V5). Go keeps frame pointers by
// default, so both tools can walk its stacks.
//
// With -spread it keeps every CPU busy with six functions of 1% to 45% instead. That work is
// the same at any time, so whatever two looks at it differ by is chance (Victus task V31).
//
//	busyloop [-duration 0] [-unit 2000000] [-spread]
package main

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"time"
)

// Shares of the work per round, in tenths.
const (
	hotShare  = 7
	warmShare = 3
)

// sink keeps the results alive so the compiler cannot drop the loops.
var sink uint64

// hot and warm have the same body, so an iteration costs the same in both, and their
// cycle shares follow their iteration counts. The body is a dependent multiply-add
// chain (an LCG step): it cannot be vectorized or skipped.
//
//go:noinline
func hot(n int) uint64 {
	x := uint64(n)
	for i := 0; i < n; i++ {
		x = x*6364136223846793005 + 1442695040888963407
	}
	return x
}

//go:noinline
func warm(n int) uint64 {
	x := uint64(n)
	for i := 0; i < n; i++ {
		x = x*6364136223846793005 + 1442695040888963407
	}
	return x
}

// round runs one round of work: hotShare×unit iterations in hot, warmShare×unit in warm.
//
//go:noinline
func round(unit int) {
	sink += hot(hotShare * unit)
	sink += warm(warmShare * unit)
}

// spin is the same loop once more. It is compiled into the functions of parts, which the
// agent sees as six different functions.
func spin(n int) uint64 {
	x := uint64(n)
	for i := 0; i < n; i++ {
		x = x*6364136223846793005 + 1442695040888963407
	}
	return x
}

//go:noinline
func part1(n int) uint64 { return spin(n) }

//go:noinline
func part2(n int) uint64 { return spin(n) }

//go:noinline
func part3(n int) uint64 { return spin(n) }

//go:noinline
func part4(n int) uint64 { return spin(n) }

//go:noinline
func part5(n int) uint64 { return spin(n) }

//go:noinline
func part6(n int) uint64 { return spin(n) }

// parts are the functions of -spread and their shares of the work, in percent.
var parts = []struct {
	run   func(int) uint64
	share int
}{{part1, 1}, {part2, 3}, {part3, 6}, {part4, 15}, {part5, 30}, {part6, 45}}

// spread calls the parts in a random order, so that no pattern in it can fit the beat of the
// samples. One call takes about 0.1 ms.
func spread(r *rand.Rand, more func() bool) (sum uint64) {
	for more() {
		at := r.IntN(100)
		for _, p := range parts {
			if at -= p.share; at < 0 {
				sum += p.run(100_000)
				break
			}
		}
	}
	return sum
}

func main() {
	duration := flag.Duration("duration", 0, "stop after this long (0 = run until killed)")
	unit := flag.Int("unit", 2_000_000, "loop iterations per tenth of a round")
	every := flag.Bool("spread", false, "keep every CPU busy, with six functions of 1% to 45%")
	flag.Parse()
	if *unit < 1 {
		fmt.Fprintln(os.Stderr, "busyloop: -unit must be >= 1")
		os.Exit(2)
	}
	var deadline time.Time
	if *duration > 0 {
		deadline = time.Now().Add(*duration)
	}
	more := func() bool { return deadline.IsZero() || time.Now().Before(deadline) }
	if *every {
		fmt.Fprintf(os.Stderr, "busyloop pid %d: main.part1 to main.part6 on %d CPUs\n", os.Getpid(), runtime.GOMAXPROCS(0))
		sums := make(chan uint64)
		for i := range runtime.GOMAXPROCS(0) {
			go func() { sums <- spread(rand.New(rand.NewPCG(uint64(i), 0)), more) }()
		}
		for range runtime.GOMAXPROCS(0) {
			sink += <-sums
		}
		return
	}
	fmt.Fprintf(os.Stderr, "busyloop pid %d: main.hot %d0%%, main.warm %d0%% of the work\n",
		os.Getpid(), hotShare, warmShare)
	for more() {
		round(*unit)
	}
	fmt.Println(sink != 0) // use sink
}
