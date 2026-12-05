# VICTUS.md — working on the Victus

The Victus is the only machine with real power counters (RAPL) and CPU counters (PMU). It runs **its own Claude Code sessions** on the same repo as the Mac: `git pull`, work, `make check`, commit, push. It is not a "run and report back" machine:

- It **fixes** eBPF, sampler, RAPL and other Linux-only bugs itself, on the real hardware, and verifies the fix there (`make check`, then the real sampler and real RAPL, with no `-mock-watts`).
- It can take **any session in `PLAN.md`** whose machine is `Victus` or `Either`, not only checks.
- The Victus tasks (V1–V9, section 4) are its standing work list: run each task, and if it fails, find the cause and fix it in the same session.

The rules in `CLAUDE.md` apply here unchanged (session scope, ask before adding a dependency or changing a locked decision or data contract, `make check`, "estimate" not "measured"). Follow its "Two machines" rule too.

---

## 1. One-time setup (Ubuntu, x86_64)

**Kernel:** must be 5.15 or newer, with BTF:
```sh
uname -r                          # e.g. 6.8.0-45-generic is fine, 5.4.0-... is not
ls -l /sys/kernel/btf/vmlinux     # must exist (CO-RE needs it)
```

**Tools** (`linux-tools-*` gives `bpftool` and `perf`; `linux-headers-*` gives the kernel headers; `lm-sensors` lets doctor show the CPU temperature):
```sh
sudo apt update
sudo apt install -y git make curl python3 clang llvm libbpf-dev \
  linux-headers-$(uname -r) linux-tools-common linux-tools-$(uname -r) \
  stress-ng lm-sensors
```

**Go:** at least the version on the `go` line of `go.mod` (currently `1.25.0`). Ubuntu's own Go is often too old:
```sh
cd ~
wget https://go.dev/dl/go1.25.0.linux-amd64.tar.gz
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go1.25.0.linux-amd64.tar.gz
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
source ~/.bashrc
go version                        # go1.25.0 linux/amd64
```

**Claude Code:** install it (see the Claude Code docs; the native installer is `curl -fsSL https://claude.ai/install.sh | bash`) and sign in.

**The repo, with push access** (an SSH key or `gh auth login` on this machine; the Victus pushes its own commits):
```sh
cd ~
git clone https://github.com/AkileshD/Eco-BPF-real-.git ecobpf
cd ecobpf
git config user.name  "Your Name"
git config user.email "you@example.com"
```

**RAPL permissions.** `energy_uj` is root-only on current kernels, so `ecobpf power|calibrate|energy|serve|doctor` run under `sudo`. Don't `chmod` the powercap files. If `/sys/class/powercap` is empty, run `sudo modprobe intel_rapl_msr` (Intel, and AMD on recent kernels).

**sudo and Claude Code.** Claude Code can't type a sudo password. For a command that needs root, Claude writes the exact line, the person at the Victus runs it in a terminal with its output saved to a file (`... > /tmp/<name>.txt 2>&1`), and Claude reads the file. Never add a blanket `NOPASSWD` rule. If you want a narrow sudoers rule for `bin/ecobpf`, that is the owner's call, not Claude's.

**Docker (optional):** only for `make generate-docker` (the pinned clang that made the committed `.o`). Plain `make generate` with the apt clang is fine: CI fails only if the Go bindings differ, and only warns if the `.o` differs.

**Setup check:**
```sh
make check                        # must pass on a fresh clone
make generate && git status       # Go bindings unchanged
make build && sudo bin/ecobpf doctor
```

---

## 2. Starting a Victus session

1. Machine conditions: charger plugged in, other apps closed, about a minute to settle.
2. Get the latest code and read the handoff:
   ```sh
   cd ~/ecobpf && git pull
   ```
   Read `CLAUDE.md`, `STATE.md` (especially "In progress" and "Next session"), `PLAN.md`, then this file.
