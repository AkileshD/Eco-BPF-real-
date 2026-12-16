# PLAN.md — sessioned build plan

Two tracks, two machines:
- **U = userspace** (fully testable with mocks) · **K = kernel/hardware** (needs real RAPL/PMU to finish)
- **Machine** says where a session runs: `Mac`, `Victus` or `Either`. Anything that needs real joules (Compare winner, RAPL checks, the fallback recording) is `Victus`. Both machines run their own Claude Code sessions in parallel under CLAUDE.md's "Two machines" rule.

The Victus fixes the hardware bugs it finds itself (VICTUS.md §5); nothing is sent back to the Mac for fixing. Hardware checks for sessions done on the Mac are Victus tasks, one file each in `victus/tasks/` (V1–V14). Progress is not tracked in this table: each machine records its Done entries in its own `state/<machine>.md`, so this file changes only when the plan changes.

| S | Track | Machine | Milestone | Scope | Done when | Victus task |
|---|---|---|---|---|---|---|
| S1 | U | Mac (done) | M0 | go.mod, layout, Makefile (`check`, `build`, `test`), CI workflow (linux+darwin build, tests), README stub | CI green on first push | — |
| S2 | U | Mac (done) | M0 | `rapl` package: EnergySource interface, mock (configurable watts + forced wraparound), wraparound math + tests; `scripts/doctor.sh` + `ecobpf doctor` | Tests cover wrap, zero delta, reset; doctor runs on Mac (reports "no RAPL") | V1 |
| S3 | K | Mac (done) | M1 | sysfs EnergySource (package domain, discovered at runtime); `ecobpf power` (W every 1 s); `ecobpf calibrate` | Mock-backed tests pass | V2, V3 |
| S4 | U | Mac (done) | M3 | `attrib` engine (pure) + table-driven tests: sum invariant, idle > pkg, Σw=0, single stack, kernel frames, self vs total | Invariant test passes; ≥90% coverage on `attrib` | — |
| S5 | K | Mac (done) | M2 | `sampler.bpf.c` (cycles, per CPU, sample_period weight, cgroup id, user+kernel stacks); CI job runs bpf2go and commits/uploads artifacts; Linux loader + darwin stub | CI builds the bpf object; Mac builds with the stub | V4 |
| S6 | U | Mac (done) | M2 | `symbol` package: ELF symtab + Go pclntab, per-binary cache, `/proc/<pid>/maps` handling; tests on a built Go test binary | Known function names resolve in tests | — |
| S7 | K | Mac (done) | M2 | `ecobpf top`: wire sampler + symbolizer, top-N functions by cycles | Runs end-to-end against mocks on Linux CI | V5 |
| S8a | U | Mac (done) | M4 | Demo app **On Campus** (college portal), core: one Go binary, SQLite (**ask before adding the driver**), server-rendered HTML (no React/QR/PDF/extras). Classic college look: white pages, navy header, crest logo, serif headings, bordered tables, blue links (not the EcoBPF tool look). Seeds ~500 students, 20 courses, a few hundred notices/notes on startup. Five thin features: login with bcrypt (spike); ranked search over notices/notes (medium); manual roll-call attendance (light); attendance reports with on-screen charts (heavy); notice board (idle baseline) | Runs on the Mac with all 5 features working | V7 |
| S8b | U | Mac (done) | M4 | **Staff Room** (hidden admin page in On Campus; crest clicked 5×; local demo only): variant registry (key functions ship as 2–3 compiled-in versions, picked at call time; search ranking Naive / Optimized / Cached, report builder Row-by-row / Batched; live swap, no restart); knobs (bcrypt cost 8–14, search result count, report size class/college); traffic control (start/stop built-in load, number of fake users, action mix); data size (reseed 500 / 5,000 / 50,000 students); Compare (two variants, ~20 s each under identical load, after a settling window, joules per request side by side + winner). Joules read-only from the EcoBPF API (behind a client interface; mock until S10). Load generator `demo/loadgen`: fake students log in, search, mark attendance; a teacher pulls reports; adjustable intensity; CLI + Staff Room. If time is short: cut data size first, then knobs | A variant swap and a Compare run work on the Mac with mock joules | V9 (Compare winner on real joules) |
| S9 | K | Mac (done) | M3 | `ecobpf energy`: sampler + RAPL + attrib per interval; table + `--json` | Invariant checked at runtime (warn if violated) | V6 |
| S10 | U | Mac (done) | M5 | `serve`: JSON API under `/api/v1` (`intervals`, `functions`, `processes`, `flame`, `endpoints`, `health`) + ring buffer of last N intervals; mock-driven mode for Mac; read-only Go client (`internal/api`) | API returns mock data on Mac | V8 |
| V1–V15 | K | **Victus** | M1–M5 | The Victus tasks in `victus/tasks/` (fast path: `sudo scripts/victus.sh`): run each on the hardware, fix what fails (RAPL, sampler, symbolizer, Compare), verify | Every task passes on the Victus with no mock watts; results in `state/victus.md` → "Victus results" | (are the tasks) |
| S11 | U | Mac (done) | M5 | Dashboard, as in "S11 dashboard design" below (replaces all older layout notes) | All six tabs work against `ecobpf serve -mock-watts 15` (or the real agent); theme toggle; 1 s refresh; flamegraph zoom/hover/search; Functions bottom pane; embedded in the binary, no JS framework | V10 |
| S12 | K | Mac (userspace done in M4) → **Victus** | M4 | Endpoint attribution: find the handler frame in sampled stacks (no thread tagging); fill `/api/v1/endpoints`. M4 did the userspace part on the Mac (`internal/endpoint`, `/api/v1/endpoints`, Endpoints table in Processes); what is left is the real-stack check | Unit tests with synthetic stacks (done) + per-endpoint joules from real On Campus stacks visible in the dashboard | V14 |
| M1 | U | Mac (done) | M5 | Mac fix batch (from the post-S11 review; details under "M1: Mac fix batch" below): CI check for S11, `doctor` RAPL discovery, Staff Room stale page, per-function samples in the API, dashboard console noise + theme flash, `//go:noinline` guard test, On Campus `main` coverage, config file, dashboard stress test with a heavy fake workload | Every item below done or moved back to the Backlog with a reason; `make check` and CI green | — |
| M2 | U | Mac (done) | M5 | Staff Room revamp (details under "M2: Staff Room revamp" below): Preact+htm page (vendored, no build), JSON API, scenarios, Race (Compare), Simple/Advanced, new feature slots (login, attendance, notices) and Energy-redundant variants | Every feature has an Efficient/Baseline and at least one Energy-redundant version; a scenario, a swap and a Race work in the browser on the Mac (latency real, joules 0 there); `make check` and CI green | V12 (Race on real joules) |
| M3 | U | Mac (done) | M5 | Dashboard + Staff Room revamp (items under "M3: Dashboard revamp" below): plain-language Live overview (power now, "What's using energy" with app names from On Campus status, "What changed"), header/status fixes at 800 px, Staff Room as a compact live control table (scenarios in a menu, instant switches) | Every item fixed or has a written reason; Overview readable by a non-technical viewer; every S11 view and Staff Room feature kept; `make check` and CI green | V13 |
| M4 | U | Mac (done) | M5 | Review-eve batch (details under "M4: review-eve batch" below): conflict-free two-machine handoff, bug fixes, Victus one-shot runner, doctor pre-flight checks, S12 userspace | Every item done; `make check` green; pushed on branch `m4/fixes-and-handoff` | V14 |
| M5 | U | Mac (done) | M5 | Usability and visual pass (details under "M5: usability pass" below): CLI summaries, `version`, `hint:` lines, doctor summary; dashboard agent-down banner, projector sizes, keys 1–6, top-12 processes; On Campus 404 and sticky roll-call Save; phone widths in all three apps | Checked in the browser pane at four window sizes; `make check` green; merged into `main` | V15 |
| Advisor | U | **Either** | M5 | Advisor: plain-words explanation of a function's estimated joules, from `/api/v1` data only. **Decisions (keep):** local Ollama by default; optional cloud API key kept server-side (never sent to the browser); a preview of exactly what gets sent before sending; explain-only before the review (no code changes, no patches). Runs outside the root agent (CLAUDE.md). Ask before adding any dependency | "Ask Advisor" from a function row shows the preview, then an explanation from local Ollama; history in the Advisor tab; works with no API key set | — |
| S13 | — | **Victus** | Review | README quickstart, demo script, fallback screen recording, slide numbers (real joules) | Demo runs twice in a row on the Victus; recording saved | done on the Victus |

