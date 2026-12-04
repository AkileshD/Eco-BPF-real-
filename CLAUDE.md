# CLAUDE.md — EcoBPF

Read this, then `STATE.md`, then `PLAN.md`, at the start of every session.

## What we are building
EcoBPF: a privileged Linux agent that estimates **joules per native function** system-wide.
eBPF samples stacks on the hardware CPU-cycles event, and RAPL package energy is split by cycle share.
Final-year project + paper. First review: ~2 weeks from 2026-12-03. Final review: ~4 months.

## How we work (sessioned build, never one-shot)
- One session = one entry in `PLAN.md`. Do only that session's scope. If something else is needed, add it to `PLAN.md` under "Backlog". Don't build it.
- Start of session: restate the session goal and its "Done when" in 3 lines, then work.
- End of session, always:
  1. `make check` passes (fmt, vet, tests, build for linux/amd64 and darwin).
  2. Update `STATE.md`: move the session to Done, add notes and decisions, set "Next session".
  3. If the session needs real hardware, write the exact **Victus check** commands into `STATE.md`.
  4. Commit with the message `S<n>: <summary>`.
- Ask before: adding a dependency, changing a locked decision, changing a data contract below.

## Machines
- **Mac (dev):** all userspace code, tests and the mock energy source. eBPF cannot run here.
- **GitHub CI (ubuntu, x86_64):** builds everything, including eBPF codegen. It is the source of truth for "it compiles on Linux".
- **Victus (test only, available later):** bare-metal Linux 5.15+, real RAPL and PMU. Not reachable now. Hardware sessions are finished to "CI green + mocks pass", and their Victus checks are **queued** in `STATE.md` → "Victus queue". They will be run later in one batch, with the output pasted into "Victus log". Never assume a Victus result. How to run checks: see `VICTUS.md`.

## Locked decisions (don't change without asking)
1. Userspace: **Go** + `github.com/cilium/ebpf` (`bpf2go`). The eBPF program is C (CO-RE, `vmlinux.h`).
2. Sampling: `PERF_TYPE_HARDWARE / PERF_COUNT_HW_CPU_CYCLES`, ~99 Hz per CPU, on all CPUs. Add **`ctx->sample_period`** as the weight, never 1. If cycles is unavailable, fall back to `PERF_COUNT_SW_CPU_CLOCK` and log a warning.
3. Attribution interval: **1 s** default (flag: 100 ms–5 s).
4. Stacks: user and kernel. Kernel frames count toward the user caller's *total* energy and also show as `[kernel]`.
5. Scope v1: frame-pointer binaries only (Go; C with `-fno-omit-frame-pointer`; Rust with `-C force-frame-pointers=yes`). No DWARF, no Python/Java.
6. Idle baseline: `ecobpf calibrate` (30 s idle, median watts) → `~/.config/ecobpf/calibration.json`.

## Data contracts
```c
// eBPF map key (counts: HASH key -> u64 cycles; stacks: STACK_TRACE)
struct sample_key { __u32 pid; __u32 tgid; __u64 cgroup_id; __s32 user_stack_id; __s32 kern_stack_id; };
```
```go
type EnergySource interface { ReadUJ() (uint64, error); MaxRangeUJ() uint64; Name() string } // sysfs + mock
type Sample struct { TGID, PID uint32; CgroupID uint64; User, Kernel []uint64; Weight uint64 }
type Interval struct { Start, End time.Time; EnergyUJ uint64 /* delta, wrap-fixed */; Samples []Sample }
// attrib.Attribute(iv Interval, idleW float64, sym Symbolizer) Report   <- PURE function, heavily tested
```
Attribution: `E_active = max(0, E_pkg − P_idle·Δt)`; `E(stack) = E_active · w(stack) / Σw`; roll up to function self (leaf) and total (inclusive), then to process and cgroup.
**Invariant (must be tested):** Σ self energy over all functions = E_active (±1e-9 relative).

## Built to scale and extend (applies to every session)
EcoBPF must grow from one laptop to a fleet, and new ideas must plug in without rewrites.
- **Everything swappable sits behind an interface.** Today: `EnergySource` (sysfs, mock → later: model-based for VMs, GPU/NVML), `Sampler` (eBPF → later: other events), `AttributionModel` (cycle-share → later: multi-counter), `Exporter` (table, JSON → later: Prometheus/OTel), `Symbolizer` (ELF/Go → later: DWARF, JIT). New ideas = a new implementation, not edits to the core.
- **One internal data model** (`Interval` → `Report`). Exporters, dashboard, comparison and AI features only read `Report`. They never reach into the sampler.
- **Labels, not hardcoding.** Every number carries `node`, `cgroup`, `process`, `function`, `endpoint` labels, so a fleet view is aggregation, not a redesign.
- **Config file + flags** for anything tunable (interval, frequency, enabled exporters). No magic constants scattered in code.
- **Versioned JSON API** (`/api/v1/...`) so the dashboard and future tools don't break.
- **Agent stays small and privileged; features live outside it.** Dashboard, lab mode and the AI layer talk to the API and never run as root.
- New ideas go to `PLAN.md` → "Ideas & extension points". Record which interface they plug into. Don't build them in the current session.

## Repo layout
```
cmd/ecobpf/          CLI: power | calibrate | top | energy | serve | doctor
internal/rapl/       EnergySource: sysfs + mock, wraparound
internal/bpf/        sampler.bpf.c, vmlinux.h, bpf2go generated files (committed)
internal/sampler/    loader (linux build tag) + stub (other OSes)
internal/symbol/     ELF symtab + Go pclntab, cached per binary
internal/attrib/     attribution engine (pure)
internal/export/     table, JSON API, (later) Prometheus
demo/app/            On Campus: demo college portal (Go, SQLite, server-rendered HTML; Staff Room inside)
demo/loadgen/        load generator (fake students + teacher; CLI and Staff Room)
web/                 dashboard (embedded into the binary)
scripts/doctor.sh    hardware/permission report
```

## Rules
- Linux-only code behind `//go:build linux`. A stub keeps the Mac build green.
- Generated eBPF artifacts are produced on Linux (CI job or Linux VM) and committed, so the Mac can build without clang.
- Every per-function number is an **estimate**. Never write "measured" in output, docs or comments.
- On Campus variants are compiled into the binary and picked by a registry at call time. Never load or run code at runtime (no admin-typed snippets, no plugins).
- Prefer small, readable code. Students must be able to explain every file in a review.
- Never touch RAPL or bpf code paths without a test or an explicit Victus check.