3. Pick work tagged `Victus` or `Either` that the Mac is not holding (see "In progress"). Then claim it: write the session and the files it will touch under "In progress", and commit and push the claim.
4. Start Claude Code with the same start-of-session line as on the Mac (PLAN.md → "Session prompt template"), plus "on the Victus". It restates the goal and "Done when" in 3 lines, then works.
5. Log the conditions once per session (charger, governor, temperature): `sudo scripts/doctor.sh > /tmp/doctor.txt 2>&1`.

## 3. Finishing a Victus session

1. `make check` passes.
2. Verify on the real hardware: the task's or session's own commands, with the real sampler (`-event auto` must pick `cycles`) and real RAPL. Never use `-mock-watts` here.
3. Update `STATE.md`: add a Done entry that names the machine (`**V5 (2026-12-20, Victus):**`) with notes and decisions, record the key numbers under "Victus results" (they are evidence for the paper), mark the task in "Victus tasks", clear "In progress", and set "Next session".
4. Commit `S<n>: <summary>` or `V<n>: <summary>`, then push. If the push is rejected: `git pull --rebase`, resolve conflicts (usually `STATE.md`), run `make check` again, then push.

## 4. Victus tasks

Run them in order: later tasks reuse earlier results (V3 writes the calibration that V6, V8 and V9 read). Vn is the former "Victus queue" item n, so older STATE.md entries that say "item 5" mean V5. Each task is a session: run it, and if a check fails, fix the cause here (section 5) and run it again.

**V1 — S2 doctor.**
```sh
make doctor                       # as your user: expect rapl WARN "not readable", root WARN
sudo scripts/doctor.sh            # as root: expect every line OK (cpu vendor WARN if AMD)
```
Pass when: root sees every line OK. Record the `lscpu` vendor: it answers the Intel/AMD open item.

**V2 — S3 power.** Machine idle, then under load:
```sh
make build
ls /sys/class/powercap/; cat /sys/class/powercap/*/name   # which zones exist
sudo bin/ecobpf power -count 15                           # idle: a few W, steady
stress-ng --cpu 0 --timeout 40s &                         # all CPUs busy
sleep 5; sudo bin/ecobpf power -count 15                  # much higher W
wait
```
Pass when: the zone list matches what `rapl.Sysfs` picked, idle is steady, load is clearly higher, and there are no `warn: reading skipped` lines. If not, the fix is in `internal/rapl` (zone discovery, wrap, plausibility).

**V3 — S3 calibrate.** Close apps, wait about a minute:
```sh
sudo bin/ecobpf calibrate
sudo cat /root/.config/ecobpf/calibration.json
```
Pass when: `watts` is close to V2's idle numbers and `rejected` is 0.

**V4 — S5 sampler.**
```sh
make build
uname -r; ls -l /sys/kernel/btf/vmlinux; cat /proc/sys/kernel/perf_event_paranoid
stress-ng --cpu 0 --timeout 25s &
sleep 2; sudo bin/ecobpf top -raw -count 5 -n 5           # "event cycles", ~99 samples on EVERY cpu, dropped 0
wait
sudo bin/ecobpf top -raw -count 3 -n 5                    # idle machine: few samples, most counted as idle
sudo bin/ecobpf top -raw -event cpu-clock -count 3        # forced fallback: "event cpu-clock", weight ~10101010 ns per sample
sudo bin/ecobpf top -raw -event cycles -count 1           # must NOT fail on bare metal
sudo env "PATH=$PATH" go test -count=1 -run TestPrivilegedSmoke -v ./internal/sampler
```
Pass when: all of the above, with no `warn:` line. A cycles fallback under `auto` on bare metal is a bug: fix it in `internal/sampler` or `internal/bpf`. Non-zero `dropped`, `stack-errors` or `missing-stacks`: find out why, and fix it or record why it is expected.

