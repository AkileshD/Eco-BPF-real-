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

// warnHealth warns (once each) about samples that lost their stack or were dropped.
func (v warner) warnHealth(h health) {
	if h.MissingStacks > 0 {
		v.warnOnce("missing", fmt.Sprintf("%d stacks were gone from the stack table when read; those samples count as [unknown] (shown once)", h.MissingStacks))
	}
	if h.StackErrors > 0 {
		v.warnOnce("stackerr", fmt.Sprintf("%d stack-table collisions (stack_errors); those samples lost a stack (shown once)", h.StackErrors))
	}
	if h.Dropped > 0 {
		v.warnOnce("dropped", fmt.Sprintf("%d samples dropped: the counts map was full (shown once)", h.Dropped))
	}
}
