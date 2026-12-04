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
| S8a | U | M4 | Demo app **On Campus** (college portal), core: one Go binary, SQLite (**ask before adding the driver**), server-rendered HTML (no React/QR/PDF/extras). Classic college look: white pages, navy header, crest logo, serif headings, bordered tables, blue links (not the EcoBPF tool look). Seeds ~500 students, 20 courses, a few hundred notices/notes on startup. Five thin features: login with bcrypt (spike); ranked search over notices/notes (medium); manual roll-call attendance (light); attendance reports with on-screen charts (heavy); notice board (idle baseline) | Runs on the Mac with all 5 features working | — |
| S8b | U | M4 | **Staff Room** (hidden admin page in On Campus; crest clicked 5×; local demo only): variant registry (key functions ship as 2–3 compiled-in versions, picked at call time; search ranking Naive / Optimized / Cached, report builder Row-by-row / Batched; live swap, no restart); knobs (bcrypt cost 8–14, search result count, report size class/college); traffic control (start/stop built-in load, number of fake users, action mix); data size (reseed 500 / 5,000 / 50,000 students); Compare (two variants, ~20 s each under identical load, after a settling window, joules per request side by side + winner). Joules read-only from the EcoBPF API (behind a client interface; mock until S10). Load generator `demo/loadgen`: fake students log in, search, mark attendance; a teacher pulls reports; adjustable intensity; CLI + Staff Room. If time is short: cut data size first, then knobs | A variant swap and a Compare run work on the Mac with mock joules | Compare shows a clear joules difference Naive vs Optimized |
| S9 | K | M3 | `ecobpf energy`: sampler + RAPL + attrib per interval; table + `--json` | Invariant checked at runtime (warn if violated) | Run demo + loadgen, then `sudo ecobpf energy --pid <demo>`: distinct joules per handler; sums ≈ active energy |
| S10 | U | M5 | `serve`: JSON API under `/api/v1` (`intervals`, `functions`, `processes`, `flame`, `endpoints`, `health`) + ring buffer of last N intervals; mock-driven mode for Mac; read-only Go client (`internal/api`) | API returns mock data on Mac | `sudo ecobpf serve` + busyloop, curl `/functions` and `/flame` (Victus queue item 8) |
| S11 | U | M5 | Dashboard: live table, endpoint view, flamegraph (embedded static page); read-only panel showing On Campus's active variant and its joules | Works against the mock API on Mac | `sudo ecobpf serve` + loadgen, open the dashboard |
| S12 | K | M4 | Endpoint attribution: find the handler frame in sampled stacks (no thread tagging) | Unit tests with synthetic stacks | Per-endpoint joules visible in the dashboard |
| S13 | — | Review | README quickstart, demo script, fallback screen recording, slide numbers | Demo runs twice in a row on the Victus | Full demo run |

**Suggested order:** S1 → S2 → (S3 ∥ S4) → (S5 ∥ S6) → S7 → (S8a ∥ S9) → (S8b ∥ S10) → S11 → S12 → S13
(∥ = do the U session while the K session waits on Victus results. S8b reads joules through a client interface with a mock until S10's `/api/v1` exists. Variant switch and Compare are the core of the demo; if time runs short before the review, cut S8b's data size first, then knobs.)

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
| Fleet rollout (install + run on many servers) | Packaging only, outside the agent code | No installer yet: add a systemd unit, a `.deb`, a container image and a Kubernetes DaemonSet so the agent starts and restarts by itself on every node |
| Container/service names for cgroups | `Symbolizer`-style resolver for labels (new small interface; propose first) | We store only `cgroup_id`. Map it to a container, pod or service name (cgroup path → runtime metadata) so fleet numbers are readable |
| Label cardinality in the fleet exporter | `Exporter` | One series per node × process × function would overload Prometheus. Export per-process/cgroup totals (+ top-N functions) as metrics; fetch full flamegraphs from each node's `/api/v1/flame` on demand (Parca-style) |
| Idle baseline on busy production servers | `calibrate` / idle source (config) | `calibrate` needs 30 s of idle, and production is never idle. Options: spec-sheet `-idle-watts`, calibrate during a maintenance window, or a model estimate |
| Per-service / container joules | labels (`cgroup`) | Already in the sample key |
| Run comparison / before-after diff | reads `Report` | Ring buffer + saved runs |
| Energy CI gate | reads `Report` via CLI | Fail a build above a joule threshold |
| Carbon estimate (gCO₂) | reads `Report` | Joules × grid intensity |
| Regression alerts | `Exporter` | When energy per request rises after a deploy |
| Python/Java support | `Symbolizer` | Interpreter unwinding; big |
| Lab mode (sandboxed templates) | API client, unprivileged | nsjail/containers |
| AI suggest → verify loop | API client + lab mode | Patch → re-measure → real joule delta |
| Staff Room / variant switcher | API client (read-only) + On Campus variant registry | **Done (S8b).** Variants are compiled in and picked at call time; EcoBPF only observes |
| More On Campus variants (e.g. bcrypt vs argon2 login, attendance batch insert) | `variant.Slot` in `web.Registry` | One file + one line in a `Variants()` list each; Compare and the Staff Room pick them up |
| Admin-typed code snippets | — | **Rejected:** a security hole (code execution in the demo) and muddy readings (compile/JIT noise in the joules) |