**V5 — S7 top vs perf.**
```sh
make build busyloop
bin/busyloop &                                             # prints "busyloop pid N"
sleep 2; sudo bin/ecobpf top -comm busyloop -count 5       # event cycles; main.hot ~70%, main.warm ~30% self
sudo timeout -s INT 12 perf top -p $(pgrep -x busyloop) --stdio -d 5 -E 10 2>&1 | tail -40
sudo perf record -F 99 -p $(pgrep -x busyloop) -o /tmp/bl.data -- sleep 5 && sudo perf report -i /tmp/bl.data --stdio --no-children 2>/dev/null | grep -v '^#' | head -15
sudo bin/ecobpf top -comm busyloop -count 1 -kernel-detail -n 15           # kernel names, not [unknown]
sudo bin/ecobpf top -count 2 -n 15                         # whole system: busyloop at the top
sudo bin/ecobpf top -comm busyloop -count 2 -json | head -c 1500; echo
kill %1
```
Pass when: ecobpf and perf show the same two top functions at roughly 70/30, and there are no `warn:` lines. A kallsyms or missing-stacks warning is a finding, not a failure. `main.round` missing is the known frameless-leaf gap (PLAN.md Backlog); check that perf shows the same gap.

**V6 — S9 energy** (after V3):
```sh
make build busyloop
bin/busyloop &
sleep 2; sudo bin/ecobpf energy -comm busyloop -count 5    # event cycles, idle W from calibration.json; ~70/30 of self J
sudo bin/ecobpf energy -count 5 -n 15                      # whole system: busyloop at the top; active J clearly above 0
sudo bin/ecobpf energy -count 5 -json > /tmp/energy.json
python3 -c 'import json; [print("package %.2f J  idle %.2f J  active %.3f J  sum %.3f J  invariant_ok %s" % (d["package_j"], d["idle_j"], d["active_j"], sum(p["energy_j"] for p in d["processes"]) + d["unattributed_j"], d["invariant_ok"])) for d in map(json.loads, open("/tmp/energy.json"))]'
kill %1
```
Pass when: the split is 70/30, `sum` equals `active` on every line, `invariant_ok True`, and there are no `warn:` lines (`interval skipped` or `idle ... above package` are findings to explain).

**V7 — S8a On Campus frames.**
```sh
make build demo
bin/oncampus &
sleep 3
curl -s -c /tmp/oc.jar -o /dev/null -d username=teacher -d password=teacher http://127.0.0.1:8080/login
( for i in $(seq 150); do curl -s -b /tmp/oc.jar -o /dev/null http://127.0.0.1:8080/reports/college; curl -s -b /tmp/oc.jar -o /dev/null "http://127.0.0.1:8080/search?q=binary+trees"; curl -s -o /dev/null -d username=teacher -d password=teacher http://127.0.0.1:8080/login; done ) &
sleep 2; sudo bin/ecobpf top -comm oncampus -count 3 -n 15
sudo bin/ecobpf energy -comm oncampus -count 3 -n 15
wait %2; kill %1
```
Pass when: the report builder, search ranker and `auth.CheckPassword` (or bcrypt under it) show up by name with a high total %, and SQLite shows as `modernc.org/sqlite/lib.*`. Any `[unknown]` rows from the oncampus binary are a symbolizer bug to fix (`internal/symbol`).

**V8 — S10 serve** (after V3):
```sh
make build busyloop
bin/busyloop &
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
sleep 12
curl -s http://127.0.0.1:7070/api/v1/health; echo
curl -s 'http://127.0.0.1:7070/api/v1/functions?window=10s&comm=busyloop&n=5'; echo
curl -s 'http://127.0.0.1:7070/api/v1/flame?window=10s&comm=busyloop' | head -c 1500; echo
curl -s 'http://127.0.0.1:7070/api/v1/functions?window=10s&n=0' | python3 -c 'import json,sys; d=json.load(sys.stdin); w=d["window"]; s=sum(f["self_j"] for f in d["functions"]); print("intervals %d  package %.2f J  active %.3f J  sum %.3f J  invariant_ok %s" % (w["intervals"], w["package_j"], w["active_j"], s + w["unattributed_j"], w["invariant_ok"]))'
curl -s 'http://127.0.0.1:7070/api/v1/processes?window=10s&n=5'; echo
sudo pkill -INT -f 'bin/ecobpf serve'; sleep 1; cat /tmp/serve.out
kill %1
```
Pass when: `/health` shows status ok, event cycles and the calibration path; the window has 10 intervals; `/functions` splits 70/30; `/flame` has `main.main;…;main.hot`; `sum` equals `active` with `invariant_ok True`; and `serve.out` has no `warn:` lines.

