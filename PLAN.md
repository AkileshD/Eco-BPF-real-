# PLAN.md — sessioned build plan

Two tracks, two machines:
- **U = userspace** (fully testable with mocks) · **K = kernel/hardware** (needs real RAPL/PMU to finish)
- **Machine** says where a session runs: `Mac`, `Victus` or `Either`. Anything that needs real joules (Compare winner, RAPL checks, the fallback recording) is `Victus`. Both machines run their own Claude Code sessions in parallel under CLAUDE.md's "Two machines" rule.

The Victus fixes the hardware bugs it finds itself (VICTUS.md §5); nothing is sent back to the Mac for fixing. Hardware checks for sessions done on the Mac are Victus tasks, one file each in `victus/tasks/` (V1–V16). Progress is not tracked in this table: each machine records its Done entries in its own `state/<machine>.md`, so this file changes only when the plan changes.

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
| V1–V16 | K | **Victus** | M1–M5 | The Victus tasks in `victus/tasks/` (fast path: `sudo scripts/victus.sh`): run each on the hardware, fix what fails (RAPL, sampler, symbolizer, Compare), verify | Every task passes on the Victus with no mock watts; results in `state/victus.md` → "Victus results" | (are the tasks) |
| S11 | U | Mac (done) | M5 | Dashboard, as in "S11 dashboard design" below (replaces all older layout notes) | All six tabs work against `ecobpf serve -mock-watts 15` (or the real agent); theme toggle; 1 s refresh; flamegraph zoom/hover/search; Functions bottom pane; embedded in the binary, no JS framework | V10 |
| S12 | K | Mac (userspace done in M4) → **Victus** | M4 | Endpoint attribution: find the handler frame in sampled stacks (no thread tagging); fill `/api/v1/endpoints`. M4 did the userspace part on the Mac (`internal/endpoint`, `/api/v1/endpoints`, Endpoints table in Processes); what is left is the real-stack check | Unit tests with synthetic stacks (done) + per-endpoint joules from real On Campus stacks visible in the dashboard | V14 |
| M1 | U | Mac (done) | M5 | Mac fix batch (from the post-S11 review; details under "M1: Mac fix batch" below): CI check for S11, `doctor` RAPL discovery, Staff Room stale page, per-function samples in the API, dashboard console noise + theme flash, `//go:noinline` guard test, On Campus `main` coverage, config file, dashboard stress test with a heavy fake workload | Every item below done or moved back to the Backlog with a reason; `make check` and CI green | — |
| M2 | U | Mac (done) | M5 | Staff Room revamp (details under "M2: Staff Room revamp" below): Preact+htm page (vendored, no build), JSON API, scenarios, Race (Compare), Simple/Advanced, new feature slots (login, attendance, notices) and Energy-redundant variants | Every feature has an Efficient/Baseline and at least one Energy-redundant version; a scenario, a swap and a Race work in the browser on the Mac (latency real, joules 0 there); `make check` and CI green | V12 (Race on real joules) |
| M3 | U | Mac (done) | M5 | Dashboard + Staff Room revamp (items under "M3: Dashboard revamp" below): plain-language Live overview (power now, "What's using energy" with app names from On Campus status, "What changed"), header/status fixes at 800 px, Staff Room as a compact live control table (scenarios in a menu, instant switches) | Every item fixed or has a written reason; Overview readable by a non-technical viewer; every S11 view and Staff Room feature kept; `make check` and CI green | V13 |
| M4 | U | Mac (done) | M5 | Review-eve batch (details under "M4: review-eve batch" below): conflict-free two-machine handoff, bug fixes, Victus one-shot runner, doctor pre-flight checks, S12 userspace | Every item done; `make check` green; pushed on branch `m4/fixes-and-handoff` | V14 |
| M5 | U | Mac (done) | M5 | Usability and visual pass (details under "M5: usability pass" below): CLI summaries, `version`, `hint:` lines, doctor summary; dashboard agent-down banner, projector sizes, keys 1–6, top-12 processes; On Campus 404 and sticky roll-call Save; phone widths in all three apps | Checked in the browser pane at four window sizes; `make check` green; merged into `main` | V15 |
| Advisor | U | **Either** | M5 | Advisor: plain-words explanation of a function's estimated joules, from `/api/v1` data only. **Decisions (keep):** local Ollama by default; optional cloud API key kept server-side (never sent to the browser); a preview of exactly what gets sent before sending; explain-only before the review (no code changes, no patches). Runs outside the root agent (CLAUDE.md). Ask before adding any dependency | "Ask Advisor" from a function row shows the preview, then an explanation from local Ollama; history in the Advisor tab; works with no API key set | — |
| S13 | — | **Victus** | Review | README quickstart, demo script, fallback screen recording, slide numbers (real joules) | Demo runs twice in a row on the Victus; recording saved | done on the Victus |

**Order:** see "Road to 2027-02-19" below. It replaces December's order (Mac: S11, M1, Advisor; Victus: V1–V10, S12, S13).

