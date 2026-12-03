# PLAN.md — sessioned build plan

Two tracks run side by side:
- **U = userspace** (Mac-only, fully testable with mocks)
- **K = kernel/hardware** (needs CI + a Victus check)

The Victus isn't reachable yet. K sessions are finished to "CI green + mocks pass", and their Victus checks go into `STATE.md` → "Victus queue". They will run later in one batch, and any bugs found become fix sessions.

| S | Track | Milestone | Scope | Done when | Victus check |
|---|---|---|---|---|---|
| S1 | U | M0 | go.mod, layout, Makefile (`check`, `build`, `test`), CI workflow (linux+darwin build, tests), README stub | CI green on first push | — |
| S2 | U | M0 | `rapl` package: EnergySource interface, mock (configurable watts + forced wraparound), wraparound math + tests; `scripts/doctor.sh` + `ecobpf doctor` | Tests cover wrap, zero delta, reset; doctor runs on Mac (reports "no RAPL") | `make doctor` → paste |
| S3 | K | M1 | sysfs EnergySource (package domain, discovered at runtime); `ecobpf power` (W every 1 s); `ecobpf calibrate` | Mock-backed tests pass | `sudo ecobpf power` idle vs `stress-ng --cpu 0`; `sudo ecobpf calibrate` |
| S4 | U | M3 | `attrib` engine (pure) + table-driven tests: sum invariant, idle > pkg, Σw=0, single stack, kernel frames, self vs total | Invariant test passes; ≥90% coverage on `attrib` | — |
| S5 | K | M2 | `sampler.bpf.c` (cycles, per CPU, sample_period weight, cgroup id, user+kernel stacks); CI job runs bpf2go and commits/uploads artifacts; Linux loader + darwin stub | CI builds the bpf object; Mac builds with the stub | `sudo ecobpf top --raw` shows non-zero counts on all CPUs; also try the cpu-clock fallback |
| S6 | U | M2 | `symbol` package: ELF symtab + Go pclntab, per-binary cache, `/proc/<pid>/maps` handling; tests on a built Go test binary | Known function names resolve in tests | — |
| S7 | K | M2 | `ecobpf top`: wire sampler + symbolizer, top-N functions by cycles | Runs end-to-end against mocks on Linux CI | `sudo ecobpf top` vs `sudo perf top` on a busy-loop test binary: same top functions |
| S8 | U | M4 | Demo app: Go HTTP, endpoints `/hash` `/sort` `/resize` (+ `/report`, `/io` later); loadgen: N users, "hit endpoint X N times" | Runs on Mac; loadgen prints req/s | — |
| S9 | K | M3 | `ecobpf energy`: sampler + RAPL + attrib per interval; table + `--json` | Invariant checked at runtime (warn if violated) | Run demo + loadgen, then `sudo ecobpf energy --pid <demo>`: distinct joules per handler; sums ≈ active energy |
| S10 | U | M5 | `serve`: JSON API (`/api/intervals`, `/api/functions`, `/api/endpoints`, `/api/flame`) + ring buffer of last N intervals; mock-driven mode for Mac | API returns mock data on Mac | — |
| S11 | U | M5 | Dashboard: live table, endpoint view, flamegraph (embedded static page) | Works against the mock API on Mac | `sudo ecobpf serve` + loadgen, open the dashboard |
| S12 | K | M4 | Endpoint attribution: find the handler frame in sampled stacks (no thread tagging) | Unit tests with synthetic stacks | Per-endpoint joules visible in the dashboard |
| S13 | — | Review | README quickstart, demo script, fallback screen recording, slide numbers | Demo runs twice in a row on the Victus | Full demo run |

**Suggested order:** S1 → S2 → (S3 ∥ S4) → (S5 ∥ S6) → S7 → (S8 ∥ S9) → S10 → S11 → S12 → S13
(∥ = do the U session while the K session waits on Victus results.)

**Design direction (discuss before S11):** minimal, tool-like and professional, in the spirit of perf, htop and Grafana panels. Dense tables, monospace numbers, one accent color, light and dark themes. No card boxes, glassmorphism, gradients, heavy shadows or generic AI-dashboard look.

## After the first review (not now)
Prometheus/OTel export · per-cgroup/service view · multi-counter model (SmartWatts-style) · overhead study (rate-independence) · controlled-workload validation vs perf/turbostat · lab mode + sandbox · AI suggest→verify loop · paper.

## Ideas & extension points
Every future idea must name the interface it plugs into. If it needs a new one, propose it first.