**Suggested order (two machines in parallel):** Mac: S11 (done) → M1 → Advisor (M1 and the Advisor are independent; either can go first). Victus: V1–V10 → S12 (after S11 lands) → S13. S12 and the Advisor both touch `web/`: claim files in STATE.md → "In progress" and don't overlap. If time runs short before the review: cut the Advisor before S12.

## S11 dashboard design
Replaces every older dashboard layout note. Model: a Hotspot-style tool UI.

- **Top bar** (one row): tabs as clear text buttons **Live · Flamegraph · Functions · Processes · Variants · Advisor**. On the right: live watts, active/idle, and a theme toggle. Only one view at a time (no stacked panels).
- **Rule: minimal by default, detail on demand.** Each view shows only what answers its one question; everything else sits behind a "Details" toggle, a row expand, or hover.
  - **Live:** watts line (active vs idle, variant-swap markers), top 10 functions (name, J, share bar), active On Campus variant. Behind expand: stack, sparkline, PID, samples.
  - **Flamegraph:** full width, our own SVG (no d3), click to zoom, hover for joules, search box. Nothing else.
  - **Functions:** full sortable table, filter by process. Clicking a row opens a bottom detail pane (as in Hotspot): callers/callees, joules over time, "Ask Advisor".
  - **Processes:** joules per process; clicking one filters the other tabs.
  - **Variants:** read-only view of the active On Campus variant and Compare results.
  - **Advisor:** history of explanations; also opens as a side panel from any function row. Until the Advisor session lands, the tab and panel say "not set up".