## Road to 2027-02-19
The December review is done. The next review is on **Friday 2027-02-19**. Theme: **"Drop it on a server you didn't build, and it shows which function wastes energy."**

Agreed order (2026-12-23): **1** Victus results · **2** Caddy support and easy install · **3** terminal view and before/after graphs · **4** ghost joules, then "what if" · **5** rehearsal only. The sessions below are proposed; "Milestone" is the step of that order. The Mac can start step 2 while the Victus does step 1. The other ideas follow in a second table. New features stop on 2027-02-12.

"new" in the last column: the session also writes the Victus task file. "Cloud" is a rented x86-64 Ubuntu machine with **mock watts**, like the one in the first Caddy run; the Mac's own Linux VM can't name x86 functions (S7).

| S | Track | Machine | Milestone | Scope | Done when | Victus task |
|---|---|---|---|---|---|---|
| S14 | K | **Victus** | Step 1 | Commit the raw results behind the paper: the logs of V1–V16, plus the raw data of V16's P1 and P2, which that task leaves in `/tmp` (copy it before the next reboot). List in `state/victus.md` which file each number in the paper comes from, and re-run what has no log. Then delete VICTUS.md §0, as it asks | Every number in the paper points to a committed file or is taken out; tasks that passed are ticked | V1–V16 |
| S15 | K | **Victus** | Step 1 | Explain 10.79 W at full load (S15 notes below). `scripts/doctor.sh` also logs clock speeds and power limits from now on | The cause is named, with committed logs from before and after changing it. The paper states the limit, or V16 is re-run without it | V16 again, if needed |
| S16 | U | Mac (done) | Step 2 | Endpoints for Caddy: a new `endpoint.Finder` that names the Caddy module serving the request (`file_server`, `reverse_proxy`, …), tried before `GoHTTP`, which `internal/export/server.go` hardcodes today | Tests with Caddy's real frame names. In the cloud, Caddy gets one row per module instead of one row for everything. On Campus's rows do not change; endpoints + other = shown | V17 |
| S17 | U | Mac (done) | Step 2 | Easy install: one command sets up the agent as a systemd service (starts at boot, loopback only, config and calibration in `/etc/ecobpf`), and one command removes it. A public download (GitHub release) needs the owner's OK | On a clean cloud machine: one command to a working dashboard, still running after a reboot, nothing left after removal | V18 |
| S18 | K | **Victus** | Step 2 | Caddy on real joules: install the agent with S17's command, then load Caddy with static files and a reverse proxy | Committed logs give the share of Caddy's energy on named functions (about 98% in the mock-watts run) and one row per module; interval sums equal RAPL's active energy | S16's, S17's |
| S19 | U | Mac (done) | Step 3 | `ecobpf tui`, first half: live watts and top functions, from `/api/v1`, without root. The owner's pick (2026-12-26): a simple one, by hand with `golang.org/x/sys` (already in go.mod), no library | Works over SSH in an 80×24 terminal against `serve -mock-watts 15`, refreshes every second, always shows "estimate", says so when the agent stops, and leaves the terminal clean | — |
| S20 | U | Mac (done) | Step 3 | Before/after: save a run to a file and compare two. Output: an SVG flamegraph (red uses more, green uses less) and a short list in the terminal, per second or per request. No dashboard code | The comparison is a pure, tested function whose differences add up to the difference of the totals. On search Naive → Optimized (cloud), someone new to the tool can say what changed | V19 |
| S21 | U | — (dropped) | Step 3 | **Dropped on 2026-12-26:** the owner wants only the simple view of S19. It was `ecobpf tui`, second half: the flamegraph in the terminal, and On Campus's race on a split screen (reads `status.json`) | Zoom and search work from the keyboard at 80×24; a race shows both versions side by side with joules per request and the winner | — |
| S22 | U | Mac (done) | Step 4 | Ghost joules, the candidates: split the energy outside requests (`other_j`) into Go's runtime, HTTP handling, kernel, and the app's own background functions | With On Campus's wasteful versions on (cloud), their background helpers are listed and Go's own work is not. Every row says "estimate" and "candidate, not proven" | V20 |
| S23 | K | **Victus** | Step 4 | Ghost joules, the proof: race every redundant pair of On Campus and compare with S22's candidates | Committed table: candidate, race result, false alarms. It replaces the mock-watts hint (48% → 84%) | S22's |
| S24 | U | Mac (done) | Step 4 | "What if": predict the joules saved if a function got X% cheaper. A pure function over `/functions` with a small CLI | Tests pass; on the mock workload, 50% off `main.hot` predicts half of its joules; every output says "prediction" | V21, V22 |
| S25 | K | **Victus** | Step 4 | Check "what if" on On Campus's 8 race pairs. Take X (the change in cycles per request) from a short run of each version, commit the predictions, then race. Compare with RAPL's package energy at the same request rate, not with our own split, which would only agree with itself | Committed table: prediction, race result and error per pair, and why the worst one is off | S24's |
| S26 | — | **Victus** | Step 5 | 2027-02-13 to 2027-02-19: demo script, fallback recording, slide numbers (S13's list). Bug fixes only, **no new features** | The demo runs twice in a row on the Victus; the recording is saved; every number on a slide has a committed log | — |

### The other ideas, by 2027-02-12
Added on 2026-12-23: the owner wants these built before February 13 too. Each is a **first version**: good enough to show, honest about its limits. They come after steps 1–4 and are sorted by how much they serve the theme (proposal). Same columns; "Milestone" is the idea's number. While the Mac waits for the Victus, it can take any Mac session from here. S27 and S28 should start early: S27 needs an answer, and S36 needs days of recordings.

**Ask first** still holds. A place on the road is not the OK for a new interface, a data contract change, a dependency or anything public.

| S | Track | Machine | Milestone | Scope | Done when | Victus task |
|---|---|---|---|---|---|---|
| S27 | K | Mac (written) | Ideas 17, 18, 19, 23 | One written proposal for everything that changes what the sampler records: request tags, wake-ups, cache misses (and a sample count for idea 28). One data contract change instead of several: `docs/sampler-proposal.md` | The owner has answered it part by part. No code before that | — |
| S28 | U | Mac (done) | Idea 15 | Time machine: save every interval to disk with a size limit, and add `from`/`to` to the API, so a past spike can be replayed | After a restart, the function behind an hour-old spike can still be named; disk use stays under the limit; no API key is renamed or dropped | — |
| S29 | U | Mac (done) | Idea 2 | Redis and Postgres: read function names from separate debug files in `/usr/lib/debug` (symbol tables only, no DWARF) | In the cloud, the unnamed share (24–32% before) falls below 5%, or what is left is explained | V23 |
| S30 | U | Mac (done) | Idea 2 | Names: show each cgroup as its container, pod or systemd service, and add `node`, `cgroup` and `service` keys to `/api/v1`. **Ask first** (new interface) | In the cloud, a systemd service and a container show up by name, and energy per service adds up to the total | V25 |
| S31 | U | Mac (done) | Ideas 2, 4 | Prometheus metrics behind the new `Exporter` (**ask first**: new interface), and a Grafana page as the multi-server view | Two agents on one page, each marked with its node and with real or mock watts; the number of series stays bounded on the heavy mock workload | V26 |
| S32 | U | Mac (done) | Idea 2 | Container image and a Kubernetes DaemonSet. Publishing the image needs the owner's OK | On a one-node cluster in the cloud, one command starts the agent, and pods show up by name | V27 |
| S33 | K | **Victus** | Idea 2 | Redis, Postgres and a container on real joules | Committed logs give the share of energy on named functions for each; interval sums equal RAPL's active energy | S29's–S32's |
| S34 | K | Mac (done), then **Victus** | Ideas 2, 23 | Request tags (the owner's yes: 2026-12-26). The Mac builds them and tries them in the cloud, the Victus checks joules and overhead: each sample knows which request it served, so Caddy's energy splits by site and route | Two sites behind the same reverse proxy get their own rows, which add up to Caddy's total; the extra overhead at 99 Hz is in the log | V32 |
| S35 | U | Mac (done) | Idea 23 | Request X-ray (the owner's yes: 2026-12-30): energy before and after the response for a type of request, as an average over many requests lined up by their start | On Campus's Prefetch search shows energy after the response and Optimized does not; the view says how many requests and samples it averages | V35 |
| S36 | U | Mac (done, the 3 days are V28) | Idea 13 | Fingerprints: learn the normal pattern from S28's history and flag odd changes | A stand-in for a hidden miner (`busyloop` under another name) is flagged, a normal change of traffic is not, and false alarms are counted over at least 3 days of recordings | V28 |
| S37 | K | **Victus** (script: Mac, done) | Idea 16 | Git blame: a script builds each commit in a range, runs the same load 5 times and compares the functions with S20's diff | In a range of 10 commits it names the one with a planted wasteful change, from committed logs | V29 |
| S38 | K | Mac (done) | Idea 4 | Pull request check: a GitHub workflow in the cloud (the owner's pick, 2026-12-26). It compares processor time, not joules, and says so. The Victus is not a runner | A planted wasteful change fails and the function is named; a docs change passes; a pull request from a fork never runs | — |
| S39 | U | Mac (done) | Idea 4 | Lab mode: a sandbox that builds and races a patched copy of On Campus, without root and without internet access | A patch that never ends or tries to reach the internet is stopped; a good one returns joules per request | V24 |
| S40 | U | Mac (done) | Idea 4 | Advisor, second half: it suggests a fix, builds it in lab mode and re-runs the race, in the terminal. Local Ollama by default, and it shows what it sends first (kept decisions). The owner's pick (2026-12-26): Ollama with a model that is already on the Mac. It must not hog memory: the small model by default, loaded for one answer and unloaded right after. **Ask first:** any dependency or download | For one wasteful version it shows joules per request before and after its fix, also when the fix does not help | V33 |
| S41 | K | **Victus** | Idea 17 | Follow the joules (not now: the owner's answer to S27): charge Postgres's energy to the app function that sent the query | With two functions that send different queries, the split matches what each costs alone, within a stated error | — |
| S42 | K | **Victus** | Idea 18 | Sleep breakers (not now: the owner's answer to S27): which functions wake an idle CPU, times a cost per wake-up fitted on the Victus | A test program with a 1 ms timer comes out on top; its estimate is compared with RAPL's package energy with and without it | — |
| S43 | K | **Victus** | Idea 19 | Noisy neighbour (not now: the owner's answer to S27): cache misses next to cycles, for the same load alone and next to a cache-heavy program | The extra energy per request is given with its spread over 5 repetitions | — |
| S44 | K | **Victus** | Idea 20 | Power model for machines without RAPL: a new `EnergySource` trained on the Victus's committed runs, after S15 | Its error on loads it was not trained on is committed and shown next to its numbers; it also runs in the cloud, where there is no RAPL | — |
| S45 | K | Either | Idea 5 | Repeat V16 on a second Linux machine with RAPL: borrowed, or a rented bare-metal server. **The owner borrows one** (2026-12-26) | The same numbers as for the Victus, with committed logs | V16 |
| S46 | U | Mac (done) | Idea 3 | Dashboard mockups with the owner, including the `status.json` question. The owner picked A, "Energy flows into code", on 2026-12-26 | The owner has approved one | — |
| S47 | U | Mac (done) | Idea 3 | Build the approved mockup: A, "Energy flows into code" | Everything listed under "What exists today" in "Dashboard direction" still works, plus before/after and presentation mode; browser pass in both themes | V30 |
| S48 | K | Mac (done) | Idea 28 | Sample count (the owner's yes to part 1 of S27, 2026-12-26): each stack also counts its samples, and every per-function number gets its ±. The first half of the contract change in `docs/sampler-proposal.md` | The API, the CLI and the dashboard show the ±; in the cloud, two recordings of the same work differ by more than the ± for about 1 function in 20; the overhead is checked again on the Victus | V31 |
| S49 | U | Mac (done) | Ideas 2, 3 | Sites: which page of which site uses the energy, as a page of the dashboard, with the numbers of S34. The owner picked "Blocks" from two mockups (2026-12-28) | The page works for one site and for many, from 375 to 1920 px wide and in both themes, and says how to switch it on when the agent does not look at requests | V34 |

**Checkpoints** (proposal). 13 of the sessions before the rehearsal run on the Victus (S45 not counted), about two a week from now on. That is the tightest part, because the Victus has pushed no results yet.
- **2027-01-08:** S14–S18 done, S27 answered, S28 recording history.
- **2027-01-22:** S19–S25 done, so the agreed order is complete. S29–S32 done on the Mac.
- **2027-02-12:** the rest. New features stop.

**If time runs short** (proposal): cut from S44 upwards before touching S14–S25. There, cut S21 first, then S24 together with S25, because a prediction nobody checked is not worth showing.

**The owner's answers of 2026-12-26:** S27: sample count and request tags yes, the X-ray only once tags work (yes on 2026-12-30), the other three not now. S19 simple and by hand, S21 dropped. S31's Grafana page yes. S38 in the cloud. S40 with a model that is already on the Mac. S45: the owner borrows a machine. **Later:** a public download (S17), an image (S32) and a licence, once the Victus has confirmed the numbers. **Stopped:** the font file of S47.

**No downloads without a clear yes** (the owner, 2026-12-26). Say first what it is, where it comes from, how big it is and how to remove it. Nothing may hog memory or fill the disk.

**Mac order now:** every session of the Mac is built (S35 was the last one). Next are bugs and backlog lines that need no answer from the owner.

**Not on the road:** ideas 1, 8, 10, 14, 22 and 24–27 stay in the list below. The Advisor session in the table above is dashboard work, so it waits for the same go as S46.

**S15 notes: why only 10.79 W?** From the paper's draft (its logs are not in this repo yet): an i5-12450H, which Intel rates at 45 W base power, on mains with the `powersave` governor. Idle is 3.71 W, half load 9.50 ± 0.08 W, full load 10.79 ± 0.13 W. turbostat shows the same watts. It reads the same RAPL counter, so our reading is right, but that says nothing about RAPL's own accuracy.
- **Best guess, not proven: something holds the clock speed down.** One package power limit would hold both loads at the same watts, but they settle at two values, both far below 45 W. The slow times fit too: a login takes 158.62 ms, against about 50 ms on the Mac (a different CPU, so only a hint).
- **Look at, under V16's full load:** turbostat's `Busy%`, `Bzy_MHz` and `PkgTmp` (P2 shows only `PkgWatt`); `scaling_driver`, `scaling_max_freq`, `energy_performance_preference`; `intel_pstate/` → `status`, `max_perf_pct`, `no_turbo`; `/sys/firmware/acpi/platform_profile`; the power limits (`constraint_*_power_limit_uw`) in both `intel-rapl:0` and `intel-rapl-mmio:0` (we skip the second as a duplicate counter, but its limit may be the one in force); throttle counters, `thermald`, the kernel log, the charger's wattage. Then change one thing at a time and run again.
- `powersave` alone does not explain it if `intel_pstate` is in active mode: there it still raises the clock under load.
- **What depends on it:** the paper's joules, times and overhead were probably all taken in this state. Its sentence that explains the overhead result with "turbo-boost and thermal variance" needs a second look too.

## Dashboard direction
The owner's decision (2026-12-23). It replaces the look in "S11 dashboard design" below (Hotspot-style tool UI, amber accent, dense bordered rows). This is idea 3.

**Process:** the owner gave the go for mockups on 2026-12-26 (S46). Claude studies similar tools, tries ideas on its own, and shows only the two or three it stands behind, with the reasons. Three were shown on 2026-12-26 and **the owner picked A, "Energy flows into code"**. S47 built it on the same day (pictures: `docs/screenshots/s47/`). What A is good and weak at is in `state/mac.md`, S46.

**What the owner asked for on 2026-12-26:** the dashboard and all pages, in our own style: a hybrid of real tools like this one and our own identity. Nothing glassy, centred or boxy that looks made by an AI. Every page is thought through from its user's side: why, what and how.

- **Overall:** drop the old tool-like interface. Build a modern, minimal, professional product: a serious GUI tool's depth with a smooth, calm UI in the spirit of Notion. Do not copy Notion.
- **Structure:** no glassmorphism. No boxes: no card grids, no panels in borders, no centred boxes. Structure comes from alignment, spacing, type size and a few thin dividers.
- **No "AI slop":** no gradients, glows, decorative icons or emoji, oversized rounded corners, or marketing copy.
- **Type:** one clean, professional sans-serif in normal styles. No italics, no unusual or decorative fonts. Numbers line up in columns.
- **Colour:** neutral base with one restrained accent. Other colours only when they carry meaning.
- **Motion:** quick, smooth and quiet, and only to show a change. Respect reduced-motion.
- **Content:** open with the biggest energy cost right now, in plain words. Full detail (flamegraph, functions, processes) is one click away. Before/after comparison. Presentation mode.
- **Keep:** every existing capability, the light and dark themes, the visible "estimate" label, `/api/v1` as the only data source, and no JS framework unless the owner approves a change.

Found in the code before S47, and how it was settled:
- **Two of these rules clashed** (settled with the pick: the first option, as an optional extra)**.** The Variants and Advisor tabs, On Campus's friendly names and the version-switch markers come from On Campus's `/staff-room/status.json`, which the browser fetches directly. So "every existing capability" and "`/api/v1` only" can't both hold as the code stands. Options: allow that one read-only exception, let the agent pass the data on (S11 decided that the agent never talks to the app), or drop those parts.
- **Before/after comparison** is Compare → Two times. It works on the saved history, so it needs no saved runs. **Presentation mode** is the key `p`: five slides with the numbers of the moment.
- **What exists today, so nothing gets lost** (the old tabs, and where S47 put them)**:** Live → Now, with the switches marked in the picture. Flamegraph → Stacks (zoom, hover, search). Functions → Functions (sorting, program and time filters), and a page for each function with callers, callees and joules over time. Processes → Programs; a server's requests → Now. Variants → Compare, Two versions (versions in use, last race, switches). Advisor → the same page, and "There is a better version" on a function's page. The status line → How sure. Still there: the filter in the URL, keys 1–6 (1–7 since S49, in the order of the header), a page for a stopped agent, the phone layout.

## S11 dashboard design
**The look is superseded (2026-12-23) by "Dashboard direction" above.** This section describes the dashboard as it was until S47 (2026-12-26).

Replaces every older dashboard layout note. Model: a Hotspot-style tool UI.

- **Top bar** (one row): tabs as clear text buttons **Live · Flamegraph · Functions · Processes · Variants · Advisor**. On the right: live watts, active/idle, and a theme toggle. Only one view at a time (no stacked panels).
- **Rule: minimal by default, detail on demand.** Each view shows only what answers its one question; everything else sits behind a "Details" toggle, a row expand, or hover.
  - **Live:** watts line (active vs idle, variant-swap markers), top 10 functions (name, J, share bar), active On Campus variant. Behind expand: stack, sparkline, PID, samples.
  - **Flamegraph:** full width, our own SVG (no d3), click to zoom, hover for joules, search box. Nothing else.
  - **Functions:** full sortable table, filter by process. Clicking a row opens a bottom detail pane (as in Hotspot): callers/callees, joules over time, "Ask Advisor".
  - **Processes:** joules per process; clicking one filters the other tabs.
  - **Variants:** read-only view of the active On Campus variant and Compare results.
  - **Advisor:** history of explanations; also opens as a side panel from any function row. Until the Advisor session lands, the tab and panel say "not set up".
- **Look (superseded 2026-12-23):** dark by default with a light/projector toggle; amber accent; monospace numbers with sans labels; thin borders, dense rows; no cards, no rounded "AI dashboard" look. Charts and the flamegraph use the same palette. 1 s refresh. No JS framework; static files embedded in the binary (`web/`). Reads only `/api/v1`. Every number is labelled an estimate.

## After the first review
The December review is done, so this list has moved. What comes next: "Road to 2027-02-19" (the order), "Ideas & extension points" (everything else) and "Dashboard direction". Where the old items went:
- Prometheus/OTel export, per-cgroup/service view: idea 2.
- Overhead study (rate-independence), controlled-workload validation vs perf/turbostat: idea 5, S14 and S15.
- AI suggest→verify loop: idea 4. Lab mode + sandbox and the multi-counter model (SmartWatts-style): "Other extension points".
- Paper: S14, S15 and the open items in `STATE.md`.

## Ideas & extension points
Every future idea must name the interface it plugs into. If it needs a new one, propose it first.

Updated 2026-12-23. The numbers are the owner's and stay fixed (11 and 12 were dropped). Nothing here is built without a session in a table above.
- **Size**, judged from the code: S = one session, M = two or three, L = more.
- **Propose first** = needs a new interface or a data contract change: ask the owner before writing code.
- **Novelty to be checked** for every idea here. The reading list is at the end of this section.

What several ideas run into today:
- **History:** the agent keeps the last 300 intervals (5 minutes) in memory only, and a window always ends at the newest one.
- **Labels:** `/api/v1` has no `node` or `cgroup` key. `attrib` already sums energy per cgroup, but the API drops it. New keys are allowed in v1.
- **Requests:** EcoBPF does not count requests, so "per request" needs the server's own count or a number typed in.
- **`Exporter`** is named in CLAUDE.md, but no Go interface has that name yet: `internal/export` is the ring buffer and the HTTP server. The first real exporter has to define it.

### Core
| # | Idea | Plugs into | Blocked by | Size | Notes |
|---|---|---|---|---|---|
| 1 | **Pitch: "htop for energy, down to the function".** Joules per request, then yearly rupees and CO₂ across a fleet of servers, with request rate, server count and electricity price visible | API client (`/endpoints`) | A request rate: typed in, or read from the server | S | Merges "Carbon estimate (gCO₂)": joules × grid intensity. It covers active CPU package energy only (no idle share, memory or cooling), so say that next to the figure |
| 2 | **Plug into any server:** one-command install as a systemd service, then container and Kubernetes; service/container names; Prometheus/Grafana; proof on Caddy first, then Redis and Postgres | Packaging (outside the agent code), `endpoint.Finder`, `Symbolizer`, `Exporter`, a name resolver | **Propose first:** `Exporter` and the name resolver are new interfaces | L | S16–S18, then S29–S33. Parts and limits below |
| 3 | **Dashboard revamp:** see "Dashboard direction" above | API client (`web/`) | An approved mockup | L | S46, S47, S49 |
| 4 | **Bigger:** pull request energy check, multi-server view, advisor that suggests a fix and re-runs the test | API client; the check reads `Report` through the CLI | The check: a machine with RAPL (GitHub's runners have none). Multi-server: a `node` label. The advisor: lab mode | L | S31, S38–S40. Parts below |
| 5 | **Keep it true:** accuracy and overhead against perf and turbostat, on more than one machine if possible | Nothing new (V5, V16, `scripts/victus.sh`) | The raw results (S14), the 10.79 W question (S15), a second Linux machine with RAPL | M | S14, S15, S45. Merges the old "overhead study" and "controlled-workload validation". turbostat reads the same RAPL counter, so it checks our arithmetic, not RAPL. P- and E-core cycles count the same today (backlog, M4) |

**Idea 2 in parts** (merges the rows on Prometheus, fleet rollout, service names, label cardinality, idle baseline and per-service joules):
- **Install:** no installer yet. Add a systemd unit (S17), a `.deb`, a container image and a Kubernetes DaemonSet so the agent starts and restarts by itself on every node. A service may have no `HOME`, so the unit has to pass `-config` and `-calibration`.
- **Caddy:** a first run put about 98% of the energy on named functions (cloud machine, **mock watts**), but the endpoint view lumps all requests together. Caddy's routes are data, not functions (checked in its source), so stacks can tell its modules apart but not two sites that use the same module. That needs request tags (S34).
- **Redis and Postgres:** they need debug symbols: 24–32% landed on unnamed code in heavier tests (no log in this repo). `Symbolizer` reads only the binary itself today, not separate debug files.
- **Names:** we store only `cgroup_id`. Map it to a container, pod or service name (cgroup path → runtime metadata) so fleet numbers are readable. Per-service joules then use the `cgroup` label, which is already in the sample key.
- **Prometheus/OpenTelemetry, then Grafana:** needed for the fleet view. One series per node × process × function would overload Prometheus. Export per-process/cgroup totals (+ top-N functions) as metrics; fetch full flamegraphs from each node's `/api/v1/flame` on demand (Parca-style). An API that listens beyond loopback needs a token first (backlog, S10).
- **Idle baseline on busy servers** (plugs into `calibrate` and the idle source in the config): `calibrate` needs 30 s of idle, and production is never idle. Options: spec-sheet `-idle-watts`, calibrate during a maintenance window, or a model estimate.
- **Limits:** most cloud VMs have no RAPL (idea 20). Binaries without frame pointers give incomplete stacks; most of Ubuntu's own packages have had them since 24.04. The sampler runs on x86-64 only.

**Idea 4 in parts** (merges "Energy CI gate", "Fleet view" and "AI suggest → verify loop"):
- **Pull request check:** fail a build above a joule threshold. This repo is public, so a self-hosted runner could run a stranger's pull request on the Victus: allow our own branches only.
- **Multi-server view (many nodes):** aggregate in Prometheus/Grafana (idea 2) or our dashboard (idea 3).
- **Advisor:** patch → re-run → real joule delta, in lab mode and never as root. Today's Advisor tab only explains, from fixed rules (M5.8).

### Most novel (novelty to be checked)
| # | Idea | Plugs into | Blocked by | Size | Notes |
|---|---|---|---|---|---|
| 6 | **"What if" energy profiler:** predict the joules saved if a function got X% cheaper (like Coz, for energy). Check predictions against the real On Campus variants | API client (`/functions`) | Nothing for a first version; the check needs the Victus | M | S24, S25. Read Coz: it experiments on the running program. Ours is arithmetic on a profile (X% of the function's joules, everything else unchanged), so call it a prediction |
| 7 | **Ghost joules:** detect work that uses energy but never reaches a user (speculative, repeated, after the response) | API client (`other_j` in `/endpoints`, stacks in `/flame`) | A goroutine's stack does not show which request started it, so useful background work and waste look alike | M | S22, S23. In a **mock-watts** test, On Campus search's wasteful version raised energy outside requests from 48% to 84%. That is a hint, not proof; a race must confirm it. Energy outside requests also holds garbage collection, HTTP parsing and kernel network work |
| 8 | **Joules per local LLM answer, by function** (CPU inference) | `Symbolizer` (C++ names), API client | C++ names are not decoded today; an engine built with frame pointers; its token count; a model to download (ask) | M | Vector-heavy code may cost more energy per cycle than other code, and cycle share does not model that |
| 17 | **Follow the joules:** charge database energy back to the app function that caused the query | `Sampler`, `Report` | **Propose first:** nothing in a sample links a database process to its caller (data contract) | L | S27, S41. Read DBJoules. In-process SQLite already works: the caller's total includes it |
| 18 | **Sleep breakers:** functions that keep waking an idle CPU, with an estimated joule cost | `Sampler` (wake-up events), `AttributionModel` (cost per wake-up) | **Propose first:** the cycles event hardly sees an idle CPU, so this needs wake-up tracepoints and a new kind of sample | L | S27, S42. Read VTune's wake-up analysis: it already lists wake-ups by reason and function stack |
| 19 | **Noisy neighbour cost:** extra energy caused by other programs competing for the CPU cache | `Sampler`, `AttributionModel` | **Propose first:** cache misses per sample (data contract) | L | S27, S43. Builds on the multi-counter model. Check: the same load alone, then next to a neighbour |
| 20 | **Learn here, run anywhere:** a power model trained on the Victus for machines without RAPL, with its error shown | `EnergySource` (a model instead of RAPL) | Training data taken without a power cap (S14, S15). The model has to read its own counters, and many VMs hide them | L | S44. Merges "Cloud VMs without RAPL (calibrated model)": Kepler-style; train on the Victus. One laptop's model may not fit a server CPU |

### Most eye-catching (no games or gamification)
| # | Idea | Plugs into | Blocked by | Size | Notes |
|---|---|---|---|---|---|
| 9 | **TUI, `ecobpf tui`:** live watts, top functions, terminal flamegraph, split-screen race; works over SSH | API client (no root) | A TUI library would be a new dependency (ask) | M | S19, S21. The flamegraph layout exists only in JavaScript today |
| 10 | **Energy receipt:** the energy breakdown of a type of request | API client (`/endpoints`, `/flame`) | `/flame` can't filter by endpoint yet (new query parameter); a request count | M | An average for that type, not one request's bill. Read Spanergy and request-energy-ebpf |
| 21 | **Before/after flamegraph:** red uses more energy, green uses less | Reads two saved `Report`s (`/flame` answers) | Saved runs | S | S20. Merges "Run comparison / before-after diff": ring buffer + saved runs. Compare per second or per request, or the busier run looks worse. In the dashboard only with idea 3 |
| 22 | **Energy in the editor:** estimated joules beside functions in VS Code | API client (an extension) | **Propose first:** results have no file or line, because `Symbolizer` returns a name and a module. A TypeScript toolchain (ask) | M | Matching by function name inside the editor would avoid the interface change |
| 23 | **Request X-ray:** energy timeline of a type of request, including work after the response | `Sampler`, `Report` | **Propose first:** a time stamp per sample, and each request's start and end (data contract) | L | S27, S34, S35. At 99 samples a second, requests under 10 ms often get none, so it only works as an average over many |
| 24 | **`ecobpf why <program>`:** one plain-words answer in the terminal | API client (CLI) | The plain-words rules live in the dashboard's `logic.js` and know only On Campus | S | |

### Sideways branches
| # | Idea | Plugs into | Blocked by | Size | Notes |
|---|---|---|---|---|---|
| 13 | **Energy fingerprints:** learn a server's normal pattern and flag odd changes, such as a hidden crypto miner | API client | Days of saved history | L | S28, S36. Every deploy changes the pattern too, so false alarms are the hard part |
| 14 | **Energy budgets:** joule limit per function or endpoint, with an alert | `Exporter`, `Report` | **Propose first:** `Exporter`. The config file holds one value per flag, so limits per function don't fit it | M | Merges "Regression alerts": when energy per request rises after a deploy |
| 15 | **Energy time machine:** replay a past spike and see which function caused it | API client, plus storage in `internal/export` | Saved history (backlog, S10) and a from/to window (new query parameters) | M | S28 |
| 16 | **Energy git blame:** which commit made a function use more energy | API client (a script), saved runs | Idea 21, a repeatable load, Victus time (several runs per commit) | L | S37. Read EnergyTrackr: energy of the whole test suite per commit |
| 25 | **Dependency energy bill:** joules per third-party library | API client (`/functions`, grouped by Go import path or library file) | Nothing | S | Add up self joules; totals would count energy twice |
| 26 | **Upgrade check:** same load on two Go, compiler or library versions | API client, saved runs | Idea 21; both builds on the Victus | S | |
| 27 | **Run it when it's greener:** suggest cleaner grid hours for heavy background jobs | API client | Grid data from an outside service (ask); someone has to say which jobs can wait | M | |
| 28 | **Joules with error bars:** how sure we are of each estimate | `Report` | **Propose first:** a sample count per stack, because the eBPF map keeps only the summed weight (data contract) | M | The spread between intervals works without it. Read ALEA |

### Other extension points
| Idea | Plugs into | Notes |
|---|---|---|
| GPU energy | `EnergySource` (+ labels) | NVML |
| Multi-counter model (cycles, instructions, LLC misses) | `AttributionModel` | SmartWatts-style. Idea 19 needs it; it would help 8 |
| Python/Java support | `Symbolizer` | Interpreter unwinding; big |
| Lab mode (sandboxed templates) | API client, unprivileged | S39. nsjail/containers. Idea 4's advisor needs it |
| Staff Room / variant switcher | API client (read-only) + On Campus variant registry | **Done (S8b).** Variants are compiled in and picked at call time; EcoBPF only observes |
| More On Campus variants (e.g. bcrypt vs argon2 login, attendance batch insert) | `variant.Slot` in `web.Registry` | One file + one line in a `Variants()` list each; Compare and the Staff Room pick them up |
| Admin-typed code snippets | — | **Rejected:** a security hole (code execution in the demo) and muddy readings (compile/JIT noise in the joules) |

**Related work to read** (the ideas have not been checked against these yet):
- **Coz** (6): Curtsinger and Berger, SOSP 2015, [arXiv 1608.03676](https://arxiv.org/abs/1608.03676).
- **DBJoules** (17): Lella and Chimalakonda, 2023, [arXiv 2311.08961](https://arxiv.org/abs/2311.08961).
- **VTune's wake-up analysis** (18): the [Core Wake-ups window](https://www.intel.com/content/www/us/en/docs/vtune-profiler/user-guide/2025-1/window-core-wake-ups-platform-power-analysis.html) in Intel's guide.
- **ALEA** (28 and the paper): Mukhanov et al., PACT 2015, [arXiv 1504.00825](https://arxiv.org/abs/1504.00825); longer version in ACM TACO 14(1), 2017, [doi 10.1145/3050436](https://doi.org/10.1145/3050436).
- **EnergyTrackr** (16): 2026, [arXiv 2604.19373](https://arxiv.org/abs/2604.19373).
- **Spanergy** (10): Batista, Conan and Chabridon, IEEE CCGrid 2026, [arXiv 2607.24902](https://arxiv.org/abs/2607.24902).
- **request-energy-ebpf** (10): Green Coding Solutions, [GitHub](https://github.com/green-coding-solutions/request-energy-ebpf).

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