| Idea | Plugs into | Notes |
|---|---|---|
| Cloud VMs without RAPL (calibrated model) | `EnergySource` | Kepler-style; train on the Victus |
| GPU energy | `EnergySource` (+ labels) | NVML |
| Multi-counter model (cycles, instructions, LLC misses) | `AttributionModel` | SmartWatts-style |
| Prometheus / OpenTelemetry | `Exporter` | Needed for the fleet view |
| Fleet view (many nodes) | `Exporter` + `node` label | Aggregate in Prometheus/Grafana or our dashboard |
| Per-service / container joules | labels (`cgroup`) | Already in the sample key |
| Run comparison / before-after diff | reads `Report` | Ring buffer + saved runs |
| Energy CI gate | reads `Report` via CLI | Fail a build above a joule threshold |
| Carbon estimate (gCO₂) | reads `Report` | Joules × grid intensity |
| Regression alerts | `Exporter` | When energy per request rises after a deploy |
| Python/Java support | `Symbolizer` | Interpreter unwinding; big |
| Lab mode (sandboxed templates) | API client, unprivileged | nsjail/containers |
| AI suggest → verify loop | API client + lab mode | Patch → re-measure → real joule delta |

## Backlog
_(add things discovered mid-session here instead of building them)_
- (from S3) `doctor` still checks the fixed path `intel-rapl:0`. Switch it to `rapl.NewSysfs` discovery so doctor and power agree.
- (from S3) Config file (interval, max watts, calibration path). Flags only for now.
- (from S4) Folded stacks (root→leaf names + energy) in `Report`, for `/api/flame` (S10/S11). Plugs into `attrib.Report`.
- (from S4) Per-kernel-function breakdown under `[kernel]` (needs kernel symbolization via `/proc/kallsyms`). Plugs into `Symbolizer` (S6 added the kallsyms resolver: `symbol.Resolver.ResolveKernel`; attrib still collapses kernel frames.)
- (from S4) If `Sample`/`Interval` get more consumers than sampler → attrib, move them to a small `internal/model` package.
- (from S5) Double-buffered `counts`/`stacks` maps (the program writes one set while userspace drains the other), so no sample loses its stack at the interval edge. Plugs into `Sampler` (loader only).
- (from S5) Carry sampler health (`dropped`, `stack_errors`, `MissingStacks`, the event in use) into `Report`, so `energy` and the dashboard can flag a lossy interval. Plugs into `attrib.Report` / `Exporter`.
- (from S5) `doctor`: check `/sys/kernel/btf/vmlinux`, `perf_event_paranoid`, and whether the cycles event opens. Plugs into `internal/doctor`.
- (from S5) Map sizes (16384 keys and stacks) are C constants. Move them to config if long intervals on big machines show `dropped` > 0.

- ~~(from S6) Resolve `addr−1` for caller frames.~~ Done in S7 (`attrib.LookupAddr`).
- (from S6) Short-lived processes exit before the interval's Read, so their maps are gone and frames show `[unknown] 0x...`. Snapshot maps on exec (tracepoint `sched_process_exec`) or keep the last maps of a pid for one interval. Plugs into `Sampler` + `Symbolizer`.
- (from S6) Symbols for `[vdso]` (read the vdso image from `/proc/<pid>/mem`) and Go inlining detail (`runtime.FuncForPC`-style inline tree). Plugs into `Symbolizer`. Low priority.
- (from S7) Comm comes from `/proc/<pid>/comm` at read time, so a process that exited during the interval shows `?` and `-comm` misses it. Capture comm in the sampler (`bpf_get_current_comm` in the value, or on exec). Plugs into `Sampler` (+ the data contract: ask first).
- (from S7) Frame-pointer walks skip the direct caller of a frameless leaf (Go leaf functions with no stack frame; seen in CI: `main.round` missing above `main.hot`). Only inclusive (total) energy of that caller is affected. A fix needs the leaf's frame size (from pclntab/`.eh_frame`) to read the return address at [RSP] instead, which means user regs/stack copies in the sample. Matters for S12 (the handler frame must be on the stack; handlers are rarely frameless leaves). Plugs into `Sampler` + `Symbolizer`.
- (from S7) `top -sort total` (rank by inclusive share, like `perf top --children`). Plugs into `internal/top` Options.

## Session prompt template (paste into Claude Code)
> Read CLAUDE.md, STATE.md, PLAN.md. Run session S<n> only. Restate the goal and Done-when, then proceed. At the end, run `make check`, update STATE.md (Done, notes, Victus check, next session), and commit `S<n>: ...`.
