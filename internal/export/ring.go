// Package export turns attributed intervals into EcoBPF's versioned JSON API
// (/api/v1, wire types in internal/api): a ring buffer of recent intervals, pure
// window sums over it, and an http.Handler. It only reads what the collector pushed;
// it never touches the sampler or RAPL.
package export

import "sync"

// Ring is a fixed-size, thread-safe ring buffer: Push overwrites the oldest value when
// it is full. Values should not be changed after Push (readers share them).
type Ring[T any] struct {
	mu   sync.RWMutex
	buf  []T
	next int // where the next Push goes
	n    int // values held (≤ len(buf))
}

// NewRing returns a Ring that holds up to capacity values. capacity must be ≥ 1.
func NewRing[T any](capacity int) *Ring[T] {
	if capacity < 1 {
		panic("export.NewRing: capacity must be >= 1")
	}
	return &Ring[T]{buf: make([]T, capacity)}
}

// Push adds v, dropping the oldest value if the ring is full.
func (r *Ring[T]) Push(v T) {
	r.mu.Lock()
	r.buf[r.next] = v
	r.next = (r.next + 1) % len(r.buf)
	if r.n < len(r.buf) {
		r.n++
	}
	r.mu.Unlock()
}

// Change changes every value held. A copy that a reader has stays as it is, so f must not
// change what the copies share, such as the elements of a slice.
func (r *Ring[T]) Change(f func(*T)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.n {
		f(&r.buf[(r.next-1-i+len(r.buf))%len(r.buf)])
	}
}

// Snapshot returns a copy of the values held, oldest first.
func (r *Ring[T]) Snapshot() []T {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]T, 0, r.n)
	start := (r.next - r.n + len(r.buf)) % len(r.buf)
	for i := 0; i < r.n; i++ {
		out = append(out, r.buf[(start+i)%len(r.buf)])
	}
	return out
}

// Last returns the newest value, and false when the ring is empty.
func (r *Ring[T]) Last() (T, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.n == 0 {
		var zero T
		return zero, false
	}
	return r.buf[(r.next-1+len(r.buf))%len(r.buf)], true
}

// Len returns the number of values held.
func (r *Ring[T]) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.n
}

// Cap returns the capacity.
func (r *Ring[T]) Cap() int { return len(r.buf) }
