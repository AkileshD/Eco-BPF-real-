# STATE.md — living project state (update at the end of every session)

**Last updated:** 2026-12-03 · **Current milestone:** M0/M3 · **Next session:** S3 (K) if not yet done; then S5 (K) ∥ S6 (U)

## Context (short)
- Goal: function-level energy attribution on Linux via eBPF stack sampling + RAPL. Always-on, no app changes.
- Defensible gap: no tool combines always-on, system-wide eBPF stack sampling (cycles) + RAPL → joules per *native* function without instrumenting or relaunching. Closest prior work: eprof (2012, kernel patch), IgProf energy (2015, run-under-profiler), JoularJX (Java only), Parca/OTel (CPU time only). Process-level eBPF+RAPL is NOT novel (Kepler, Wattmeter, Metrion, Nf-PEAK).
- The paper wins on **validation + overhead** (Module 6), not on the tool alone.
- Research docs (Claude artifacts): Module 1 foundation https://claude.ai/artifact/4iAcsC3Hp3ygqWsPkCsfXs · Brief https://claude.ai/artifact/2a9w167urDgkFoDLYyraFc

## Review target (~2026-12-17)
Run the demo app under load and show a live table + flamegraph of joules per function and per endpoint. Per-interval sums must equal RAPL active energy.

## Open items
- [ ] Victus CPU: Intel or AMD? (`lscpu | head -20`; answered by the S2 `make doctor` Victus check). AMD RAPL is less accurate, which changes how strong our claims can be.
- [x] Mac: Apple Silicon (arm64, `uname -m`). Linux VM option, if needed: OrbStack/Lima arm64. Note: the Victus is x86_64, so VM tests won't cover x86 RAPL/PMU.
- [x] GitHub repo created and pushed (owner/name: AkileshD/Eco-BPF-real-)
- [ ] Dashboard v1 tech: proposed = static page embedded in the Go binary + d3-flame-graph; React later. Confirm.
- [ ] Reference fixes for slides: [1] [2] [4] [5] [7] (see the Brief doc)

## Done
- **S1 (2026-12-03):** Go module, repo layout, Makefile, CI, README stub.
  - Module path `github.com/AkileshD/Eco-BPF-real-` (matches the repo). `go.mod` says `go 1.25.0`; the Mac has Go 1.27.4.
  - Layout: `internal/{rapl,bpf,sampler,symbol,attrib,export}` hold only a `doc.go` that names the session that fills them. `demo/app`, `demo/loadgen`, `web/`, `scripts/` are `.gitkeep` placeholders.
  - `cmd/ecobpf`: CLI skeleton. Each subcommand exits 1 with "not implemented yet (planned in S<n>)". Table-driven test on `run()`.
  - Makefile: `check` = `fmt-check` + `vet` (host and GOOS=linux) + `test` (`-race`) + `cross` (linux/amd64, darwin/arm64, darwin/amd64, CGO off). Also `build`, `fmt`, `clean`.
  - CI (`.github/workflows/ci.yml`): `make check` on ubuntu-latest and macos-latest for pushes to main and PRs. No eBPF codegen yet (S5 adds it).
  - No dependencies added.
- **S2 (2026-12-03):** `rapl` package, mock source, `ecobpf doctor`.
  - `internal/rapl`: `EnergySource` interface exactly as in the data contract. `Delta(prev, cur, max)` treats `cur < prev` as one wrap (`max - prev + cur`), and returns `ErrZeroRange` for max 0 and `ErrImplausible` for readings above max. 100% test coverage.
  - A reset can't be told apart from a wrap in `Delta`: both give a large delta. `CheckPlausible(delta, dt, maxWatts)` catches it from the implied power. S3 should call it every interval, with max watts coming from config.
  - `Mock`: watts × injected clock, configurable `MaxRangeUJ` (default 262143328850, a typical Intel value), `StartUJ` (set near max to force a wrap), `Reset()`, `SetWatts()`. `ManualClock` lets tests run without sleeping; S3's calibrate tests can reuse it.
  - New package `internal/doctor` (not in the CLAUDE.md layout): pure checks over an `fs.FS` rooted at `/`, tested against fake sysfs/proc trees, including a root-only `energy_uj`. Statuses: OK / WARN / MISSING. Non-Linux reports "no RAPL (not Linux)" and exits 0.
  - `ecobpf doctor [-root DIR]`, `scripts/doctor.sh` (Go checks plus uname, lscpu, governor, charger, temperature for Victus logs), `make doctor`.
  - No dependencies added.