**V9 — S8b Staff Room Compare** (after V3). This is where real joules decide the Compare winner. M2 replaced the Staff Room's forms with a JSON API (`/staff-room/api/`), and Compare is now called a Race; the commands below use the API:
```sh
make build demo loadgen
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 8
J=/tmp/oc-admin.jar; U=http://127.0.0.1:8080; H='Content-Type: application/json'
curl -s -c $J -o /dev/null -d username=admin -d password=admin $U/login
last() { curl -s $U/staff-room/status.json | python3 -c 'import json,sys; c=json.load(sys.stdin)["compare"]["last"]; print("Winner:", c["winner"] or "-", round(c["saving_pct"]), "%", c["note"]); [print(" ", p["variant"]["name"], p["requests"], "req", p["j_per_request"], "J/req", round(p["ms_per_request"], 3), "ms/req", p["note"]) for p in c["phases"]]'; }
waitrace() { sleep 2; while curl -s $U/staff-room/status.json | grep -q '"running":true'; do sleep 2; done; last; }
curl -s -b $J -H "$H" -d '{"action":"apply","users":4,"rate":0,"mix":{"search":8,"attendance":1,"report":1}}' $U/staff-room/api/traffic; echo
curl -s -b $J -H "$H" -d '{"slot":"search","a":"naive","b":"optimized","settle":3,"run":20}' $U/staff-room/api/race; echo; waitrace
curl -s -b $J -H "$H" -d '{"slot":"report","a":"rowbyrow","b":"batched","settle":3,"run":20}' $U/staff-room/api/race; echo; waitrace
bin/loadgen -duration 20s -every 5s &
sleep 5; sudo bin/ecobpf energy -comm oncampus -count 3 -n 15
wait %3
kill %2; sudo pkill -INT -f 'bin/ecobpf serve'; sleep 1; cat /tmp/serve.out /tmp/oncampus.out
```
Pass when: both races show J/request for both variants and a `Winner:` line, with Optimized beating Naive and Batched beating Row-by-row by a clear %; `search.rankNaive` and `report.buildRowByRow` show by name in `energy`; and loadgen shows 0 errors. "EcoBPF saw no samples of ..." here is a bug (pid filter, symbol name, or window), so fix it.