- **Look:** dark by default with a light/projector toggle; amber accent; monospace numbers with sans labels; thin borders, dense rows; no cards, no rounded "AI dashboard" look. Charts and the flamegraph use the same palette. 1 s refresh. No JS framework; static files embedded in the binary (`web/`). Reads only `/api/v1`. Every number is labelled an estimate.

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

## M2: Staff Room revamp
**Done (2026-12-05, Mac).** See STATE.md → Done → M2. Built as below, except: scenarios never reseed (a 50,000-student reload takes minutes, too slow for one click), the base type is 17 px, and most redundant versions do their waste on spare cores after the answer (`demo/app/spare`) so they stay quick.

Agreed 2026-12-05 (Mac). Look: friendly and lively but professional; no glassmorphism, no grid of identical boxes; dark default, bigger type (~18 px base, big numbers). It no longer has to look like On Campus.
- Tech: Preact + htm from one pinned, vendored file, no npm, no build step. The page updates in place from a JSON API under `/staff-room/api/` (admin only, same-origin check), replacing the self-reloading iframes.
- Layout: Now strip (EcoBPF status, req/s, students, what is running) · Scenarios (one click: Exam results day, Admissions open, Library hour, Morning roll call, Semester start, Quiet night; they set traffic, knobs and data size, never versions) · Features (one panel per slot; each version a chip tagged Efficient / Baseline / Energy-redundant with a one-line plain description; source folded away) · Race (Compare: two versions side by side, live J/request and latency, plain verdict) · Simple/Advanced toggle (Advanced = today's knobs).
- Energy-redundant versions: quick for the user, wasteful on energy, compiled in, each with `//go:noinline` (the M1 guard covers them). Search: all-cores, speculative. Reports: rebuild-everything. New slots: login (parallel pre-warm hashing), attendance (re-check the whole roster per mark), notices (re-render + re-compress per visit).
- On the Mac the mock agent never sees On Campus: races show latency, joules stay 0 with a note. Real numbers: V12.

## M5: usability pass
**Done (2026-12-16, Mac),** on branch `m5/usability`, merged into `main`; see `state/mac.md` → M5. Items: 1 CLI (command summaries, `version`, `-h` summaries, `hint:` lines, doctor `summary:` line); 2 dashboard (agent-down banner, chart and flamegraph sizes for the projector, keys 1–6, top-12 processes, µs race times, empty-table states, links to the Staff Room, phone widths); 3 On Campus and Staff Room (404 page, footer, phone tables, sticky roll-call Save, link to the dashboard, phone widths). Hardware check: V15.

## M4: review-eve batch
**Done (2026-12-16, Mac),** on branch `m4/fixes-and-handoff`; see `state/mac.md` → M4. Items: 1 per-machine handoff files (`state/`, one file per Victus task, union-merged decisions and backlog, machine-local files ignored, `make bpf-check`); 2 doctor pre-flight checks (`pmu`, `cycles`, `kallsyms`) and the doctor.sh stale/root-built binary fix; 3 per-endpoint joules (S12's userspace part: `internal/endpoint`, `/api/v1/endpoints`, Endpoints table in Processes); 4 `scripts/victus.sh` + `victus_check.py` (one-shot hardware run with PASS/FAIL/CHECK); 5 CI actions on Node 24, `make dev`, README quickstart. Victus task V14.

## M3: Dashboard revamp
Agreed 2026-12-05 (Mac). Default view: big power now (active/idle), "What's using energy" (ranked culprits; app names such as "Student search: Naive version" from On Campus's status endpoint, function name small underneath; other programs get a cleaned-up function name), "What changed" (swaps, biggest movers). Details toggle: flame graph, full Functions table, Processes (everything S11 has). Advisor stays. Dark default, bigger, minimal. API unchanged. Runs after M2.

**Done (2026-12-05, Mac).** Every item below fixed, one commit each; see STATE.md → Done → M3.

Item list (2026-12-05, Mac; one commit each, `M3.n`). Keep: the six tabs, `/api/v1` only, our own SVG flame graph, **no JS framework in the dashboard** (this replaces the older "same Preact+htm file" line: Preact stays in the Staff Room only), the `status.json` contract (additive changes only), and every Staff Room feature (swap, Race, Compare, Advanced, code drawer).
1. **Staff Room top bar:** one row at 800 px (today the three pill readouts stack and fill a third of the screen). Plain inline readouts (EcoBPF, CPU, app W, req/s, users), the traffic Start/Stop, Simple/Advanced, and a text Light/Dark button (no glyph icons).
2. **Staff Room scenarios:** the grid of seven scenario cards becomes a small `<select>` (or menu) in the top bar next to the traffic readout; the active scenario is its value; "set by hand" when the traffic was changed by hand. No descriptions on screen (they go in the option's title).
3. **Staff Room features = one table:** one row per feature: name · versions as an inline segmented switch (active one marked, kind as a small text tag E / B / R with a legend) · req/s · ms per request · W (estimate) · one sparkline. Tight rows (~32 px), ~14 px type, tabular numbers. No lanes, no per-lane copy, no pulse/eq animations. "View code" stays per row (opens the drawer).
4. **Instant switches:** a click marks the new version at once (pending state), the server's answer confirms or reverts it (error shown inline in that row, not only in a toast), and the next poll runs immediately. Each sparkline marks the switch point, so the before/after is visible. Cause of today's lag: the chip waits for POST → poll → re-render before it moves.
5. **Staff Room Race + Advanced in the same look:** Race as one compact form row + a two-row result table (version, requests, ms/request, J/request, winner marked in text); Advanced panels as plain bordered sections; no trophy glyph, no marketing copy, plain labels.
6. **Dashboard header wraps at ~800 px** (M1 Backlog): the power readout is a two-line column with no `nowrap`, and the tabs cannot shrink. One-line readout (`15.0 W · active 10.0 · idle 5.0`), the active/idle part drops into the tooltip below ~900 px, tabs never wrap.
7. **Status bar truncation:** at 800 px the footer cuts off "per-function joules are estimates" (the one label that must always show). Pin the estimate note on the right; let the rest ellipsize.
8. **Live = plain-language overview:** big power now (W, active/idle), "What's using energy" (ranked; On Campus functions named by feature + version from `status.json`, e.g. "Search ranking: Naive", with the function name small underneath; other programs a cleaned-up name), "What changed" (variant switches and the biggest movers, last 10 s vs the 10 s before). The watts chart stays, smaller, under them; row expand keeps stack/sparkline/PID/weights. Pure mapping and mover logic in `logic.js`, tested with node.
9. **Watts chart caption lies:** it says "last 2 min" while the axis shows the real span (e.g. −23 s right after opening). Caption from the data.
10. **Variants tab:** Total J counts only the variant's own function; sum its `helpers` like Race does (M2 Backlog). Show the kind. "Compare" renamed Race and shows ms/request. The "Other variants" column overflows at 800 px: move it into the row's tooltip/expand.
11. **Bigger, still dense:** base type 13 → 14 px (15 px from 1200 px wide), tab bar and tables scaled with it; light theme checked for contrast; nothing else in Flamegraph, Functions, Processes, Advisor changes beyond what the browser pass at 800×600 and 1440×900 finds (each fix its own commit).

Done when: every item fixed or has a written reason here; `make check` ×2; changed packages 10× with `-race`; browser pass (six tabs + Staff Room, dark and light, 800×600 and 1440×900) against `ecobpf serve -mock-watts 15` + On Campus + loadgen, screenshots in `docs/screenshots/m3/`; CI green on the final push. Victus task V13: the overview's app names and the Staff Room's per-row watts on real joules (on the Mac the mock agent never sees On Campus, so those show "—").

## M1: Mac fix batch
**Done (2026-12-05, Mac).** Every item fixed; see STATE.md → Done → M1 for what each commit did and the one partial (item 8, 81%).

Found in the review after S11 (2026-12-04). These are bugs and gaps that exist now, not future features. Each can be fixed and tested on the Mac. Items marked * already have an older Backlog line; this list is the one to work from.
1. **CI for `cecf44e` (S11) not confirmed.** `gh` is not installed and the logs need a sign-in. Check that CI is green, especially `TestLogicJS` (node) on the ubuntu and macos runners.
2. **`doctor` checks the fixed path `intel-rapl:0`*,** while `power` finds zones with `rapl.NewSysfs`, so doctor can report a problem `power` doesn't have. Switch doctor to the same discovery; test with the fake sysfs trees.
3. **Staff Room page goes stale*** after a reseed or Compare: only the iframes update, so the "busy" banner and the data-size radio stay wrong until a reload.
4. **Dashboard "samples" in the Live row expand is the whole interval's count,** not the function's. Add per-function sample counts/weights to `/api/v1/functions`* (attrib already has `SelfWeight`/`TotalWeight`; `energy.Row` and `export.Func` drop them), then show them.
5. **Dashboard console noise:** when On Campus is down, the status fetch fails and logs an error every second. Back off (e.g. retry every 10 s) and only poll it on Live/Variants.
6. **Light theme flashes dark on load:** the theme is applied in `app.js` after the page renders. Apply it before first paint.
7. **No test for the `//go:noinline` convention*.** An inlined hot function or variant makes EcoBPF name the caller, and Compare silently finds nothing. Build `demo/app` and check `go tool nm` for every `variant.Info.Func`.
8. **`demo/app` `main` coverage is 57%** (the listen-and-serve path), below the bar of the other packages.
9. **No config file*:** CLAUDE.md asks for config file + flags; everything is still flags (interval, max watts, `-addr`, `-keep`, calibration path).
10. **Dashboard tested only with tiny data** (2 processes, 8 functions, ~10 flame frames). Add a heavier fake workload (hundreds of functions, thousands of stacks) and check the 1 s refresh, the Functions table with `n=0`, and flame rendering on the Mac before V10.

Not in M1 (need the Victus or a data-contract approval): comm captured at exit (`?` names), the frameless-leaf caller gap, Compare A/B drift (only real joules show whether it matters), 0 J Compare on the Mac (expected).
Other Mac-side work that doesn't need hardware: S13 drafts (README quickstart, demo script, slide reference fixes [1][2][4][5][7]) and the paper's method + experiment plan (overhead vs sampling rate, cross-checks against perf/turbostat).

## Backlog
Moved to `state/backlog.md` (2026-12-16, M4): both machines append there, and git merges it with the `union` driver, so it never conflicts.

## Session prompt template (paste into Claude Code)
> `git pull` first. Read CLAUDE.md, STATE.md, your machine's `state/<machine>.md` and the other machine's (its "In progress" and "Files held"), PLAN.md (and VICTUS.md on the Victus). Run session S<n> only (its machine must be this one or Either; claim it in your own `state/<machine>.md`, commit + push the claim). Restate the goal and Done-when, then proceed. At the end, run `make check`, update your own `state/<machine>.md` (Done with the machine, notes, next session; a new Victus task = a new file in `victus/tasks/`, named under "Notes for the Victus" in `state/mac.md`), add decisions to `state/decisions.md` and backlog lines to `state/backlog.md`, commit `S<n>: ...` and push.
