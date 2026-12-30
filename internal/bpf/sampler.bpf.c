//go:build ignore

// SPDX-License-Identifier: GPL-2.0
//
// EcoBPF sampler. Runs on every sample of a per-CPU perf event (CPU cycles, or
// cpu-clock as a fallback) and adds the event's sample_period, and one sample, to the
// counters of its key: (thread, process, cgroup, user stack, kernel stack). Userspace
// reads and clears them once per attribution interval.
//
// With `serve -requests`, a second program notes which request each goroutine of a Go web
// server works for, and the samples carry it: see "Requests" below. With `serve -xray`, a
// third one notes when its answer is out, and the samples say how long before or after that
// they were taken: see "The X-ray".
//
// Build: `go generate ./internal/bpf` (bpf2go, Linux + clang only). See gen.go.

// The pinned 6.19 vmlinux.h has a few anonymous struct members (the kernel builds with
// -fms-extensions). Clang warns that they "declare nothing"; none are used here.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wmissing-declarations"
#include "vmlinux.h"
#pragma clang diagnostic pop
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_core_read.h>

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
	__u32 tag;            // the request, a key of `requests`; 0 = not known
	__u32 step;           // when in that request (serve -xray), see step_of; 0 = not known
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

// sample counts one sample for the running thread. tag says which request it served, step when.
static __always_inline int sample(struct bpf_perf_event_data *ctx, __u32 tgid, __u32 tag, __u32 step)
{
	__u32 zero = 0;
	struct cpu_stats *st = bpf_map_lookup_elem(&stats, &zero);
	if (!st)
		return 0; // cannot happen for an array map; keeps the verifier happy

	struct sample_key key = {};
	key.pid = (__u32)bpf_get_current_pid_tgid();
	key.tgid = tgid;
	key.tag = tag;
	key.step = step;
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

SEC("perf_event")
int on_sample(struct bpf_perf_event_data *ctx)
{
	return sample(ctx, bpf_get_current_pid_tgid() >> 32, 0, 0);
}

// ---- Requests (serve -requests) ----
//
// Every request of every Go web server passes through one function,
// net/http.serverHandler.ServeHTTP. on_request runs at its start: it reads the request's
// method, host and path, and notes them for the goroutine that runs it. When a sample
// comes, on_sample_requests looks up which goroutine it interrupted.
//
// Both only read the server's memory. No header, query string or body is read, and parts
// of the path that look like a number or a secret are cut out here already.

#define MAX_SERVERS 1024
#define MAX_GOROUTINES 16384
#define MAX_REQUESTS 1024   // different (server, method, host, path) per interval
#define TAG_OTHER 1         // the tag of a request that did not fit into `requests`
#define METHOD_LEN 8
#define HOST_LEN 64
#define PATH_LEN 128        // a power of 2; longer paths are cut
#define ID '#'              // stands for a cut-out part; shown as {id}

// The newest thing that happened to a request: it began, or its answer was out.
struct moment {
	__u64 at;           // in ns
	__u32 tag;          // which request
	__u32 answered;     // 0, or STEP_ANSWERED
};

// Where things are in the memory of one Go server. This differs from one Go version to
// the next, so userspace finds out (internal/gohttp).
struct go_server {
	__u32 number;       // one for each process; a tgid can be used again
	__s32 tls;          // the pointer to g, the running goroutine, from the FS register on
	__u32 thread;       // g.m: the thread it runs on
	__u32 curg;         // m.curg: that thread's goroutine, also while it runs the Go runtime
	__u32 goid;         // g.goid: the goroutine's number, never used twice
	__u32 parent;       // g.parentGoid: the number of the one that started it; 0 = none here
	__u32 xray;         // 1 = on_answer watches it too
	__u32 zero;
	struct moment last; // the newest of all its requests; only this program changes it
};

struct goroutine {
	__u64 goid;
	__u32 server;       // go_server.number
	__u32 zero;
};

struct serving {
	__u64 req;          // address of the *http.Request
	struct moment last;
	__u32 connection;   // 1 = an HTTP/2 connection, with its newest request
	__u32 zero;
};

struct web_request { // `struct request` is the kernel's own
	__u64 count;        // requests since userspace read this last
	__u32 tgid;
	__u32 zero;
	char method[METHOD_LEN];
	char host[HOST_LEN];
	char path[PATH_LEN];
};

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, MAX_SERVERS);
	__type(key, __u32); // tgid
	__type(value, struct go_server);
} servers SEC(".maps");

// Nobody tells us when a goroutine ends, so this drops the ones not used for longest.
struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, MAX_GOROUTINES);
	__type(key, struct goroutine);
	__type(value, struct serving);
} goroutines SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, MAX_REQUESTS);
	__type(key, __u32); // tag: a hash of the request without its count
	__type(value, struct web_request);
} requests SEC(".maps");

typedef __u64 __attribute__((__may_alias__)) any_word; // 8 bytes of anything

// read_word reads 8 bytes of the running program. What can't be read is 0.
static __always_inline __u64 read_word(__u64 at)
{
	__u64 v = 0;
	bpf_probe_read_user(&v, sizeof(v), (void *)at);
	return v;
}