**V10 — S11 dashboard on real data** (after V3; needs a desktop browser on the Victus, or an SSH tunnel `ssh -L 7070:127.0.0.1:7070 -L 8080:127.0.0.1:8080 victus` and a browser elsewhere):
```sh
make build demo loadgen
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 5; bin/loadgen -duration 10m > /tmp/loadgen.out 2>&1 &
sleep 15
for p in 'flame?window=10s' 'flame?window=5m' 'functions?window=1s&n=500' 'intervals?since=0'; do curl -s -o /dev/null -w "$p %{time_total}s %{size_download}B\n" "http://127.0.0.1:7070/api/v1/$p"; done
curl -s http://127.0.0.1:8080/staff-room/status.json | head -c 300; echo
```
Then open `http://127.0.0.1:7070/` and go through every tab: Live (real package watts, idle band = the calibration watts, On Campus's active variants), Flamegraph (On Campus stacks; zoom, hover, search `rank`), Functions (`search.rankNaive` or the active variant by name; click it: callers/callees and the J-per-interval chart fill in), Processes (click `oncampus`: the chip filters Live, Flamegraph and Functions), Variants (switch a version in the Staff Room, `http://127.0.0.1:8080/staff-room` as admin: the Variants tab follows within 2 s, a marker appears on Live, and "Total J, 10 s" shows a number, not `–`; run a Race there: its result shows here), Advisor ("not configured"). Then switch to Light and check the same tabs. Stop with `kill %3 %2; sudo pkill -INT -f 'bin/ecobpf serve'`.
Pass when: every check above holds, the status bar says `event cycles` and `invariant ok`, and the page keeps up at 1 s with no flicker. If `/flame?window=10s` takes more than ~100 ms or is more than ~1 MB, apply the `min_pct` backlog item (PLAN.md, from S10) in `internal/export`. Record the timings and a screenshot of each tab under "Victus results".

**V11 — M1 doctor RAPL discovery and config file** (after V1). M1 switched `doctor` from the fixed path `intel-rapl:0` to `rapl.NewSysfs`, the discovery `power` uses, and added a config file; both were tested only on fake trees and the Mac:
```sh
make build
for z in /sys/class/powercap/*/; do echo "$z $(cat $z/name)"; done   # the real zones
sudo bin/ecobpf doctor | grep rapl                                  # e.g. OK  rapl  package-0 readable (/sys/class/powercap/intel-rapl:0), max range ... uJ
sudo bin/ecobpf power -count 2 | head -3                            # the source name power uses
sudo mkdir -p /root/.config/ecobpf
echo '{"power": {"interval": "500ms"}}' | sudo tee /root/.config/ecobpf/config.json
sudo bin/ecobpf power -count 4                                      # 4 readings at 0.5 s from the config
sudo bin/ecobpf power -count 2 -interval 1s                          # the flag wins: 1 s
sudo rm /root/.config/ecobpf/config.json
```
Pass when: the doctor `rapl` line names the same package zone(s) as `power` (and as the `package-N` zones in the listing, never `psys` or an `mmio` zone), and the config interval applies under `sudo` while the flag overrides it. If `sudo` keeps your own HOME, the file goes in `~/.config/ecobpf/` instead: record which.

**V12 — M2 energy-redundant versions on real joules** (after V9). M2 added a version tagged "Energy-redundant" to every feature: quick for the user, wasteful in energy. Most do their extra work on spare cores after the answer (`demo/app/spare`), under helper functions that Compare adds to the variant (`variant.Info.Helpers`). On the Mac only the latency side could be checked:
```sh
make build demo loadgen
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 8
J=/tmp/oc-admin.jar; U=http://127.0.0.1:8080; H='Content-Type: application/json'
curl -s -c $J -o /dev/null -d username=admin -d password=admin $U/login
race() {  # slot, version A, version B, load action
  curl -s -o /dev/null -b $J -H "$H" -d "{\"action\":\"start\",\"users\":8,\"rate\":40,\"mix\":{\"$4\":4,\"notices\":1}}" $U/staff-room/api/traffic
  curl -s -o /dev/null -b $J -H "$H" -d "{\"slot\":\"$1\",\"a\":\"$2\",\"b\":\"$3\",\"settle\":3,\"run\":20}" $U/staff-room/api/race
  sleep 2; while curl -s $U/staff-room/status.json | grep -q '"running":true'; do sleep 2; done
  curl -s $U/staff-room/status.json | python3 -c 'import json,sys; c=json.load(sys.stdin)["compare"]["last"]; print(c["slot"], "Winner:", c["winner"] or "-", round(c["saving_pct"]), "%", c["note"]); [print(" ", p["variant"]["name"], p["requests"], "req", p["j_per_request"], "J/req", round(p["ms_per_request"], 3), "ms/req", p["note"]) for p in c["phases"]]'
}
race notices standard precompress notices
race login standard everycore login
race search optimized prefetch search
race search naive allcores search
race attendance standard recount attendance
race report batched rebuildall report
curl -s -b $J -H "$H" -d '{"slot":"search","variant":"prefetch"}' $U/staff-room/api/variant; echo
curl -s -b $J -H "$H" -d '{"action":"start","users":8,"rate":40,"mix":{"search":4}}' $U/staff-room/api/traffic; echo
sleep 8; curl -s -b $J $U/staff-room/api/state | python3 -c 'import json,sys; print(json.load(sys.stdin)["live_energy"])'
sudo bin/ecobpf energy -comm oncampus -count 2 -n 20 | grep -E 'prefetch|rankOptimized'
curl -s -b $J -H "$H" -d '{"action":"stop"}' $U/staff-room/api/traffic; echo
kill %2; sudo pkill -INT -f 'bin/ecobpf serve'; sleep 1; cat /tmp/oncampus.out
```
Then open `http://127.0.0.1:8080/staff-room` as admin (Simple view): play "Library hour", switch Search ranking between Optimized and Prefetch, and watch the Power column and the top bar's "App power".
Pass when: the redundant version loses every race on J/request (no "No winner"), with a clear % (record each); its ms/request stays close to its rival's at rate 40 (record both; the Mac at a saturating 100 req/s gave login 52 → 76 ms and report 189 → 282 ms, the others within 0.1 ms; Naive vs All cores: All cores faster); `search.prefetchGuess` shows by name in `energy`; `live_energy.slots.search` is above 0; and the Staff Room's Power column moves within a few seconds of a switch. A redundant version that wins, or J/request that ignores its helper, is a bug: check `variant.Info.Helpers` and Compare's `Owns`.

**V13 — M3 dashboard overview and Staff Room table on real data** (after V10, V12). M3 made Live a plain-language overview and the Staff Room a compact table. On the Mac the mock agent never samples On Campus, so the On Campus names and the Staff Room's Power column could only be checked as "—" and in node tests (`friendlyName`, `variantJ`, `movers`):
```sh
make build demo loadgen
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 5; bin/loadgen -duration 10m -rate 40 > /tmp/loadgen.out 2>&1 &
```
Open `http://127.0.0.1:8080/staff-room` as admin and pick "Library hour" from the Scenario menu. Open `http://127.0.0.1:7070/#live` next to it. In the Staff Room, switch Search ranking Naive → Optimized → Prefetch (about 30 s each).
Pass when:
- Live's "What's using energy" names On Campus rows by feature and version (e.g. "Search ranking: Naive", function name small under it); Prefetch's helper shows as "Search ranking: Energy-redundant (prefetch) (background)".
- Each switch appears under "What changed" within 2 s, and after ~20 s the search function shows as a mover (▲/▼ with J per 10 s).
- The Variants tab's "J, 10 s" for Search ranking is a number (not `–`) and, for Prefetch, includes the helper (compare with `sudo bin/ecobpf energy -comm oncampus -count 1 -n 30`).
- The Staff Room's Power column and "App" readout show watts, and the switch moves the 60 s trend with a marker at the switch.
- At 800 px wide, neither page's top bar wraps, and the dashboard footer still shows "per-function joules are estimates".
Stop with `kill %3 %2; sudo pkill -INT -f 'bin/ecobpf serve'`. Record a screenshot of Live and of the Staff Room under "Victus results".

## 5. Fixing on the Victus

1. Reproduce the failure, and save the exact command and output under `/tmp`.
2. Where you can, write a test that fails without the fix: a fake sysfs tree, scripted RAPL, `sampler.Mock`, or a privileged Linux-only test. The Mac and CI must keep passing.
3. Fix it. If `internal/bpf/sampler.bpf.c` changed, run `make generate` and commit the regenerated Go bindings and `.o`.
4. `make check`, then run the task's commands again on the hardware with no mock watts.
5. Record the cause and the fix in the Done entry. If the fix needs files the Mac currently holds (STATE.md → "In progress"), stop, write what you found under "Next session", and push. Don't edit those files.

## 6. Troubleshooting

| What you see | What to do |
|---|---|
| `permission denied`, `operation not permitted`, or `run as root` | Run it with `sudo` (see "sudo and Claude Code" above). |
| `sudo: go: command not found` | `sudo env "PATH=$PATH" go test ...` |
| `no RAPL`, or `/sys/class/powercap` empty or missing | `sudo modprobe intel_rapl_msr`. If it's still missing, check the BIOS for a power-reporting/RAPL setting, and record what you found in STATE.md. |
| `go: command not found` (without sudo) | `source ~/.bashrc`, or open a new terminal. |
| `git pull` refuses because of local changes | `git stash`, `git pull`, `git stash pop`, then resolve. |
| A command seems stuck | Wait 2 minutes, press Ctrl+C, and treat it as a failure to investigate. |
