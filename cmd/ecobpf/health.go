package main

import (
	"fmt"
	"io"

	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
)

// warner prints each warning once per run, keyed by kind.
type warner struct {
	w      io.Writer
	warned map[string]bool
}

func newWarner(w io.Writer) warner { return warner{w: w, warned: map[string]bool{}} }

func (v warner) warnOnce(key, msg string) {
	if !v.warned[key] {
		v.warned[key] = true
		fmt.Fprintf(v.w, "warn: %s\n", msg)
	}
}

// health is the sampler's health for one Read, summed over CPUs (top and energy JSON).
type health struct {
	CPUSamples    uint64 `json:"cpu_samples"` // non-idle samples, all CPUs
	Idle          uint64 `json:"idle"`
	Dropped       uint64 `json:"dropped"`
	StackErrors   uint64 `json:"stack_errors"`
	MissingStacks int    `json:"missing_stacks"`
}

func healthOf(b sampler.Batch) health {
	h := health{MissingStacks: b.MissingStacks}
	for _, c := range b.CPUs {
		h.CPUSamples += c.Samples
		h.Idle += c.Idle
		h.Dropped += c.Dropped
		h.StackErrors += c.StackErrors
	}
	return h
}

// Every busy machine loses a few stacks: two get the same place in the kernel's table, or one
// comes just when the table is cleared. That is worth a warning from this share of the samples on.
const manyLost, leastLost = 0.05, 10

// warnHealth warns (once each) about many samples without their stack, and about lost ones.
func (v warner) warnHealth(h health) {
	if lost := h.StackErrors + uint64(h.MissingStacks); lost >= leastLost && float64(lost) > manyLost*float64(h.CPUSamples) {
		v.warnOnce("stacks", fmt.Sprintf("%d of %d samples lost their stack, so that energy counts as [unknown] or [kernel] (shown once)", lost, h.CPUSamples))
	}
	if h.Dropped > 0 {
		v.warnOnce("dropped", fmt.Sprintf("%d samples dropped: the counts map was full (shown once)", h.Dropped))
	}
}
