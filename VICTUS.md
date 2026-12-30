# VICTUS.md — working on the Victus

The Victus is the only machine with real power counters (RAPL) and CPU counters (PMU). It runs **its own Claude Code sessions** on the same repo as the Mac: `git pull`, work, `make check`, commit, push. It is not a "run and report back" machine:

- It **fixes** eBPF, sampler, RAPL and other Linux-only bugs itself, on the real hardware, and verifies the fix there (`make check`, then the real sampler and real RAPL, with no `-mock-watts`).
- It can take **any session in `PLAN.md`** whose machine is `Victus` or `Either`, not only checks.
- The Victus tasks (section 4, one file each in `victus/tasks/`) are its standing work list: run each task, and if it fails, find the cause and fix it in the same session.

## MANDATORY: a run counts only when its results are in a file, committed and pushed

The owner's rule (2026-12-26), for **every** run on this machine that gives a number: Victus tasks, races, sessions, and things tried by hand. No exceptions, and never "later".

1. **All data in one folder.** `victus/results/<UTC time>-<commit>/` gets the full output of every command and the exact commands. `scripts/victus.sh` makes the folder itself; for a run by hand, make it first and add a `commands.txt`. What went to `/tmp` is copied there before the next step, because a reboot deletes `/tmp`.
2. **The results in one table,** in `state/victus.md` under "Victus results", newest first, one row for each test:

   | Date, commit | Test | Result | Key numbers | Raw data |
   |---|---|---|---|---|
   | `<date>`, `<commit>` | V5 | PASS, FAIL or CHECK | `<what>` `<number>` `<unit>` (`<n>` runs, `<lowest>` to `<highest>`) | `victus/results/<folder>/<file>` |

3. **Compact.** Only the numbers that the task file asks for, no stories. Raw files over 1 MB are compressed with `gzip`.
4. **Clear.** Every number has its unit, how many runs it comes from, and the lowest and highest of them. Per-function numbers are called estimates.
5. **Correct.** Copy numbers from the saved files, never from memory or the chat, and read each row once more against its file before the commit. A run with `-mock-watts` is not a result. Runs that failed or look odd are written down too: nothing is deleted, left out, or repeated until it looks good. If a number changes later, add a new row and say which one it replaces.
6. **Commit and push right after the run,** before the next run and before any fix:
   ```sh
   git add victus/results state/victus.md
   git commit -m "V<n>: <the result in a few words>"
   git pull --rebase && git push
   ```
7. **A session is not finished** while `git status --short victus state/victus.md` prints anything. A number that is not in a pushed file does not exist: not for the paper, not for a slide, not for `STATE.md`.

The rules in `CLAUDE.md` apply here unchanged (session scope, ask before adding a dependency or changing a locked decision or data contract, `make check`, "estimate" not "measured"). Follow its "Two machines" rule too.

---

## 0. Start here: one command runs every open task (2026-12-30)

No Victus result is in this repo yet, so all hardware tasks are open. One command runs those that need no hands, about an hour in all. Plug the charger in, close other apps and leave the laptop alone:

```sh
cd ~/ecobpf && git pull
make build busyloop demo loadgen lab             # as your user, not root
sudo env "PATH=$PATH" scripts/victus.sh todo
```

1. **It says first what it is going to do:** which tasks, how long they take, and what is missing for others (Caddy, Redis, Postgres, Docker or Podman; the task files say how to get them). Ctrl+C in the first 10 seconds stops it. If an installed agent runs, it has a break until the end.
2. **When it is over, record it** as in "MANDATORY" above: fill in the table, commit and push the results. Do that before you fix anything.
3. **Then the same command again** (up to 90 minutes). It runs only what is left: what failed, what was missing, V22, which needs V21's predictions committed first, and **V16, every number for the paper**, which waits for the tasks it builds on. V16 needs no typing any more: all its raw data and the table `v16-numbers.txt` are in the folder of the run. A task that ended in CHECK is not repeated; look at its logs once.
4. **By hand after that:** V28 (it records for 3 days, so start it early), V33, V34, the second half of V30, and steps 1 and 6 of V15. V10 and V13 are obsolete.

