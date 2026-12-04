# STATE.md — living project state (update at the end of every session)

**Last updated:** 2026-12-04 · **Current milestone:** M5 · **Next session:** S8b (U): Staff Room + variant registry + loadgen (reads joules through `internal/api.Client`, now real), then S11 (U): dashboard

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
  - Makefile: `check` = `fmt-check` + `vet` (host and GOOS=linux) + `test` (`-race`) + `test-min` (added in the S6 fix) + `cross` (linux/amd64, darwin/arm64, darwin/amd64, CGO off). Also `build`, `fmt`, `clean`.
  - CI (`.github/workflows/ci.yml`): `make check` on ubuntu-latest and macos-latest for pushes to main and PRs. (S5 later added the `bpf` codegen job.)
  - No dependencies added.
- **S2 (2026-12-03):** `rapl` package, mock source, `ecobpf doctor`.
  - `internal/rapl`: `EnergySource` interface exactly as in the data contract. `Delta(prev, cur, max)` treats `cur < prev` as one wrap (`max - prev + cur`), and returns `ErrZeroRange` for max 0 and `ErrImplausible` for readings above max. 100% test coverage.
  - A reset can't be told apart from a wrap in `Delta`: both give a large delta. `CheckPlausible(delta, dt, maxWatts)` catches it from the implied power. S3 should call it every interval, with max watts coming from config.
  - `Mock`: watts × injected clock, configurable `MaxRangeUJ` (default 262143328850, a typical Intel value), `StartUJ` (set near max to force a wrap), `Reset()`, `SetWatts()`. `ManualClock` lets tests run without sleeping; S3's calibrate tests can reuse it.
  - New package `internal/doctor` (not in the CLAUDE.md layout): pure checks over an `fs.FS` rooted at `/`, tested against fake sysfs/proc trees, including a root-only `energy_uj`. Statuses: OK / WARN / MISSING. Non-Linux reports "no RAPL (not Linux)" and exits 0.
  - `ecobpf doctor [-root DIR]`, `scripts/doctor.sh` (Go checks plus uname, lscpu, governor, charger, temperature for Victus logs), `make doctor`.
  - No dependencies added.

- **S3 (2026-12-03):** sysfs RAPL source, `ecobpf power`, `ecobpf calibrate`. Done to "mocks pass + make check on the Mac". CI green (8fbcad7). Victus checks are queued.
  - `rapl.Sysfs` (no build tag, works over an `fs.FS` rooted at `/`): lists `/sys/class/powercap` and keeps zones whose `name` matches `package-N`. Skips `intel-rapl-mmio:*` (it repeats package-0 on many Intel laptops) and duplicate names. With more than one package it sums them through a virtual counter: each read adds every zone's wrap-fixed `Delta`, and the result wraps at the sum of the zone ranges. A failed read leaves the state unchanged. Unreadable `energy_uj` → error that says "run as root".
  - `rapl.Open()`: `open_linux.go` = `NewSysfs(os.DirFS("/"))`. `open_other.go` returns `ErrUnsupported` ("no RAPL on darwin").
  - `rapl.Meter`: one reading → `Delta` → `CheckPlausible` on every interval. An implausible interval (reset, zero dt) returns `ErrImplausible` but moves the baseline on. A failed read keeps the baseline. `DefaultMaxWatts = 500`.
  - New package `internal/calibrate` (not in the CLAUDE.md layout): `Measure` (n readings, skips and counts implausible ones), `Median`, `HostInfo` (cpu model + kernel from `/proc`, "unknown" otherwise), `DefaultPath` (`$XDG_CONFIG_HOME` or `$HOME/.config` + `ecobpf/calibration.json`), `Save` (temp file + rename), `Load` (checks version and watts; S9 will use it).
  - `calibration.json` v1: `version, watts, samples, rejected, interval_ms, timestamp, source, cpu_model, kernel`.
  - CLI: `power [-interval 1s] [-max-watts 500] [-count N] [-mock-watts W]`; `calibrate [-duration 30s] [-interval 1s] [-max-watts] [-out PATH] [-mock-watts W]`. Interval range is 100ms–5s (locked decision 3). `-mock-watts` lets the Mac run both commands. Implausible power readings print `warn: reading skipped` to stderr and keep going. calibrate prints the JSON to stdout and "wrote PATH" to stderr.
  - Coverage: rapl 99%, calibrate 97%, cmd 93%. No dependencies added.
