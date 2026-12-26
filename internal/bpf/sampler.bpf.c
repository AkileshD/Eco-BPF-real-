//go:build ignore

// SPDX-License-Identifier: GPL-2.0
//
// EcoBPF sampler. Runs on every sample of a per-CPU perf event (CPU cycles, or
// cpu-clock as a fallback) and adds the event's sample_period, and one sample, to the
// counters of its key: (thread, process, cgroup, user stack, kernel stack). Userspace
// reads and clears them once per attribution interval.
//
// Build: `go generate ./internal/bpf` (bpf2go, Linux + clang only). See gen.go.

// The pinned 6.19 vmlinux.h has a few anonymous struct members (the kernel builds with
// -fms-extensions). Clang warns that they "declare nothing"; none are used here.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wmissing-declarations"
#include "vmlinux.h"
#pragma clang diagnostic pop
#include <bpf/bpf_helpers.h>

// Deepest stack bpf_get_stackid stores (the kernel's default perf_event_max_stack).
#define MAX_STACK_DEPTH 127
// Distinct keys per interval. ~99 Hz x CPUs x interval; 16384 leaves room for
// 5 s intervals on 32 CPUs even if every sample had a new key.
#define MAX_KEYS 16384
#define MAX_STACKS 16384

#define EEXIST 17

// Data contract (CLAUDE.md). Must match attrib.Sample's source fields.
struct sample_key {
	__u32 pid;            // thread id (kernel "pid")
	__u32 tgid;           // process id (kernel "tgid")
	__u64 cgroup_id;      // cgroup v2 id of the thread
	__s32 user_stack_id;  // id in `stacks`, or a negative errno
	__s32 kern_stack_id;  // id in `stacks`, or a negative errno
};

// What a key adds up. The cycles split the energy; the number of samples says how sure
// that split is (internal/chance).
struct sample_value {
	__u64 cycles;   // summed sample_period (cycles, or ns for cpu-clock)
	__u64 samples;  // how many samples that was
};

// Per-CPU running totals. Userspace takes the difference between two reads.
struct cpu_stats {
	__u64 samples;       // non-idle samples counted
	__u64 weight;        // sum of sample_period over those samples
	__u64 idle;          // samples that hit the idle task (pid 0), skipped
	__u64 dropped;       // samples lost because `counts` was full
	__u64 stack_errors;  // stack ids that failed (-EEXIST: stack table bucket taken)
};

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, MAX_KEYS);
	__type(key, struct sample_key);
	__type(value, struct sample_value);
} counts SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_STACK_TRACE);
	__uint(max_entries, MAX_STACKS);
	__uint(key_size, sizeof(__u32));
	__uint(value_size, MAX_STACK_DEPTH * sizeof(__u64));
} stacks SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
	__uint(max_entries, 1);
	__type(key, __u32);
	__type(value, struct cpu_stats);
} stats SEC(".maps");

SEC("perf_event")
int on_sample(struct bpf_perf_event_data *ctx)
{
	__u32 zero = 0;
	struct cpu_stats *st = bpf_map_lookup_elem(&stats, &zero);
	if (!st)
		return 0; // cannot happen for an array map; keeps the verifier happy

	__u64 id = bpf_get_current_pid_tgid();
	struct sample_key key = {};
	key.pid = (__u32)id;
	key.tgid = id >> 32;
	if (key.pid == 0) { // the idle task: no work to attribute
		st->idle++;
		return 0;
	}
	key.cgroup_id = bpf_get_current_cgroup_id();
	key.kern_stack_id = bpf_get_stackid(ctx, &stacks, 0);
	key.user_stack_id = bpf_get_stackid(ctx, &stacks, BPF_F_USER_STACK);
	if (key.kern_stack_id == -EEXIST || key.user_stack_id == -EEXIST)
		st->stack_errors++;

	// sample_period is the number of events this sample stands for (locked decision 2).
	struct sample_value one = { .cycles = ctx->sample_period, .samples = 1 };
	struct sample_value *v = bpf_map_lookup_elem(&counts, &key);
	if (!v && bpf_map_update_elem(&counts, &key, &one, BPF_NOEXIST) != 0) {
		// Another CPU may have inserted the same key just now; try to add once more.
		v = bpf_map_lookup_elem(&counts, &key);
		if (!v) {
			st->dropped++;
			return 0;
		}
	}
	if (v) {
		__sync_fetch_and_add(&v->cycles, one.cycles);
		__sync_fetch_and_add(&v->samples, one.samples);
	}
	// The perf program runs in NMI context, one at a time per CPU, so plain
	// increments on this CPU's slot are safe.
	st->samples++;
	st->weight += one.cycles;
	return 0;
}

// bpf_get_stackid is GPL-only, so the program must declare a GPL-compatible license.
char LICENSE[] SEC("license") = "GPL";
