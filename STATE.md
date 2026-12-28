# STATE.md — shared project state (slow-changing)

**Current milestone:** February review (2027-02-19) · **Status snapshot:** 2026-12-28 (Mac, docs)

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

## Review target (2027-02-19)
**Theme: "Drop it on a server you didn't build, and it shows which function wastes energy."**
- Show it on Caddy, a server we did not write: one command installs the agent, and it names the functions and the request handlers that use the energy.
- Then the terminal view, a before/after graph, ghost joules and "what if". Races on the Victus have to back the last two.
- Per-interval sums must still equal RAPL active energy.
- Order and sessions: PLAN.md → "Road to 2027-02-19". The last week is rehearsal only.

The December review is done. Its target was the demo app under load with a live table + flamegraph of joules per function and per endpoint.

## Status snapshot (2026-12-28, Mac)
- **The Mac has built everything on the road that needs no answer from the owner:** S16, S17, S19, S20, S22, S24, S28–S32, S34, S36, S38, S39, S40, S47 (the new dashboard), S48, S49 (sites and pages in the dashboard) and the script of S37. What is left there is S35. CI is green, and `make check` passes with the host Go and go1.25.0. All of it was tried in the cloud with **mock watts** only.
- **No Victus result is in this repo.** Nothing is ticked in `state/victus.md` and there is no `victus/results/` folder, so nothing here counts as hardware evidence yet. The paper's draft quotes numbers from the Victus; committing the raw logs behind them is the first open item. S12's check on real stacks (V14) is part of that.
- **Next sessions:** Victus: S14, then S15, then V17–V34 (what each one needs: `state/mac.md` → "Notes for the Victus"). V28 records for 3 days, so start it early. Mac: S35, once the owner has said yes to its change of the data contract.
- **Dashboard:** new since S47 (the owner's pick, "Energy flows into code"; PLAN.md → "Dashboard direction"; pictures: `docs/screenshots/s47/`), with the page Sites since S49 (`docs/screenshots/s49/`). It has seen real functions only with mock watts, V30 and V34 check it on the Victus. The hints about better versions come from fixed rules; suggestions from a language model exist only in the terminal (`ecobpf-lab -suggest`, S40).
- **If the Victus is not available for a review:** demo on the Mac with `ecobpf serve -mock-watts 15.6 -idle-watts 3.6 -mock-workload campus -history history` + On Campus + loadgen (README). The server in the dashboard is made up and does not follow what you switch in the Staff Room, so say so on the slide.

## Open items
- [ ] **Commit the Victus results behind the paper (S14).** The draft quotes attribution against perf, power against turbostat, the races, the overhead and the endpoints, but none of the raw logs is in this repo. V16 leaves some raw data only in `/tmp`, so copy it before the Victus is rebooted.
- [ ] **Explain 10.79 W at full load (S15)** on a CPU that Intel rates at 45 W base power. Clues and what to check: PLAN.md → "S15 notes".
- [ ] **Cite ALEA in the paper:** Mukhanov et al., "ALEA: Fine-grain Energy Profiling with Basic Block Sampling", PACT 2015, and the longer version in ACM TACO 14(1), 2017, doi 10.1145/3050436. It estimates energy per basic block by sampling, in user space. Check the "defensible gap" above, and the paper's "as far as we know the idea has not been implemented", against it.
- [ ] Victus CPU: Intel i5-12450H (4 P-cores + 4 E-cores) according to the paper; tick this when V1's log is committed. A P-core cycle and an E-core cycle cost different energy, but cycle share treats them the same (`ecobpf doctor` warns about it, M4), so say that next to every accuracy claim.
- [x] Mac: Apple Silicon (arm64, `uname -m`). Linux VM option, if needed: OrbStack/Lima arm64. Note: the Victus is x86_64, so VM tests won't cover x86 RAPL/PMU.
- [x] GitHub repo created and pushed (owner/name: AkileshD/Eco-BPF-real-)
- [x] Dashboard v1 tech: static page embedded in the Go binary, no JS framework, our own SVG flamegraph (no d3-flame-graph). See PLAN.md → "S11 dashboard design"; its look is superseded by "Dashboard direction" (2026-12-23).
- [ ] Reference fixes for slides: [1] [2] [4] [5] [7] (see the Brief doc)

## Known risks
- Only one machine has RAPL/PMU. Hardware bugs are fixed on the Victus itself, so keep its sessions moving in parallel with the Mac's, and keep the two off the same files.
- A laptop near idle sits in RAPL's least accurate regime. Validation workloads must load the CPU.
- Thermals/charger/governor change readings. Log them with every Victus run (`scripts/victus.sh` saves doctor.sh's context with every run).
