// Package spare runs the energy-redundant versions' extra work on spare cores, after
// the request is answered: a fixed pool of background workers, one per core.
//
// Go never blocks: when every worker is busy and the queue is full, the work is
// dropped. So the user's answer is never slowed by the waste, and the waste is capped
// at "every core busy" instead of piling up without end under heavy traffic.
//
// EcoBPF names a sample by its frames, and a worker's stack does not hold the variant
// that queued the work. So the work is always a named, //go:noinline helper called
// from the queued closure; the variant lists it in variant.Variant.Helpers, and
// Compare adds its energy to the variant's.
package spare

import (
	"runtime"
	"sync"
)

var (
	once  sync.Once
	queue chan func()
	n     int // workers
)

func start() {
	n = runtime.GOMAXPROCS(0)
	queue = make(chan func(), 4*n)
	for i := 0; i < n; i++ {
		go func() {
			for fn := range queue {
				fn()
			}
		}()
	}
}

// Go queues fn for a background worker and returns at once. It reports false, and
// drops fn, when the workers are behind.
func Go(fn func()) bool {
	once.Do(start)
	select {
	case queue <- fn:
		return true
	default:
		return false
	}
}