// running_goroutine finds the g of the current thread's goroutine. While a thread runs the Go
// runtime on its own stack, its register points to a helper without a number, so this goes
// through m.curg, which stays the same. Without a goroutine, all that is read from it is 0.
static __always_inline __u64 running_goroutine(const struct go_server *s)
{
	struct task_struct *task = (struct task_struct *)bpf_get_current_task();
	__u64 g = read_word(BPF_CORE_READ(task, thread.fsbase) + s->tls);
	return read_word(read_word(g + s->thread) + s->curg);
}

// parent_of is the number of the goroutine that started g, or 0 if that is not known.
static __always_inline __u64 parent_of(const struct go_server *s, __u64 g)
{
	return s->parent ? read_word(g + s->parent) : 0;
}

// ---- The X-ray (serve -xray) ----
//
// It shows when in a request the energy goes, and how much of it after the answer. A sample
// gets a step, which is the time since its request began, or since the answer was out:
// on_answer runs at that point. Many requests together make the picture.
//
// Work that goes on after the answer mostly runs on another goroutine, and nothing says for
// which request. Such a sample gets the last request that began or was answered in its server,
// and STEP_BESIDE to say so: it was at that time, and it can be for another one.

// Must match attrib.Step.
#define STEP_ANSWERED 0x100 // the time since the answer; without it, since the request began
#define STEP_BESIDE 0x200

// step_of is the time since a moment as a small number: 1 is the first 0.1 ms, 2 goes up to
// 0.2 ms, 3 up to 0.4 ms, and so on, always twice as far.
static __always_inline __u32 step_of(const struct moment *m)
{
	__u64 now = bpf_ktime_get_ns();
	__u64 time = now > m->at ? (now - m->at) / 100000 : 0; // in 0.1 ms
	__u32 step = 1 + m->answered;
	for (int bits = 32; bits; bits /= 2) { // adds the number of binary digits that time has
		if (time >> bits) {
			time >>= bits;
			step += bits;
		}
	}
	return step + time; // what is left is 0 or 1
}

SEC("perf_event")
int on_sample_requests(struct bpf_perf_event_data *ctx)
{
	__u32 tgid = bpf_get_current_pid_tgid() >> 32, tag = 0, step = 0;
	struct go_server *s = bpf_map_lookup_elem(&servers, &tgid);
	if (s) {
		__u64 g = running_goroutine(s);
		struct goroutine key = { .goid = read_word(g + s->goid), .server = s->number };
		struct serving *r = bpf_map_lookup_elem(&goroutines, &key);
		if (!r) { // it may be a helper of an HTTP/2 connection, such as the one that encrypts
			key.goid = parent_of(s, g);
			r = bpf_map_lookup_elem(&goroutines, &key);
			if (r && !r->connection)
				r = 0;
		}
		if (r) {
			tag = r->last.tag;
			if (s->xray)
				step = step_of(&r->last);
		} else if (s->xray && s->last.tag) {
			tag = s->last.tag;
			step = step_of(&s->last) | STEP_BESIDE;
		}
	}
	return sample(ctx, tgid, tag, step);
}

// on_answer runs where a server is done with an answer (internal/gohttp knows where that is),
// on the goroutine of the request.
SEC("uprobe")
int on_answer(struct pt_regs *ctx)
{
	__u32 tgid = bpf_get_current_pid_tgid() >> 32;
	struct go_server *s = bpf_map_lookup_elem(&servers, &tgid);
	if (!s)
		return 0;
	__u64 g = running_goroutine(s);
	struct goroutine key = { .goid = read_word(g + s->goid), .server = s->number };
	struct serving *r = bpf_map_lookup_elem(&goroutines, &key);
	if (!r || r->last.answered)
		return 0;
	r->last.at = bpf_ktime_get_ns();
	r->last.answered = STEP_ANSWERED;
	s->last = r->last;

	key.goid = parent_of(s, g);
	struct serving *c = bpf_map_lookup_elem(&goroutines, &key);
	if (c && c->connection && c->req == r->req) // no newer request on that HTTP/2 connection
		c->last = r->last;
	return 0;
}

// The verifier follows every branch, and a loop over 128 characters behind (or with) a few of
// them has too many ways through. So there are none from here to the end of clean_path: a
// comparison is a number, 0 or 1, and pick multiplies with it. (With masks of all bits or none
// instead, newer kernels look at both cases separately, which is the same as a branch.)
#ifndef barrier_var // older libbpf
#define barrier_var(var) asm volatile("" : "+r"(var))
#endif
static __always_inline __u64 is_less(__u64 a, __u64 b) // for numbers below 2^63
{
	__u64 less = a - b;
	barrier_var(less); // or the compiler finds out what this is, and makes a branch of it
	less >>= 63;
	barrier_var(less);
	return less;
}
static __always_inline __u64 is_equal(__u64 a, __u64 b) { return is_less(a ^ b, 1); }

// pick is yes ? a : b.
static __always_inline __u64 pick(__u64 yes, __u64 a, __u64 b) { return yes * a + (1 - yes) * b; }