## Backlog
_(add things discovered mid-session here instead of building them)_
- (from S3) `doctor` still checks the fixed path `intel-rapl:0`. Switch it to `rapl.NewSysfs` discovery so doctor and power agree.
- (from S3) Config file (interval, max watts, calibration path). Flags only for now.
- ~~(from S4) Folded stacks (root→leaf names + energy) in `Report`, for `/api/flame` (S10/S11).~~ Done in S10 (`attrib.Report.Stacks`).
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
- (from S9) `energy -kernel-detail` (per-kernel-function joules). Same item as the S4 one above: attrib collapses kernel frames. Plugs into `attrib` (or an `AttributionModel` option).
- (from S9) attrib keys functions by (tgid, name), so the same name in two modules of one process (e.g. two libraries' `init`) is merged and `energy` shows the first module. Key by (tgid, name, module) if it ever matters. Plugs into `attrib` (Report shape; ask first).
- ~~(from S9) Store sampler health and the invariant result in each interval kept by S10's ring buffer.~~ Done in S10 (`/intervals` entries carry `health`, `invariant_ok`).
- (from S8a) Guard the `//go:noinline` convention with a test: build `demo/app` and check `go tool nm` for every registered hot function (S8b's registry can list them). Plugs into the demo's tests.
- (from S8a) On Campus sessions are in memory and lost at restart; fine for the demo, but loadgen (S8b) must log in again after a reseed or restart.
- (from S10) Persist the ring (or export finished windows) so a restart keeps history and "Run comparison" has saved runs. Plugs into `Exporter`.
- (from S10) `/flame` can get large on a busy machine (every distinct stack of every process). If S11 finds it slow: a `min_pct` cut (merge small stacks into their parent) or a server-side tree. Plugs into `internal/export`.
- (from S10) `-addr`, `-keep` and the window/n defaults belong in the config file once it exists (see the S3 item).
- (from S10) Optional bearer token for the API when it listens beyond loopback. Plugs into `internal/export.Server`.
- (from S7) `top -sort total` (rank by inclusive share, like `perf top --children`). Plugs into `internal/top` Options.
- (from S8b) The `//go:noinline` guard from the S8a item above can now list every variant through `web.NewRegistry().Switches()` and check `go tool nm` for each `variant.Info.Func`.
- (from S8b) The Staff Room's main page is rendered once; after a reseed or Compare finishes, only the iframes update (the "busy" banner and the data-size radio stay stale until a reload). A meta refresh on the page while busy, or reloading the parent from the frame, would fix it (the latter needs a script).
- (from S8b) Compare runs the two variants one after the other, so slow drift (thermals, turbo, other processes) lands on the second. Option: alternate A/B/A/B in shorter runs and sum. Plugs into `demo/app/compare`.
- (from S8b) On the Mac, Compare always shows 0 J: the mock agent's stacks are a made-up workload. A Linux VM with `-mock-watts` (real sampler, mock joules) would give real cycle shares for On Campus. Docs only (a VICTUS.md-style note), no code.
- (from S8b) The Staff Room has no CSRF token; the SameSite=Lax session cookie is the only guard against cross-site POSTs. Fine for a loopback demo; add a token if it ever listens beyond localhost. Plugs into `web`.

## Session prompt template (paste into Claude Code)
> Read CLAUDE.md, STATE.md, PLAN.md. Run session S<n> only. Restate the goal and Done-when, then proceed. At the end, run `make check`, update STATE.md (Done, notes, Victus check, next session), and commit `S<n>: ...`.