- **S4 (2026-12-03):** `attrib` package, a pure attribution engine. 100% test coverage.
  - `model.go`: `Sample`, `Interval` (data contract, defined here because attrib is their first consumer; S5's sampler imports attrib to build them), `Symbolizer` (`Resolve(tgid, addr) string`), `Raw` fallback (hex addresses), `Report`, `FunctionEnergy`, `ProcessEnergy`, `CgroupEnergy`.
  - `Attribute(iv, idleW, sym) Report` keeps the CLAUDE.md signature: idle µJ = idleW × (End−Start). `Compute(samples, pkgUJ, idleUJ, sym)` is the same engine with idle given in µJ. `AttributionModel` interface + `CycleShare` implementation, so a multi-counter model can be added later.
  - Stacks are raw addresses, leaf first (`User[0]` is the innermost frame, the order `bpf_get_stackid` uses). S5 must keep this order.
  - Functions are keyed by (TGID, name), so the same address or name in two processes stays separate. Exporters can merge by name if they need to.
  - Total counts a function once per stack (a set per stack), so recursion is not double-counted.
  - Edge cases: Σw = 0 or no samples → all active energy in `UnattributedUJ`. idle > pkg → active 0 and `IdleExceedsPackage` set (idle == pkg is not flagged). Negative or NaN idle → 0. Negative interval duration → idle 0. Zero-weight samples are skipped. Weights are summed in float64 for the share math; reported uint64 weights saturate instead of overflowing.
  - Tests: a table of 14 cases (single stack, self vs total, recursion, kernel frames, kernel thread, empty stacks, idle > pkg, Σw = 0, roll-ups, ...), plus 500 random intervals (seeded) for the invariant. The invariant check: Σ self + unattributed = active within min(1 µJ, 1e-9 relative). The process and cgroup sums are checked the same way, and self ≤ total ≤ active for every function.
  - No dependencies added. No Victus check needed (pure code).

- **S5 (2026-12-03):** eBPF sampler, Linux loader + stub, bpf2go codegen in CI, `ecobpf top -raw`. Done to "make check on the Mac + loads in a Linux VM". CI has run on it since (the S6 fix below came from a CI failure on 78caf3e). Victus check queued (item 4).
  - `internal/bpf/sampler.bpf.c`: `SEC("perf_event") on_sample`. Key = `struct sample_key` exactly as in the data contract; value += `ctx->sample_period`. Maps: `counts` (HASH, 16384), `stacks` (STACK_TRACE, 16384 × 127 frames), `stats` (PERCPU_ARRAY: samples, weight, idle, dropped, stack_errors, as running totals). Idle (pid 0) is counted in `stats.idle` and skipped. License "GPL" (bpf_get_stackid is GPL-only).
  - `vmlinux.h` is vendored at `internal/bpf/include/vmlinux.h` (not directly in `internal/bpf/` as the CLAUDE.md layout shows), pinned from libbpf/vmlinux.h `x86/vmlinux_6.19.h` @ `c3291284` (see `include/README.md`). Its anonymous struct members need `-Wmissing-declarations` muted around the include.
  - **Generated files are committed** (`sampler_x86_bpfel.go` + `.o`), so the Mac builds without clang. Made with `make generate-docker` (ubuntu:24.04, clang 18.1.3, libbpf-dev, bpf2go v0.22.0). On Linux: `make generate`. bpf2go runs as a Go tool (`tool` line in go.mod, `go tool bpf2go`). Only `-target amd64`; the loader is `linux && amd64`, and the stub (`ErrUnsupported`) covers everything else.
  - CI job `bpf` (ubuntu-24.04): installs clang/llvm/libbpf-dev, runs `make generate`, **fails if the committed Go bindings differ**, only warns if the `.o` differs (clang version), builds/vets/tests, uploads the `bpf-object` artifact. It also runs `TestPrivilegedSmoke` with sudo (cpu-clock, loads into the runner kernel), marked `continue-on-error` because it depends on the runner.
  - `internal/sampler`: `Sampler` interface (`Read() (Batch, error)`, `Event()`, `CPUs()`, `Close()`), `Config{FreqHz, Event, Warn}`, `Event` auto|cycles|cpu-clock. `Batch` = `Records` (an `attrib.Sample` plus raw stack ids), per-CPU `CPUStats` (differences since the last Read), and `MissingStacks`. `Batch.Samples()` feeds `attrib.Interval`. Pure helpers (`BuildRecords`, `TrimStack`, `ParseCPUList`, `statsDelta`) have 100% coverage on the Mac.
  - Loader: online CPUs from `/sys/devices/system/cpu/online`; `perf_event_open(pid -1, cpu)` in frequency mode (99 Hz), starting disabled; attach with `PERF_EVENT_IOC_SET_BPF`, then `ENABLE` (works on every kernel; closing the fd detaches). `auto` falls back to cpu-clock on **any** cycles open error and warns. Read = list keys, then `LookupAndDelete` each (hash needs 5.14+; falls back to Lookup + Delete), resolve stacks (leaf first, trimmed at the first 0), then clear the whole stack table.
  - Stack ids are negative errnos when there is no stack. `-14` (EFAULT) on the kernel id is normal for samples taken in user mode; `-17` (EEXIST) is a stack-table collision (counted in `stack_errors`).
  - `ecobpf top -raw [-interval 1s] [-count N] [-freq 99] [-event auto|cycles|cpu-clock] [-n 10]`: totals, a per-CPU table, and the top stack-id pairs by weight. `top` without `-raw` still exits 1 ("planned in S7"). Usage shows `top (only -raw so far; full view in S7)`.
  - Extra check, **not the Victus**: in Docker Desktop's Linux VM (kernel 6.12-linuxkit, amd64 under Rosetta, `--privileged`), all sampler tests passed, including `TestPrivilegedSmoke` (300 samples @ 999 Hz cpu-clock, 48 keys, 0 missing stacks). `top -raw` printed the fallback warning and showed the busy CPU at 99 samples/s. `-event cycles` failed cleanly there (no PMU).
  - Dependencies: `github.com/cilium/ebpf v0.22.0` (approved). `golang.org/x/sys` (already required by cilium/ebpf) is now used directly for `PerfEventOpen` and the ioctls, so it is a direct `require`. No other modules.
  - Coverage: sampler 100% on the Mac (the loader only builds on Linux), cmd 94.8%.

- **S6 (2026-12-03):** `symbol` package: user + kernel symbolization, per-binary cache. Pure userspace; no Victus check (S7's check covers real stacks). 96.9% coverage.
  - `Symbolizer` interface: `Resolve(pid, addr) (fn, module string, ok bool)`. `fn` is always printable: on a miss it holds `[unknown] module+0xoff` (basename + file offset) or `[unknown] 0xaddr` (no mapping, dead process). `ForAttrib(s)` adapts it to `attrib.Symbolizer` (`Resolve(tgid, addr) string`), so attrib did not change.
  - `Resolver` (the Linux implementation) reads everything through an `fs.FS` rooted at `/`: `proc/<pid>/maps`, `proc/<pid>/root/<path>` (the binary as the process sees it, so containers work), `proc/<pid>/map_files/<start>-<end>` for `(deleted)` binaries (needs root), `proc/kallsyms`. `NewHost(cfg)` = `os.DirFS("/")`. Builds and runs on the Mac (resolves nothing). Safe for concurrent use (one mutex).
  - Address path: maps → executable mapping → file offset (`addr − start + offset`) → ELF vaddr via the PT_LOAD headers. This removes the PIE/shared-library load bias without computing it. Name lookup: Go `.gopclntab` first (`debug/gosym`, base = `.text` addr; works for `-ldflags=-s -w` builds), then `.symtab`+`.dynsym` (STT_FUNC + GNU_IFUNC; on duplicate addresses .symtab wins, a sized symbol beats a sizeless one; sized symbols must contain the address, sizeless ones run to the next symbol).
  - Kernel: any address with the top bit set goes to `/proc/kallsyms` (text symbols t/T/w/W, read once, module from `[mod]`, core kernel = `vmlinux`). All-zero addresses → `ErrKallsymsRestricted` (non-root / `kptr_restrict`); `Resolver.Kernel()` returns that error so S7 can warn.
  - Caches: binaries keyed by (maps path, dev, inode, mtime, size), failures cached too; bounded by `Config.MaxBinaries` (default 256, emptied when full). Process maps are cached until `Refresh()` (call once per interval); a miss re-reads the maps once per Refresh (a library may have been loaded). The mapping→binary link is cached per process, so `stat` runs once per mapping per interval, not per frame. `Stats()` reports loads, errors, cache size.
  - Tests: the test cross-compiles a small Go program to linux/amd64 ELF in 4 variants (exe, `-s -w`, PIE, PIE `-s -w`) and resolves `main.burnCPU`, `main.(*worker).step`, `main.main` by address (expected addresses read independently from the unstripped `.symtab`), both directly and through fake `/proc` trees with a load bias for PIE. Also: cache hit/reload on mtime change, cache bound, deleted binaries, maps re-read, unknown labels (non-ELF, anon/JIT, vdso, missing file, offset outside PT_LOAD), kallsyms (modules, restricted, missing), concurrency under `-race`, an fs without `ReaderAt`. Linux-only `TestHostResolvesSelf` resolves the test binary's own function through the real `/proc/self/maps`; it ran green in Docker's Linux VM (arm64 native and amd64 under Rosetta), and with `--privileged` the real kallsyms parsed (67k text symbols).
  - No dependencies added (standard library: `debug/elf`, `debug/gosym`).
  - **S6 fix (2026-12-03):** CI failed on 78caf3e. The tests passed on the Mac's Go 1.27.4 but failed on CI's Go 1.25.0 (the go.mod version): Go ≤ 1.25 PIE binaries have no `.gopclntab` section; the pclntab sits in `.data.rel.ro.gopclntab`. That matters on the Victus too (Ubuntu builds are often PIE). The pclntab is now found in this order: section name (`.gopclntab`, `.data.rel.ro.gopclntab`), then the `runtime.pclntab`/`runtime.epclntab` symbols, then a scan of alloc, non-exec PROGBITS sections for the header magic (Go 1.2/1.16/1.18/1.20+). Scan matches are checked before gosym sees them (pad bytes, quantum, ptrsize, nfunc ≤ len/8, offsets inside the data), because a random match with a huge nfunc made gosym allocate gigabytes. Every candidate must then parse (a gosym panic counts as a failure) and have its first and last function entries inside `.text`. `TestPclntabFinders` runs each finder alone on all 4 build variants, so every fallback is tested on any Go version. `TestPclntabCandidates` checks the scan with decoy headers. Coverage 95.1%.
  - `make check` now includes `test-min`: `GOTOOLCHAIN=go<go.mod version> go test -race ./...`. It is skipped when the host Go already is that version (CI), so tests don't run twice. The first run downloads that toolchain once. Both `make check` and `GOTOOLCHAIN=go1.25.0 make check` pass on the Mac.

- **S7 (2026-12-03):** `ecobpf top` full view: sampler → symbolizer → top-N functions by cycle share (no energy; S9). Done to "make check + CLI end to end with a fake sampler and fake symbolizer + Docker VM run with cpu-clock". Victus check queued (item 5).
  - New package `internal/top` (not in the CLAUDE.md layout): `Aggregate(samples, sym, comm, Options) Table` is pure (no I/O) and 100% covered. Same self/total rule as attrib (self = leaf, total once per stack; kernel part below the user part, so a non-empty kernel stack makes `[kernel]` the leaf). Rows are keyed by (pid, function, module), sorted by self, then total, then pid and name. Percentages are of the *shown* weight (after -pid/-comm), so `-pid X` matches `perf top -p X`. `Options`: `KernelDetail`, `PID` (TGID), `Comm`, `N`. `ProcComm(fsys)` reads `/proc/<pid>/comm` ("?" if gone); Aggregate caches it per call. S9/S10 can reuse `Table`/`Row` (they have JSON tags).
  - Why not attrib for this: attrib keys functions by name only and collapses kernel frames; `top` needs the module column and `-kernel-detail`. Both use `attrib.LookupAddr`, so frame naming cannot drift apart.
  - **addr−1 (S6 backlog, done):** `attrib.LookupAddr(addr, i)` returns `addr−1` for frames above the leaf (return addresses) and the exact address for frame 0. attrib's frame walk and `top` both use it, for user and kernel stacks. Frame 0 of the user stack stays exact even under a kernel stack (it is the interrupted user IP, not a return address). attrib's `Raw` symbolizer now names caller frames by `addr−1`. attrib's test symbolizer resolves small address ranges; new tests use an exact-only symbolizer where the return address is the next function's first byte. `TestBusyloopThroughResolver` does the same with the real busyloop ELF and the real `symbol.Resolver` (return address = entry of the function after `main.round`; as is it names the wrong function, minus one it names `main.round`).
  - CLI: `top [-interval 1s] [-count N] [-n 10] [-pid P] [-comm NAME] [-kernel-detail] [-json] [-event auto|cycles|cpu-clock] [-freq 99]`, and `-raw` as before (it rejects `-json/-pid/-comm/-kernel-detail`). Each interval: `Read()` → `Refresh()` → `Aggregate` → table or one JSON object per line (no header line in JSON mode). Header: time, event, non-idle samples (and idle) from the CPU stats, filter scope with its share of total weight, number of functions. Table columns: rank, self%, total%, function, module (basename), pid/comm. JSON adds cpus, dropped, stack_errors, missing_stacks, weights.
  - Warnings, each printed once: kallsyms unavailable (`Resolver.Kernel()` error, checked at start), `missing_stacks`, `stack_errors`, `dropped`.
  - `demo/busyloop` (`make busyloop` → `bin/busyloop`): `main.hot` and `main.warm` have the same loop body (a dependent multiply-add chain), and `main.round` calls them with 7:3 iteration counts, so the expected self split is 70/30 on any CPU. `-duration` (0 = forever), `-unit`. Prints its pid.
  - Docker Desktop VM (6.12-linuxkit, `--privileged --pid=host`, amd64 under Rosetta, cpu-clock): the full view, `-comm`, `-kernel-detail`, `-json` and `-raw` all ran. Every busyloop frame showed as `[unknown] [anon]+0x...`: under Rosetta the CPU runs translated code from an anonymous mapping, so the x86 binary's symbols can't apply (expected, not a bug). The two hottest address groups still came out around 69% / 28%. Comm was `busyloop-linux-` (the kernel keeps 15 bytes).
  - CI `bpf` job: new informational step (`continue-on-error`) runs busyloop + `sudo ecobpf top -event cpu-clock -comm busyloop` on the x86 runner and greps for `main.hot`/`main.warm`. **Result on baf3e90 (CI run 7, all jobs green, 4-CPU runner, cpu-clock):** real x86 stacks symbolized. Self split per interval: hot/warm 69.9/30.1, 73.7/26.3, 67.7/32.3, then 67.5/32.5 in the `-kernel-detail` run (no kernel frames: a pure user loop). `main.main`, `runtime.main`, `runtime.goexit` at 0% self / 100% total.
  - **Finding: `main.round` (hot's and warm's direct caller) never appears.** Most likely cause: Go does not set up a frame pointer in leaf functions with no stack frame (hot and warm are such leaves), so at a sample inside them RBP still points at round's frame, and the first return address the kernel's frame-pointer walk reads is round's return into main.main. The direct caller of a frameless leaf is skipped. Self numbers are not affected (the leaf comes from the IP); only that caller's total is. perf's frame-pointer mode (`perf record -g`) has the same gap, so the Victus comparison should show it too. See the Backlog.
  - No dependencies added (`text/tabwriter`, `encoding/json` are standard library). Coverage: top 100%, attrib 100%, cmd 94.6%.

- **S9 (2026-12-04):** `ecobpf energy`: RAPL + sampler + symbolizer → `attrib` per interval, joules per function. Done to "make check + `ecobpf energy -mock-watts 15` on the Mac with a fake workload + CLI end to end with a fake sampler, scripted RAPL and a fake symbolizer". Victus check queued (item 6).
  - New package `internal/energy` (not in the CLAUDE.md layout): `Compute(Input, symbol.Symbolizer, top.CommFunc, Options) Result` is the pure per-interval pipeline (no I/O), 100% covered. S10's API should call it. `Input` = Start/End, PackageUJ (wrap-fixed delta from `rapl.Meter`), IdleWatts, samples. It calls `attrib.Attribute` unchanged, keeps the full `attrib.Report` (µJ, `json:"-"`) and adds the CLI view in joules: rows (rank, self/total J, self/total %, function, module, pid, comm), processes, `shown_j`, `functions`. `CheckInvariant(report)`: Σ self + unattributed − active within 1e-9 relative (floor 1e-6 µJ, summed smallest first).
  - Module column: attrib keys functions by (tgid, name) and has no module, so `energy` passes attrib a recording adapter that remembers the module of every name it resolves. If one process has the same name in two modules, the first module seen is shown (attrib merges their energy anyway). `[kernel]` → module `[kernel]`; `[unknown]` → `-`.
  - Filters (`-pid`, `-comm`) only pick rows. Energy is always split over all samples (the invariant is checked on the whole report). Percentages are of the shown energy (`shown_j`), like `top`'s % of shown weight.
  - CLI: `energy [-interval 1s] [-count N] [-n 10] [-pid P] [-comm NAME] [-event auto|cycles|cpu-clock] [-freq 99] [-json] [-idle-watts W] [-mock-watts W] [-max-watts 500]`. Header: package, idle, active, unattributed J (plus the filter's J). Each interval: `Meter.Next()` and `Sampler.Read()` back to back → `Refresh()` → `energy.Compute`. One `Read()` right after the meter opens drops the samples from before the first reading, so energy and samples cover the same window. JSON: one object per line (time, interval_ms (measured), event, cpus, source, idle_watts, the sampler health fields, package/idle/active/unattributed J, idle_exceeds_package, invariant_err_uj, invariant_ok, shown_j, functions, rows, processes). The key set is pinned by a test.
  - Idle: `-idle-watts` wins, else `calibrate.Load(DefaultPath)`, else a warning and 0 W (all package energy counts as active). The header says which (`-idle-watts`, the file path, or `none`).
  - Warnings, each printed once: no idle baseline, idle above package (active clamped to 0, so re-calibrate), invariant violated, and the sampler health warnings shared with `top` (`cmd/ecobpf/health.go`). An implausible RAPL interval (`rapl.ErrImplausible`, e.g. a counter reset) prints `warn: interval skipped` every time. The interval's samples are dropped too, and the run goes on. Any other RAPL or sampler error exits 1.
  - `-mock-watts` = mock RAPL. On a system without eBPF (`sampler.ErrUnsupported`, the Mac) it also switches to a built-in fake workload (`cmd/ecobpf/mockworkload.go`: a busyloop at 7:3 and a web service with some kernel time; made-up stacks, a note on stderr). On Linux, `-mock-watts` keeps the real sampler, so CI and VMs without RAPL can run the real pipeline.
  - New fakes, usable outside tests: `sampler.Mock` (the same batch on every Read) and `symbol.Static` (a fixed address table, range lookup). The two `-mock-watts` lines on the Mac print 46.7% / 30.0% / 20.0% / 3.3%, with Σ self = package J at idle 0.
  - Refactor: `top`'s health sum and once-only warnings moved to `cmd/ecobpf/health.go` (`warner`, `health`, `healthOf`). `top`'s JSON is unchanged (embedded struct, same keys).
  - CI `bpf` job: new informational step runs busyloop + `sudo ecobpf energy -event cpu-clock -mock-watts 20 -idle-watts 5 -comm busyloop` on the x86 runner (no RAPL there). It greps for `main.hot`/`main.warm` and fails on `invariant violated`.
  - No dependencies added. Coverage: energy 100%, sampler 100%, symbol 95.2%, cmd 94.7%.

- **S8a (2026-12-04):** On Campus core in `demo/app` (`make demo` → `bin/oncampus`). Done to "make check + all 5 features checked by hand in the browser pane on the Mac". Victus check queued (item 7).
  - **Dependencies (approved):** `modernc.org/sqlite v1.59.0` (pure Go, CGO stays off; brings modernc.org/libc, mathutil, memory, go-humanize, uuid, go-isatty, go-strftime, bigfft) and `golang.org/x/crypto v0.55.0` (bcrypt). Pinned: these are the newest versions whose go.mod says `go 1.25`. `@latest` (sqlite v1.64.0, crypto v0.59.0) would raise our `go` line to 1.26, which changes what CI, `test-min` and VICTUS.md install. `golang.org/x/sys` went from v0.43.0 to v0.47.0 as a side effect (the sampler uses it; `GOOS=linux go vet` and the tests pass).
  - Layout (CLAUDE.md shows only `demo/app/`): `main.go` (flags `-addr 127.0.0.1:8080`, `-db` = temp file removed on exit), `store` (schema, `Open`, deterministic `Seed`), one package per feature (`auth`, `search`, `attendance`, `report`, `notices`), `web` (routes, handlers, `html/template`, inline SVG charts, embedded `templates/` and `static/` (style.css, crest.svg)). No JavaScript at all.
  - **Hot functions** (one version each, all `//go:noinline` so they are always their own frame: the first build inlined the one-line `auth.CheckPassword` into `Login`): `auth.CheckPassword` (bcrypt cost 10, ~48 ms per login on the Mac), `search.Rank` (BM25 over all 400 docs, re-tokenized every call, ~3 ms), `attendance.Mark` (one write transaction, ~2 ms), `report.Build` (row-by-row: one query per student and per class day; course ~3.5 ms, college ~51 ms on the M-series Mac), `notices.Latest` (one indexed query, ~0.5 ms). On 500 students the college report costs about as much as a login. S8b's data size knob (5,000 / 50,000) is what makes reports clearly the heaviest.
  - **S8b seam:** `search.RankFunc`, `report.BuildFunc` and `web.Hot{Rank, Report}`. `web.New(db, hot)` takes the hot functions; `main` passes `web.DefaultHot()`. S8b gives it a `Hot` whose functions look up the active variant on each call. A test (`TestHotSeam`) proves the handler calls whatever `Hot` holds.
  - **Seed** (fixed seed 2026, `math/rand/v2` PCG): 500 students (4 departments, years 1–4, each in 4 of their department's 5 courses), 20 courses, 24 weekdays of attendance per course up to the fixed date 2026-11-27 (48,000 rows; each student has their own presence rate of 55–98%, so ~38% of (student, course) pairs are in shortage), 150 college notices + 250 lecture notes, office-hours timestamps. ~280 ms. Accounts (test credentials, shown on the login page): `s0001`…`s0500` / `student`, `teacher` / `teacher`, `admin` / `admin`. Each role's accounts share one bcrypt hash, so the seed runs bcrypt 3 times, not 502. `SeedConfig.Students` already takes any size for S8b.
  - Every start reseeds. `store.Open` only wipes a file that has On Campus's `meta` marker; any other non-empty `-db` file is refused (`ErrNotOurs`) and left untouched. SQLite DSN: busy_timeout 5000, WAL, foreign keys, `_txlock=immediate`.
  - Features: notice board (`/`, `?kind=notice|note`, `/notices/{id}`; public); login/logout (in-memory sessions, HttpOnly SameSite=Lax cookie; `next` only redirects to local paths); search (`/search?q=`; logged in); attendance (`/attendance`: students see their percentages and a "Mark present" check-in for today, staff get the course list → `/attendance/{course}?date=` roll-call sheet; unmarked students default to ticked); reports (`/reports`, `/reports/course/{id}`, `/reports/college`; staff only: summary, class-day chart, histogram, course-average chart, student or course table, 75% shortage line).
  - Look: white pages, navy masthead with a gold rule, SVG crest, Georgia headings, Verdana body, bordered zebra tables, underlined blue links. The college is fictional ("Halden College of Engineering"), and the footer says every name and number is made up.
  - Tests (httptest + temp SQLite, bcrypt at cost 4 in tests): all 5 features, including permissions (students get 403 on staff pages), the redirect-to-login-and-back flow, 404/400 paths, and search page order = `search.Rank` order. Also: seed determinism (same seed → same digest of every table, other seed → different), full-size counts, `ClassDates` skips weekends, `Open` never touches foreign files, search ranking order on a 4-document fixture (title boost, ties by id, stop words, limit), `report.Build` against direct SQL aggregates, `main` flag/db errors. Coverage: auth 100%, store 93%, report 87%, web 86%, search 82%, main 82%. `attendance` and `notices` are covered through the web tests (no own test files).
  - Checked in the browser pane: notice board, login as teacher → college report (charts, tilted axis labels), course report, roll-call sheet, search results. `go tool nm bin/oncampus` lists all 5 hot functions, `bcrypt.CompareHashAndPassword` and `modernc.org/sqlite/lib._sqlite3VdbeExec`. A linux/amd64 build with CGO off links (static ELF).

- **S10 (2026-12-04):** `ecobpf serve`: collector loop + ring buffer + versioned JSON API under `/api/v1` + a read-only Go client. Done to "make check + `ecobpf serve -mock-watts 15` on the Mac answers every endpoint with data (curl, checked by hand) + end-to-end tests over HTTP with a fake sampler and scripted RAPL". Victus check queued (item 8).
  - **Folded stacks (S4 backlog, done):** `attrib.Report.Stacks []StackEnergy` (TGID, frame names root→leaf, µJ, weight). Samples whose stacks resolve to the same names in one process are merged; recursion keeps every frame; kernel frames collapse into a `[kernel]` leaf; a frameless sample is `[unknown]`. Σ stacks = Σ self; the attrib invariant test now checks it too (and that every leaf's stacks sum to its self). Internally `frames()` now returns the path and both self/total and stacks come from it, so they cannot disagree. attrib stays 100% covered.
  - **Same pipeline as `energy`:** the per-interval step moved from `runEnergy` into `cmd/ecobpf/pipeline.go` (`pipelineFlags` for -interval -max-watts -mock-watts -freq -event -idle-watts, `openPipeline`, `pipeline.next`). `energy` and `serve` both call it, so they compute exactly the same thing. `next` returns an error wrapping `rapl.ErrImplausible` for a skipped interval. All existing `energy` tests pass unchanged.
  - New package `internal/api` (not in the CLAUDE.md layout): the `/api/v1` wire types and `Client` (`Intervals(since)`, `Functions/Processes/Flame(Query{Window, PID, Comm, N})`, `Endpoints`, `Health`). Standard library only, no eBPF imports, so S8b's Staff Room can import it. Errors carry the server's JSON `error` text.
  - `internal/export` (was a placeholder): `Ring[T]` (generic, RWMutex, `Push/Snapshot/Last/Len/Cap`), `Interval` (the kept form: `/intervals` summary + all functions with module/comm + all folded stacks, in J), `NewInterval(Meta, energy.Result)`, pure window sums `Select`/`Functions`/`Processes`/`Flame`, and `Server` (an `http.Handler`). Coverage 99.6%.
  - **Window rule:** an interval is in the window when its *midpoint* is within `window` of the newest interval's end, so `window=10s` holds ten 1 s intervals even with jitter. Windows are relative to the newest interval, not the wall clock (deterministic, and a paused agent still answers). `window` takes a Go duration or `all`; default 10 s (`api.DefaultWindow`). `n` default 100 (`api.DefaultN`), `n=0` = all.
  - Endpoints (GET only; other methods 405; unknown paths JSON 404; bad query JSON 400 `{"error": ...}`): `/intervals?since=<seq>` (seq is 1, 2, 3, … per run; skipped intervals take no seq), `/functions?window=&pid=&comm=&n=`, `/processes?window=&pid=&comm=&n=`, `/flame?window=&pid=&comm=` (stacks root→leaf + joules; `n` rejected), `/endpoints` (`[]` + note "planned in S12"), `/health` (status ok|waiting, event, source, idle W + where it came from, freq, cpus, interval, keep, held, last seq/time, newest interval's sampler health, skipped count + last skip reason). Every window answer carries a `window` header: seconds, intervals, first/last seq, from/to, filter, package/idle/active/unattributed/shown J, `invariant_err_uj`, `invariant_ok`.
  - **Window invariant:** Σ self (all functions, whatever the filter) + Σ unattributed = Σ active over the window, within 1e-9 relative, checked on every answer (`invariant_ok`). `TestWindowInvariantRandom`: 120 random intervals (empty ones, idle above package, kernel frames) × 200 random windows; Σ self, Σ process and Σ stack (each + unattributed) all equal Σ active. Filters only choose rows, as in `energy`; percentages are of the filter's `shown_j`.
  - **JSON keys pinned:** `TestJSONKeysPinned` lists every key path of every endpoint (and the error body). Inside v1 keys may be added on purpose, never renamed or dropped. Lists are `[]`, never `null`.
  - CLI: `serve [-interval 1s] [-event auto|cycles|cpu-clock] [-freq 99] [-idle-watts W] [-mock-watts W] [-max-watts 500] [-addr 127.0.0.1:7070] [-keep 300]`. Prints three `#` header lines (URL, source/idle/event/interval/keep, the estimate note), then stays quiet; warnings as in `energy`. The collector pushes every interval unfiltered (`energy.Options{}`), and the API filters per request. SIGINT/SIGTERM shut the HTTP server down (5 s) and exit 0; a fatal pipeline error exits 1. A listen address that is not loopback prints a warning (the agent runs as root and the API shows process names and stacks).
  - Tests: httptest for every endpoint over a scripted ring (wrap, since, filters, n cut, defaults, every 400/404/405), concurrent reads while a collector pushes into a wrapping ring (`-race`), ring wrap and concurrency, the client against the real server (including error paths), and `serve` end to end through the real collector loop (`-keep 3` wraps, implausible RAPL interval counted in `/health` with no seq gap, mock workload on the Mac, port taken, collector error → exit 1). Ran the serve, ring and concurrency tests 8× under `-race`: no flakes.
  - Mac smoke run (`bin/ecobpf serve -mock-watts 15 -addr 127.0.0.1:7071`, curl): all six endpoints 200 with data; `/functions?window=3s` summed 3 intervals, 45.02 J active, main.hot 46.7%; `/flame?comm=busyloop` gave `main.main;main.round;main.hot` and `…;main.warm` at 7:3; bad `window` → 400 with the message; SIGINT exited cleanly.
  - No dependencies added (`net/http`, `encoding/json`). Coverage: attrib 100%, energy 100%, export 99.6%, api 98.0%, cmd 94.6%.

## Decisions log
- 2026-12-04 (S10): API types live in their own stdlib-only package (`internal/api`), so clients never import the agent's eBPF code. The ring keeps every interval unfiltered and filters per request, so one agent serves every view. Windows count back from the newest interval (midpoint rule), not from the wall clock. `since` takes the interval seq, not a time (no clock-format questions, no gaps). The stored interval carries functions and stacks in joules (converted once), and the window invariant is rechecked in joules over the window. `/flame` returns a flat list of folded stacks (root→leaf + J); building the tree is the dashboard's job (S11). The S9 backlog item "store sampler health and the invariant per interval" is done for the ring (each `/intervals` entry has `health`, `invariant_ok`, `invariant_err_uj`); the attrib Report itself still has no health.
- 2026-12-04 (S8a): `modernc.org/sqlite` over `ncruces/go-sqlite3` (WASM: SQLite would run as JIT code and show as `[unknown] [anon]` in EcoBPF). Module versions are pinned to ones that keep go.mod at `go 1.25.0`. Hot functions carry `//go:noinline` (convention for S8b's variants too) because EcoBPF names an inlined function by its caller. S8a ships the straightforward versions (re-tokenizing BM25, row-by-row report): S8b registers them as Naive / Row-by-row and adds the faster ones. Students "mark attendance" as a self check-in for today; teachers take the full roll call. Every start reseeds from a fixed seed, so every demo run and every Compare starts from the same data.
- 2026-12-04 (S9): `energy` keeps attrib unchanged and gets the module column through a recording Symbolizer adapter, not a new attrib key, so the data contract and attrib's tests stay as they are. Filters never change the split; they only choose what is shown. A skipped (implausible) RAPL interval also drops its samples, so samples never get matched to the wrong energy. `-mock-watts` falls back to a fake workload only when eBPF is unsupported, so the same flag gives "real stacks + mock joules" on Linux without RAPL.
- 2026-12-04 (docs): Demo app = **On Campus** (replaces S8's /hash /sort /resize demo). A college portal: one Go binary, SQLite (ask before adding the driver), server-rendered HTML, classic college look (navy header, crest, serif headings, bordered tables, blue links). Five thin features with different loads: login with bcrypt (spike), ranked search (medium), roll-call attendance (light), attendance reports with charts (heavy), notice board (idle baseline). **Staff Room** (hidden admin page, crest clicked 5×): compiled-in variants picked through a registry at call time (search: Naive / Optimized / Cached; report builder: Row-by-row / Batched), knobs, traffic control, data size, and Compare (joules per request for two variants under the same load). Joules are read-only from the EcoBPF API; EcoBPF never controls the app. Admin-typed code was rejected (security, muddy readings). The load generator is usable from the CLI and from Staff Room. If time runs short: cut data size first, then knobs. S8 is split into S8a (core) and S8b (Staff Room + loadgen); see PLAN.md.
- 2026-12-03 (S7): `top` percentages are of the filtered weight, not the whole system, so `-pid`/`-comm` match `perf top -p`. The header shows the filter's share of total weight. `-n` cuts after sorting by self; functions with self 0 but a high total (main, callers) still appear when they fit. Kernel-only threads (kworkers) show up as `[kernel]` under their own pid. Module paths print as basenames in the table and in full in JSON.
- 2026-12-03 (S6 fix): `make check` tests with both the host Go and the go.mod Go (`test-min`), because a newer local Go hid a CI failure. Raising go.mod's `go` line would also have fixed CI, but it would only hide the bug: real target binaries can be built with any Go version.
- 2026-12-03 (S6): `Resolve` returns a printable `fn` even on a miss, so the attrib adapter is one line and tables never show empty names. Kernel vs user is decided by the address's top bit (64-bit Linux), so attrib's kernel stacks can later go through the same interface. Inlined Go functions are named by their outer function (gosym `PCToFunc`); that is what perf shows without DWARF too. Frames above the leaf are return addresses and are resolved as given; the `addr−1` fix is in the Backlog for S7.
- 2026-12-03 (S5): bpf2go output is committed (CLAUDE.md rule); CI regenerates and checks it rather than building the Mac's copy. amd64 only. The stack table is cleared on every Read, so a sample that lands between the drain and the clear can lose its stack (`MissingStacks`); double-buffered maps are in the Backlog. The cpu-clock fallback changes the weight unit to ns, which is fine for the shares inside one interval.
- 2026-12-03 (S3): Multi-package sums use a virtual counter, so `EnergySource` keeps its single-counter contract. Under `sudo`, Ubuntu sets HOME=/root, so calibration lands in `/root/.config/ecobpf/`. That is where the root agent reads it; use `-out` to override. Max watts is a flag for now; it moves to the config file when one exists.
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
2. **S3 power** (machine idle, charger plugged in, then under load; `sudo apt install stress-ng` if missing):
   ```sh
   make build
   ls /sys/class/powercap/; cat /sys/class/powercap/*/name   # which zones exist
   sudo bin/ecobpf power -count 15                           # idle: expect a few W, steady
   stress-ng --cpu 0 --timeout 40s &                         # all CPUs busy
   sleep 5; sudo bin/ecobpf power -count 15                  # expect much higher W
   wait
   ```
   Paste the zone list and both power outputs. Note any `warn: reading skipped` lines.
3. **S3 calibrate** (close apps, wait ~1 min for the machine to settle):
   ```sh
   sudo bin/ecobpf calibrate
   sudo cat /root/.config/ecobpf/calibration.json
   ```
   Paste the JSON. `watts` should be close to the idle numbers from step 2, and `rejected` should be 0.

4. **S5 sampler** (`sudo apt install stress-ng` if missing):
   ```sh
   git pull && make build
   uname -r; ls -l /sys/kernel/btf/vmlinux; cat /proc/sys/kernel/perf_event_paranoid
   stress-ng --cpu 0 --timeout 25s &
   sleep 2; sudo bin/ecobpf top -raw -count 5 -n 5           # expect "event cycles", ~99 samples on EVERY cpu, dropped 0
   wait
   sudo bin/ecobpf top -raw -count 3 -n 5                    # idle machine: few samples, most counted as idle
   sudo bin/ecobpf top -raw -event cpu-clock -count 3        # forced fallback: "event cpu-clock", weight ~10101010 ns per sample
   sudo bin/ecobpf top -raw -event cycles -count 1           # must NOT fail on bare metal
   sudo go test -count=1 -run TestPrivilegedSmoke -v ./internal/sampler
   ```
   Paste everything. Note any `warn:` line (a fallback under `auto` on bare metal is a bug) and any non-zero `dropped`, `stack-errors` or `missing-stacks`.

5. **S7 top** (compare with perf; `perf` comes from `linux-tools-$(uname -r)`, installed in VICTUS.md setup):
   ```sh
   git pull && make build busyloop
   bin/busyloop &                                             # prints "busyloop pid N"
   sleep 2; sudo bin/ecobpf top -comm busyloop -count 5       # expect event cycles; main.hot ~70%, main.warm ~30% self
   sudo timeout -s INT 12 perf top -p $(pgrep -x busyloop) --stdio -d 5 -E 10 2>&1 | tail -40   # stops by itself
   sudo perf record -F 99 -p $(pgrep -x busyloop) -o /tmp/bl.data -- sleep 5 && sudo perf report -i /tmp/bl.data --stdio --no-children 2>/dev/null | grep -v '^#' | head -15
   sudo bin/ecobpf top -comm busyloop -count 1 -kernel-detail -n 15           # kernel names, not [unknown]
   sudo bin/ecobpf top -count 2 -n 15                         # whole system: busyloop at the top
   sudo bin/ecobpf top -comm busyloop -count 2 -json | head -c 1500; echo
   kill %1
   ```
   Paste everything. Check: the same two top functions in ecobpf and perf, ratio roughly 70/30 in both, no `warn:` lines (a kallsyms or missing-stacks warning is worth noting, not a failure).

6. **S9 energy** (do item 3 first, so `/root/.config/ecobpf/calibration.json` exists):
   ```sh
   git pull && make build busyloop
   bin/busyloop &                                             # prints "busyloop pid N"
   sleep 2; sudo bin/ecobpf energy -comm busyloop -count 5    # expect event cycles, idle W from calibration.json; main.hot ~70%, main.warm ~30% of self J
   sudo bin/ecobpf energy -count 5 -n 15                      # whole system: busyloop at the top; active J clearly above 0
   sudo bin/ecobpf energy -count 5 -json > /tmp/energy.json
   python3 -c 'import json; [print("package %.2f J  idle %.2f J  active %.3f J  sum %.3f J  invariant_ok %s" % (d["package_j"], d["idle_j"], d["active_j"], sum(p["energy_j"] for p in d["processes"]) + d["unattributed_j"], d["invariant_ok"])) for d in map(json.loads, open("/tmp/energy.json"))]'
   kill %1
   ```
   Paste everything. Check: the 70/30 split, `sum` equal to `active` on every line, `invariant_ok True`, and no `warn:` lines (`interval skipped` or `idle baseline ... above package power` are worth noting, not failures).

7. **S8a On Campus frames** (no loadgen yet: a curl loop is the load; needs `curl`):
   ```sh
   git pull && make build demo
   bin/oncampus &                                             # "listening on http://127.0.0.1:8080 (pid N)"
   sleep 3
   curl -s -c /tmp/oc.jar -o /dev/null -d username=teacher -d password=teacher http://127.0.0.1:8080/login
   ( for i in $(seq 150); do curl -s -b /tmp/oc.jar -o /dev/null http://127.0.0.1:8080/reports/college; curl -s -b /tmp/oc.jar -o /dev/null "http://127.0.0.1:8080/search?q=binary+trees"; curl -s -o /dev/null -d username=teacher -d password=teacher http://127.0.0.1:8080/login; done ) &
   sleep 2; sudo bin/ecobpf top -comm oncampus -count 3 -n 15     # expect named frames, not [unknown]
   sudo bin/ecobpf energy -comm oncampus -count 3 -n 15
   wait %2; kill %1
   ```
   Paste everything. Check: `report.Build`, `search.Rank` and `auth.CheckPassword` (or bcrypt functions under it) show up by name, with high total %. SQLite work shows as `modernc.org/sqlite/lib.*` names. Note any `[unknown]` rows from the oncampus binary.

8. **S10 serve** (do item 3 first; `curl` and `python3` needed):
   ```sh
   git pull && make build busyloop
   bin/busyloop &                                             # prints "busyloop pid N"
   sudo -v                                                    # ask for the password now, so the next line can run in the background
   sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
   sleep 12
   curl -s http://127.0.0.1:7070/api/v1/health; echo                                   # status ok, event cycles, idle_source = the calibration.json path
   curl -s 'http://127.0.0.1:7070/api/v1/functions?window=10s&comm=busyloop&n=5'; echo # main.hot ~70%, main.warm ~30% self_pct
   curl -s 'http://127.0.0.1:7070/api/v1/flame?window=10s&comm=busyloop' | head -c 1500; echo
   curl -s 'http://127.0.0.1:7070/api/v1/functions?window=10s&n=0' | python3 -c 'import json,sys; d=json.load(sys.stdin); w=d["window"]; s=sum(f["self_j"] for f in d["functions"]); print("intervals %d  package %.2f J  active %.3f J  sum %.3f J  invariant_ok %s" % (w["intervals"], w["package_j"], w["active_j"], s + w["unattributed_j"], w["invariant_ok"]))'
   curl -s 'http://127.0.0.1:7070/api/v1/processes?window=10s&n=5'; echo           # busyloop near the top
   sudo pkill -INT -f 'bin/ecobpf serve'; sleep 1; cat /tmp/serve.out
   kill %1
   ```
   Paste everything. Check: 10 intervals in the window, the 70/30 split in `/functions`, `main.main;…;main.hot` stacks in `/flame` (note: `main.round` may be missing above `main.hot`, see the S7 finding), `sum` equal to `active` and `invariant_ok True`, and no `warn:` lines in `serve.out` (a missing-stacks warning is worth noting, not a failure).

## Victus log
_(the teammate pastes command output here, newest first, with date + commit hash)_

## Known risks
- Only one machine has RAPL/PMU, so the hardware feedback loop is slow. Batch Victus checks.
- A laptop near idle sits in RAPL's least accurate regime. Validation workloads must load the CPU.
- Thermals/charger/governor change readings. Log them with every Victus run.
