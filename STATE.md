# STATE.md — shared project state (slow-changing)

**Current milestone:** M5 (review) · **Status snapshot:** 2026-12-16 (Mac, M4)

Each machine keeps its own handoff log, so the two never edit the same file:

| What | Where | Who writes it |
|---|---|---|
| Shared facts: goal, review target, open items, risks (this file) | `STATE.md` | either, rarely, in a small `docs:` commit (pull first, push at once) |
| Mac claims, next session, Done log | `state/mac.md` | the Mac only |
| Victus claims, next session, task ticks, results, Done log | `state/victus.md` | the Victus only |
| Decisions (newest first) | `state/decisions.md` | both (git `union` merge, no conflicts) |
| Backlog (one line per item) | `state/backlog.md` | both (git `union` merge, no conflicts) |
| Victus task specs (commands + pass criteria), one per file | `victus/tasks/Vnn-*.md` | the Mac creates; afterwards only the Victus edits |
| Raw hardware logs | `victus/results/<time>-<commit>/` | the Victus only (`scripts/victus.sh` writes them) |
| Session plan, designs, ideas | `PLAN.md` | either, only in a `PLAN:` commit (pull first, push at once) |

To see what the other machine is doing, `git pull` and read its `state/<machine>.md` ("In progress", "Files held", "Next session").

## Context (short)
- Goal: function-level energy attribution on Linux via eBPF stack sampling + RAPL. Always-on, no app changes.
- Defensible gap: no tool combines always-on, system-wide eBPF stack sampling (cycles) + RAPL → joules per *native* function without instrumenting or relaunching. Closest prior work: eprof (2012, kernel patch), IgProf energy (2015, run-under-profiler), JoularJX (Java only), Parca/OTel (CPU time only). Process-level eBPF+RAPL is NOT novel (Kepler, Wattmeter, Metrion, Nf-PEAK).
- The paper wins on **validation + overhead** (Module 6), not on the tool alone.
- Research docs (Claude artifacts): Module 1 foundation https://claude.ai/artifact/4iAcsC3Hp3ygqWsPkCsfXs · Brief https://claude.ai/artifact/2a9w167urDgkFoDLYyraFc

## Review target (~2026-12-17)
Run the demo app under load and show a live table + flamegraph of joules per function and per endpoint. Per-interval sums must equal RAPL active energy.

## Status snapshot (2026-12-16, Mac)
- **Victus: start with VICTUS.md §0.** M4 is merged into `main` (2026-12-16) and M5 follows the same day; the next Victus session must run on them.
- **Userspace is complete and green:** S1–S11, M1–M4 done on the Mac; CI green on every push; `make check` passes with the host Go and go1.25.0. Per-endpoint joules (S12's userspace part) landed in M4: `/api/v1/endpoints` + an Endpoints table in the dashboard's Processes tab.
- **No hardware evidence yet:** none of V1–V14 has run on the Victus, so the eBPF sampler has never run on a real PMU and RAPL was never read on real hardware. This is the biggest risk for the review. `scripts/victus.sh` runs every task that needs no browser in one go (about 12 minutes plus V12's races) and writes PASS / FAIL / CHECK with the key numbers.
- **Open sessions:** Victus: V1–V14, then S13 (demo script, recording, slide numbers). Mac: the Advisor, S13 drafts.
- **If the Victus is not ready for the review:** demo on the Mac with `ecobpf serve -mock-watts 15 -idle-watts 5` + On Campus + loadgen. Everything works except real joules for On Campus (the mock agent samples a made-up workload), so say so on the slide.

## Open items
- [ ] Victus CPU: Intel or AMD? (`lscpu | head -20`; answered by V1). AMD RAPL is less accurate, which changes how strong our claims can be. A hybrid Intel CPU (P + E cores) shows as `cpu_core` + `cpu_atom` PMUs; `ecobpf doctor` now reports it (M4).
- [x] Mac: Apple Silicon (arm64, `uname -m`). Linux VM option, if needed: OrbStack/Lima arm64. Note: the Victus is x86_64, so VM tests won't cover x86 RAPL/PMU.
- [x] GitHub repo created and pushed (owner/name: AkileshD/Eco-BPF-real-)
- [x] Dashboard v1 tech: static page embedded in the Go binary, no JS framework, our own SVG flamegraph (no d3-flame-graph). See PLAN.md → "S11 dashboard design".
- [ ] Reference fixes for slides: [1] [2] [4] [5] [7] (see the Brief doc)

## Known risks
- Only one machine has RAPL/PMU. Hardware bugs are fixed on the Victus itself, so keep its sessions moving in parallel with the Mac's, and keep the two off the same files.
- A laptop near idle sits in RAPL's least accurate regime. Validation workloads must load the CPU.
- Thermals/charger/governor change readings. Log them with every Victus run (`scripts/victus.sh` saves doctor.sh's context with every run).
