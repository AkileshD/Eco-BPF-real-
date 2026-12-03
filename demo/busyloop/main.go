// Command busyloop burns CPU in two functions with a fixed split of work: main.hot does
// 70% of the loop iterations and main.warm 30%. It is the known workload for checking
// `ecobpf top` against `perf top` (STATE.md, Victus queue). Go keeps frame pointers by
// default, so both tools can walk its stacks.
//
//	busyloop [-duration 0] [-unit 2000000]
package main

import (
	"flag"
	"fmt"
	"os"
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

func main() {
	duration := flag.Duration("duration", 0, "stop after this long (0 = run until killed)")
	unit := flag.Int("unit", 2_000_000, "loop iterations per tenth of a round")
	flag.Parse()
	if *unit < 1 {
		fmt.Fprintln(os.Stderr, "busyloop: -unit must be >= 1")
		os.Exit(2)
	}
	fmt.Fprintf(os.Stderr, "busyloop pid %d: main.hot %d0%%, main.warm %d0%% of the work\n",
		os.Getpid(), hotShare, warmShare)
	var deadline time.Time
	if *duration > 0 {
		deadline = time.Now().Add(*duration)
	}
	for deadline.IsZero() || time.Now().Before(deadline) {
		round(*unit)
	}
	fmt.Println(sink != 0) // use sink
}
