package spare

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoRuns(t *testing.T) {
	var wg sync.WaitGroup
	var ran atomic.Int32
	for i := 0; i < 3; i++ {
		wg.Add(1)
		if !Go(func() { defer wg.Done(); ran.Add(1) }) {
			t.Fatal("dropped with idle workers")
		}
	}
	wg.Wait()
	if ran.Load() != 3 {
		t.Errorf("ran %d", ran.Load())
	}
}

// With every worker blocked and the queue full, Go drops instead of waiting; once the
// workers are free, work runs again.
func TestGoDropsWhenBehind(t *testing.T) {
	Go(func() {}) // start the pool
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(n)
	for i := 0; i < n; i++ {
		Go(func() { started.Done(); <-release })
	}
	started.Wait() // every worker is now blocked
	for i := 0; i < cap(queue); i++ {
		if !Go(func() {}) {
			t.Fatalf("dropped at %d of %d queued", i, cap(queue))
		}
	}
	start := time.Now()
	if Go(func() {}) {
		t.Error("queued past a full queue")
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Error("Go blocked")
	}
	close(release)
	done := make(chan struct{})
	for !Go(func() { close(done) }) {
		time.Sleep(time.Millisecond)
	}
	<-done
}
