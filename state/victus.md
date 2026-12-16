# state/victus.md — the Victus's handoff log

**Only Victus sessions edit this file.** The Mac reads it and never writes it (its own log is `state/mac.md`). Shared, slow-changing facts live in `STATE.md`; decisions in `state/decisions.md`; backlog lines in `state/backlog.md`. See CLAUDE.md → "Two machines" and VICTUS.md.

**In progress** _(claim here before starting, commit + push the claim, clear it when done)_: —

**Files held** _(paths this machine is changing right now; the Mac must not touch them)_: —

**Next session (Victus):** run `scripts/victus.sh` (VICTUS.md §4), then fix what fails, task by task. Then V10 + V13 in a browser, then V14 (endpoints on real On Campus stacks), then S13.

## Victus tasks
_The task list is the folder `victus/tasks/`: every file there is a task (commands + pass criteria). The Mac adds a task as a new file and names it under "Notes for the Victus" in `state/mac.md`; the Victus adds it to this list when it first sees it and ticks it when it passes on the hardware with no mock watts._

- [ ] V1 doctor (S2) · [ ] V2 power (S3) · [ ] V3 calibrate (S3) · [ ] V4 sampler (S5) · [ ] V5 top vs perf (S7)
- [ ] V6 energy (S9) · [ ] V7 On Campus frames (S8a) · [ ] V8 serve (S10) · [ ] V9 Race winner on real joules (S8b)
- [ ] V10 dashboard on real data (S11) · [ ] V11 doctor discovery + config file (M1) · [ ] V12 energy-redundant races (M2)
- [ ] V13 overview names + Staff Room power (M3) · [ ] V14 per-endpoint joules + new doctor checks (M4)

## Victus results
_Newest first: date, commit, conditions from doctor.sh (charger, governor, temperature), key numbers. Evidence for the paper. Raw logs go in `victus/results/<UTC time>-<commit>/` (written by `scripts/victus.sh`); commit them with the entry._

## Done (Victus), oldest first
_Append new entries at the end. Every entry names the machine: `**V5 (2026-12-20, Victus):**`._