// read_string copies a Go string, which is an address and a length, into size bytes; size is
// a power of 2. The last one stays 0. If the string is longer, a * ends it. It returns how
// many bytes it has copied.
static __always_inline __u64 read_string(char *to, __u32 size, __u64 at)
{
	__u64 length = read_word(at + 8), longer = is_less(size - 1, length);
	__u64 n = pick(longer, size - 1, length) & (size - 1); // the & is for the verifier
	bpf_probe_read_user(to, n, (void *)read_word(at));
	to[size - 2] = pick(longer, '*', to[size - 2]);
	return n;
}

// clean_path cuts out the parts of a path that name one person, order or secret. A part
// becomes ID if it has only digits, at least 3 digits, or more than 32 characters. The result
// is never longer, so it is written over the path while that is read. After n characters there
// are only zeros. Most paths are short, so it looks now and then whether it is done: three
// more branches are fine.
#define DONE(i) (i % 32 == 0 && i > n)
static __always_inline void clean_path(char *path, __u64 n)
{
	__u64 out = 0;                // where the next character goes
	__u64 part = 0;               // where the current part starts
	__u64 digits = 0, length = 0; // of the current part
	for (__u64 i = 0; i < PATH_LEN && !DONE(i); i++) {
		__u64 c = (__u8)path[i];
		__u64 ends = is_equal(c, '/') | is_equal(c, 0);
		__u64 cut = ends & (is_less(2, digits) | is_less(32, length) | (is_equal(digits, length) & is_less(0, digits)));

		// To cut a part out, put ID where it began, and go on right after that.
		char *first = &path[part & (PATH_LEN - 1)];
		*first = pick(cut, ID, *first);
		out = pick(cut, part + 1, out);
		path[out & (PATH_LEN - 1)] = c;
		out += 1 - is_equal(c, 0);

		part = pick(ends, out, part);
		digits = pick(ends, 0, digits + is_less((c - '0') & 0xff, 10));
		length = pick(ends, 0, length + 1);
	}
	for (__u64 i = 0; i < PATH_LEN && !DONE(i); i++)
		path[i] *= is_less(i, out); // clears what is left behind the end
}

SEC("uprobe")
int on_request(struct pt_regs *ctx)
{
	__u32 tgid = bpf_get_current_pid_tgid() >> 32;
	struct go_server *s = bpf_map_lookup_elem(&servers, &tgid);
	if (!s)
		return 0;
	__u64 g = running_goroutine(s);
	struct goroutine key = { .goid = read_word(g + s->goid), .server = s->number };
	if (!key.goid)
		return 0;

	// func (sh serverHandler) ServeHTTP(rw ResponseWriter, req *Request): Go passes sh in
	// AX, rw in BX and CX, and req in DI.
	__u64 req = ctx->di;
	// net/http.Request: Method at 0, URL at 16, ProtoMajor at 40, Host at 128.
	// net/url.URL: Path at 56. The same since Go 1.8; a test checks it.
	struct web_request r = { .count = 1, .tgid = tgid };
	read_string(r.method, METHOD_LEN, req);
	read_string(r.host, HOST_LEN, req + 128);
	clean_path(r.path, read_string(r.path, PATH_LEN, read_word(req + 16) + 56));

	// The tag is a hash (FNV-1a) of everything but the count.
	__u64 hash = 0xcbf29ce484222325;
	any_word *word = (any_word *)&r;
	for (int i = 1; i < sizeof(r) / 8; i++)
		hash = (hash ^ word[i]) * 0x100000001b3;
	__u32 tag = hash ^ (hash >> 32);
	if (tag <= TAG_OTHER)
		tag = TAG_OTHER + 1;

	// Go starts a function again after it has made its stack larger. That is the same request.
	struct serving *before = bpf_map_lookup_elem(&goroutines, &key);
	if (before && before->req == req && before->last.tag == tag && !before->last.answered)
		return 0;

	struct web_request *known = bpf_map_lookup_elem(&requests, &tag);
	if (!known && bpf_map_update_elem(&requests, &tag, &r, BPF_NOEXIST) != 0) {
		known = bpf_map_lookup_elem(&requests, &tag); // another CPU may have been faster
		if (!known)
			tag = TAG_OTHER;
	}
	if (known)
		__sync_fetch_and_add(&known->count, 1);

	struct serving now = { .req = req, .last = { .at = bpf_ktime_get_ns(), .tag = tag } };
	s->last = now.last;
	bpf_map_update_elem(&goroutines, &key, &now, BPF_ANY);
	key.goid = parent_of(s, g);
	if (key.goid && read_word(req + 40) == 2) {
		// HTTP/2 runs each request in its own goroutine. The one that started it holds the
		// connection: it, and helpers it starts, read, encrypt and send for all of them.
		now.connection = 1;
		bpf_map_update_elem(&goroutines, &key, &now, BPF_ANY);
	}
	return 0;
}

// bpf_get_stackid is GPL-only, so the program must declare a GPL-compatible license.
char LICENSE[] SEC("license") = "GPL";
