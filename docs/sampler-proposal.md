# Proposal: what else the sampler could record

_S27, 2026-12-23 (Mac). The owner answered on 2026-12-26 (last column). Part 1 is S48, part 2 is S34, part 3 is S35 (yes on 2026-12-30)._

Six ideas on the list need more than the sampler records today. Together they need **one** change to the data contract: a sample can also say for whom the work was done, and each stack gets three more counters. CPU cycles stay the only thing that splits the joules, so the parts still add up to the active energy. Everything except part 1 is off until someone switches it on.

| | Part | What you would see | I suggest | Your answer |
|---|---|---|---|---|
| 1 | **Sample count** (idea 28) | `4.2 ± 0.3 J` instead of `4.2 J` | **Yes.** One more counter, and it shows when a difference is only chance | **Yes** |
| 2 | **Request tags** (idea 23, S34) | Caddy's joules by site and path, without changing Caddy | **Yes.** It fits the theme best: "a server you didn't build" | **Yes** |
| 3 | **Request X-ray** (idea 23, S35) | When during a request the energy goes, and how much after the answer | **Yes,** once 2 works | **Yes** |
| 4 | **Query to caller** (idea 17, S41) | Postgres's joules charged to the app function that sent the query | **Later,** after 2 | Not now |
| 5 | **Cache misses** (idea 19, S43) | Why a function costs more next to a noisy neighbour | **Later.** The extra joules show without it; this adds the reason. Only on the Victus | Not now |
| 6 | **Wake-ups** (idea 18, S42) | Who keeps waking an idle CPU | **Last, or no.** In a Go program it finds the program, not the function | Not now |

A "no" takes that part's fields out of the change below.

## The change to the data contract

```c
struct sample_key {
	__u32 pid; __u32 tgid; __u64 cgroup_id; __s32 user_stack_id; __s32 kern_stack_id; // as today
	__u32 tag;       // parts 2 and 4: for whom; a row in a table of requests or callers, 0 = not known (built in S34)
	__u32 step;      // part 3: time since the request began, or since its answer; 0 = no request (built in S35)
};
struct sample_value { // today only the cycles
	__u64 cycles;
	__u64 misses;    // part 5
	__u32 samples;   // part 1 (built in S48)
	__u32 wakeups;   // part 6
};
```

- Go's `Sample` gets the same new fields. `attrib.Attribute` and its invariant stay as they are.
- `/api/v1` gains keys, and one route for requests. Nothing is renamed or dropped.
- The map's entries grow from about 0.5 to 0.9 MB. There are 16,384 places, and a sample fills at most one: the Victus's 12 CPUs at 99 Hz make 1,188 a second.
- The locked decisions stay: CPU cycles, 99 Hz, frame pointers.

## Part by part

**1. Sample count.** Small numbers move by chance. Four busy CPUs give about 4,000 samples in 10 s. A function with 10% of them has 400, so chance alone moves its joules by about 5%. We can't show that today, because the map keeps only the summed cycles. S20 met the problem: two recordings of the same version differ by up to 10% for one function. Cost: one addition per sample.

_Built in S48 (`internal/chance`). In the cloud, 14 and 6 of 180 values of work that never changes were outside their ±, where chance predicts 9. A real server varies more than its ±, because its requests differ from second to second._

**2. Request tags.** Every request to a Go web server passes through one function, `net/http.serverHandler.ServeHTTP`. A probe there reads the method, host and path and remembers them for that goroutine; a second probe marks the end of the answer. Every sample then looks up its goroutine, or the one that started it. That covers Caddy and any other Go `net/http` server, with HTTP/1 and HTTP/2. Switch: `serve -requests`.
- **Risk: EcoBPF would no longer only watch.** A probe is a breakpoint that the kernel writes into the running server's code and removes when the agent stops. At a function's start that is safe for Go. The usual probe for a function's end can crash Go programs [1], so we would never use it.
- **Risk: Go's inner data moves between versions.** The agent needs a small table of positions per Go version. For a version it doesn't know, it shows no tags rather than wrong ones.
- **Privacy:** hosts and paths say what people look at. Query strings, headers and bodies are never read, and numbers in a path become `{id}`.
- **Too many paths:** a bot can ask for thousands of made-up ones. The table is limited, and the rest counts as "other".
- **Cost:** two probes per request. A kernel developer's benchmark gives about 1.4 µs for one [2], so 5,000 requests a second would take about 1.4% of one core. S34 has to check that.
- **Limits:** one request alone has no number: at 99 samples a second, most requests get none. It works for a type of request over many seconds. Work handed to a fixed pool of goroutines gets no tag. HTTP/3 and servers in other languages need their own probes.

_Built in S34 (`serve -requests`, `ecobpf requests`; the README has an example). Three things are simpler than written above:_
- _One probe per request is enough, at its start: the next request of a goroutine replaces the last one. Part 3 would need the second probe._
- _Work in goroutines that a handler starts counts for no page. It can go on after the answer, while the connection already serves the next page. Only the helpers of an HTTP/2 connection are followed to it, which Go allows since version 1.21._
- _The positions for Go 1.17 to 1.27 are 5 lines (`internal/gohttp`), read from real builds of 17 versions._

_In the cloud (mock watts), with Caddy 2.6.2 and 2.11.9 on kernels 7.0 and 6.8:_
- _Three sites behind one Caddy each got their own rows, and the rows add up to Caddy's energy. 16 to 18% of it belongs to no page._
- _Each of 1,000 requests was counted exactly once, over HTTP/1.1 and HTTP/2._
- _A page of On Campus has 1.01 to 1.19 times the energy of its handler: the page also has what is around the handler, such as reading the request._
- _A probe costs 4 µs per request on one machine and 15 µs on the other, 2 to 6 µs of it our own program. That is more than expected above: 5,000 requests a second would take 2 to 8% of one core. V32 measures it on the Victus._