S14 and S15 come before all this: `state/mac.md` → "Notes for the Victus". `scripts/victus.sh V38` does the first half of S15 (why full load draws so few watts), and it is part of `todo`. Once everything is recorded, delete this section in a small commit of its own (pull first, push at once).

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
make bpf-check                    # regenerates; fails if the Go bindings differ, keeps the committed .o
make build && sudo bin/ecobpf doctor
```

---

## 2. Starting a Victus session

1. Machine conditions: charger plugged in, other apps closed, about a minute to settle.
2. Get the latest code and read the handoff:
   ```sh
   cd ~/ecobpf && git pull
   ```
   Read `CLAUDE.md`, `STATE.md`, `state/victus.md` (your own log), `state/mac.md` (the Mac's "In progress" and "Files held"), `PLAN.md`, then this file.
3. Pick work tagged `Victus` or `Either` that the Mac is not holding (`state/mac.md` → "In progress", "Files held"). Then claim it in **your own** file, `state/victus.md` ("In progress" + "Files held"), and commit and push the claim.
4. Start Claude Code with the same start-of-session line as on the Mac (PLAN.md → "Session prompt template"), plus "on the Victus". It restates the goal and "Done when" in 3 lines, then works.
5. Log the conditions once per session (charger, governor, temperature): `sudo scripts/doctor.sh > /tmp/doctor.txt 2>&1`.

## 3. Finishing a Victus session

1. `make check` passes.
2. Verify on the real hardware: the task's or session's own commands, with the real sampler (`-event auto` must pick `cycles`) and real RAPL. Never use `-mock-watts` here.
3. Update `state/victus.md` (only that file): add a Done entry that names the machine (`**V5 (2026-12-20, Victus):**`), check that every run of the session is recorded and pushed as in "MANDATORY" above (the numbers are evidence for the paper), tick the task, clear "In progress" and "Files held", and set "Next session". New decisions go to `state/decisions.md`, new backlog lines to the end of `state/backlog.md`.
4. Commit `S<n>: <summary>` or `V<n>: <summary>`, then push. If the push is rejected: `git pull --rebase`, run `make check` again, then push. The handoff files can't conflict (each machine writes its own; decisions and backlog merge with `union`); a conflict anywhere else means both machines touched the same file, which the claims should have prevented: keep both changes and say so in your Done entry.

## 4. Victus tasks

Each task is one file in `victus/tasks/` (`V01-doctor.md` … ), with its commands and pass criteria. The Mac creates a task file when a Mac session needs a hardware check, and names it under "Notes for the Victus" in `state/mac.md` (the folder is the task list; `state/victus.md` ticks what passed); after that only the Victus edits the file (to fix a command or a criterion). Run them in order: later tasks reuse earlier results (V3 writes the calibration that V6, V8 and V9 read). If a check fails, fix the cause here (section 5) and run it again.

**Fast path: `scripts/victus.sh`** runs the tasks that need no hands and writes a summary with PASS / FAIL / CHECK and the key numbers:
```sh
cd ~/ecobpf && git pull
make build busyloop demo loadgen           # as your user (root often has no Go)
sudo env "PATH=$PATH" scripts/victus.sh todo   # every task that has no result yet (section 0)
sudo scripts/victus.sh                     # V1 to V9, V11 and V14 (~12 min)
sudo scripts/victus.sh V12                 # the six energy-redundant races (~6 min)
sudo scripts/victus.sh V4 V5               # or any subset
```
It never uses `-mock-watts`, saves every command's output under `victus/results/<UTC time>-<commit>/` (with `summary.md`), backs up and restores root's `config.json`, and writes the calibration (V3) where the agent reads it. PASS means the automatic criteria hold; CHECK means a person must look (perf output, screenshots); FAIL names the criterion that broke. Then open the failing task's file and work through it. Then do what "MANDATORY" at the top says, right after the run.

V30 (the dashboard, instead of V10 and V13) and V15 need a browser (on the Victus, or over `ssh -L 7070:127.0.0.1:7070 -L 8080:127.0.0.1:8080 victus`).

## 5. Fixing on the Victus

1. Record and push the failed run first ("MANDATORY" at the top). Then reproduce the failure, and save the exact command and output in the same folder.
2. Where you can, write a test that fails without the fix: a fake sysfs tree, scripted RAPL, `sampler.Mock`, or a privileged Linux-only test. The Mac and CI must keep passing.
3. Fix it. If `internal/bpf/sampler.bpf.c` changed, run `make generate` and commit the regenerated Go bindings and `.o`.
4. `make check`, then run the task's commands again on the hardware with no mock watts.
5. Record the cause and the fix in the Done entry. If the fix needs files the Mac currently holds (`state/mac.md` → "Files held"), stop, write what you found under "Next session" in `state/victus.md`, and push. Don't edit those files.

## 6. Troubleshooting

| What you see | What to do |
|---|---|
| `permission denied`, `operation not permitted`, or `run as root` | Run it with `sudo` (see "sudo and Claude Code" above). |
| `sudo: go: command not found` | `sudo env "PATH=$PATH" go test ...` |
| `no RAPL`, or `/sys/class/powercap` empty or missing | `sudo modprobe intel_rapl_msr`. If it's still missing, check the BIOS for a power-reporting/RAPL setting, and record what you found in `state/victus.md`. |
| `go: command not found` (without sudo) | `source ~/.bashrc`, or open a new terminal. |
| `git pull` refuses because of local changes | `git stash`, `git pull`, `git stash pop`, then resolve. A changed `internal/bpf/sampler_x86_bpfel.o` after `make generate` is only your clang's output: `git checkout -- internal/bpf/sampler_x86_bpfel.o` (or use `make bpf-check`), unless you changed `sampler.bpf.c`. |
| `sudo scripts/victus.sh` says a binary is missing or stale | `make build busyloop demo loadgen` as your user first (root often has no Go). |
| A command seems stuck | Wait 2 minutes, press Ctrl+C, and treat it as a failure to investigate. |