- **S4 (2026-12-03):** `attrib` package, a pure attribution engine. 100% test coverage.
  - `model.go`: `Sample`, `Interval` (data contract, defined here because attrib is their first consumer; S5's sampler imports attrib to build them), `Symbolizer` (`Resolve(tgid, addr) string`), `Raw` fallback (hex addresses), `Report`, `FunctionEnergy`, `ProcessEnergy`, `CgroupEnergy`.
  - `Attribute(iv, idleW, sym) Report` keeps the CLAUDE.md signature: idle µJ = idleW × (End−Start). `Compute(samples, pkgUJ, idleUJ, sym)` is the same engine with idle given in µJ. `AttributionModel` interface + `CycleShare` implementation, so a multi-counter model can be added later.
  - Stacks are raw addresses, leaf first (`User[0]` is the innermost frame, the order `bpf_get_stackid` uses). S5 must keep this order.
  - Functions are keyed by (TGID, name), so the same address or name in two processes stays separate. Exporters can merge by name if they need to.
  - Total counts a function once per stack (a set per stack), so recursion is not double-counted.
  - Edge cases: Σw = 0 or no samples → all active energy in `UnattributedUJ`. idle > pkg → active 0 and `IdleExceedsPackage` set (idle == pkg is not flagged). Negative or NaN idle → 0. Negative interval duration → idle 0. Zero-weight samples are skipped. Weights are summed in float64 for the share math; reported uint64 weights saturate instead of overflowing.
  - Tests: a table of 14 cases (single stack, self vs total, recursion, kernel frames, kernel thread, empty stacks, idle > pkg, Σw = 0, roll-ups, ...), plus 500 random intervals (seeded) for the invariant. The invariant check: Σ self + unattributed = active within min(1 µJ, 1e-9 relative). The process and cgroup sums are checked the same way, and self ≤ total ≤ active for every function.
  - No dependencies added. No Victus check needed (pure code).

## Decisions log
- 2026-12-03 (S4): Kernel frames collapse into one pseudo-function `[kernel]`. It is the leaf (self) of any stack with a non-empty kernel part, and every user frame on that stack gets the energy in its total. A stack with no frames at all goes to `[unknown]`. That way every weighted stack has exactly one self, and the invariant holds. Per-kernel-function detail is in the Backlog.
- 2026-12-03 (S2): The mock counter wraps modulo `MaxRangeUJ`, which matches `Delta`'s `max - prev + cur`. `ecobpf doctor` always exits 0: it is a report, not a gate. AMD shows as WARN in doctor because of coarser RAPL.
- 2026-12-03 (S1): CI runs the same `make check` as the Mac, so a local pass predicts a CI pass. `go vet` also runs with GOOS=linux, so Linux-tagged code gets checked on the Mac.
- 2026-12-03: Locked decisions 1–6 (see CLAUDE.md). Go + cilium/ebpf; cycles @99 Hz weighted by sample_period; 1 s interval; kernel frames to caller + shown; frame-pointer binaries only; calibrate command for idle.

## Victus queue
_(checks waiting for hardware access; run in order, top to bottom)_

1. **S2 doctor** (needs Go installed, or copy `bin/ecobpf-linux-amd64` to `bin/ecobpf`):
   ```sh
   git pull && make doctor            # as your user: expect rapl WARN "not readable", root WARN
   sudo scripts/doctor.sh             # as root: expect every line OK (cpu vendor WARN if AMD)
   ```
   Paste both outputs. The `lscpu` part answers the Intel/AMD open item.

## Victus log
_(the teammate pastes command output here, newest first, with date + commit hash)_

## Known risks
- Only one machine has RAPL/PMU, so the hardware feedback loop is slow. Batch Victus checks.
- A laptop near idle sits in RAPL's least accurate regime. Validation workloads must load the CPU.
- Thermals/charger/governor change readings. Log them with every Victus run.