**3. Request X-ray.** Part 2 knows when a request began, so a sample can carry the time since then, in steps that double (0.1 ms, 0.2 ms, 0.4 ms, ...). After the answer a second count starts. Added up over many requests, that shows how much energy goes before and after the answer. It needs no more probes. For work in a pool, such as On Campus's Prefetch, we would know how much (`ecobpf ghosts` already names it) but not when.

_Built in S35 (`serve -xray`, `ecobpf xray`; the README has an example). What differs from the text above:_
- _It does need a second probe, because part 2 was built with only one. It sits where an answer is out: for HTTP/1 right after the last bytes were sent, for HTTP/2 when the handler is done, just before the last 4 KB at most. Without `-xray` it is not loaded._
- _Work in a pool is lined up by time: such a sample gets the last request that began or was answered in that server. So Prefetch's guesses do have a "when". With many requests at once, that request can be the wrong one, so this work never counts as the energy of a page, and the view marks it._

_In the cloud, with servers built by 10 Go versions from 1.17 to 1.27, on kernels 7.0 and 6.8:_
- _Pages with 8 ms of work, asked for 60 times: of these 480 ms, 479 to 491 ms landed where they belong (before the answer, after it, or on a helper that the handler waits for), over HTTP/1.1 and HTTP/2, in 132 of 132 cases._
- _The energy per page is the same with and without the X-ray, and each of 1,000 requests to Caddy was still counted once._
- _With Prefetch, 11 to 15% of a search's energy is `search.prefetchGuess` after the answer. With Optimized, none is On Campus's own. (2,000 searches each, mock watts.)_
- _The second probe costs 3 to 7 µs per request, 0.4 to 1.4 µs of it our own program. V35 measures it on the Victus._

**4. Query to caller.** When the app sends a query, a probe in the kernel's TCP code notes which function sent it. When Postgres reads that message, its work belongs to that caller until it reads the next one. Postgres has one process per connection, which keeps this simple. It uses part 2's `tag`. Cost: a short program for every TCP message on the machine. Limits: both programs on the same machine, and no Unix sockets at first.

**5. Cache misses.** A second hardware counter samples cache misses the way the first one samples cycles. Cost: about as much as sampling at 198 Hz instead of 99; V16 tries 199 Hz, so the Victus will tell us. Most virtual machines, and so our cloud tests, have no such counter. Later it could improve the split for functions that mostly wait for memory (a new `AttributionModel`).

**6. Wake-ups.** A probe on the kernel's scheduler notes which sleeping thread wakes an idle CPU, and where it slept. A test on the Victus gives the joules per wake-up (a timer at several rates, against RAPL). Cost: the scheduler can switch more than a million times a second [3], so the program must leave at once unless the CPU was idle. Limit: a Go program sleeps inside its runtime, so all its wake-ups point there.

## If you say yes

1. The contract change with the sample count, on the Mac. The cloud runs it (cpu-clock, mock watts); V5 and V16's overhead part then run again on the Victus.
2. Request tags. The plan puts S34 on the Victus, but probes work in the cloud too. So the Mac can build them, and the Victus checks the overhead and the real joules.
3. The X-ray, then query to caller, then the rest, each in its own session.

If time runs short, 1 and 2 are the ones to keep.

## Who did what before

| Work | What it does | What would be different here |
|---|---|---|
| Power Containers, ASPLOS 2013 [4] | Energy per request, built into Linux 2.6.30. It follows a request through processes, so MySQL's work is charged to the web request behind it | It can't follow user-level threads, which it calls "an important limitation". Go's goroutines are such threads. It gives requests, not the functions in them |
| request-energy-ebpf, Green Coding [5] | A small eBPF experiment that adds an energy header to HTTP/1 answers | It follows threads, not goroutines, and its README rules out work that moves between threads |
| OpenTelemetry's eBPF instrumentation [6] | Follows Go requests through goroutines, with the same kind of probes | It gives times, not joules |
| ALEA, PACT 2015 [7] | Energy per basic block, with confidence intervals | Part 1 is the same idea for a whole system |
| DBJoules, 2023 [8] | Compares the energy of queries in four databases | Part 4 charges it to the function that asked |

A short search found no tool that gives joules per site **and** per function for a Go server that nobody changed. **Novelty to be checked.** Power Containers belongs in the paper's related work, whatever you answer here.

## Sources
1. Go issue 22008, "ebpf uretprobe support": https://github.com/golang/go/issues/22008
2. Benchmark in a kernel commit message (2021): https://github.molgen.mpg.de/mariux64/linux/commit/d41bc48bfab2076f7db88d079a3a3203dd9c4a54.patch
3. Manual page of `offcputime`: https://manpages.ubuntu.com/manpages/noble/man8/offcputime-bpfcc.8.html
4. Shen et al., "Power Containers": https://www.cs.rochester.edu/u/kshen/papers/asplos2013.pdf
5. https://github.com/green-coding-solutions/request-energy-ebpf
6. https://opentelemetry.io/docs/zero-code/obi/, and how it follows goroutines: https://speakerdeck.com/mtanda/obi-deep-dive-en
7. Mukhanov et al., "ALEA": https://arxiv.org/abs/1504.00825
8. "DBJoules": https://arxiv.org/abs/2311.08961
