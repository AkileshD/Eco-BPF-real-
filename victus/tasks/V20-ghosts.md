# V20 — Ghost joules, the candidates

_Created by the Mac for S22. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). `ecobpf ghosts` splits what a server uses **outside its requests** into Go's garbage collector, the rest of Go's runtime, HTTP handling, the kernel and the server's own background work, and lists that last part function by function. Every row is an estimate and a **candidate, not proven**: a stack does not show whether somebody needs the result. S23 brings the proof, with races. In the cloud, with **mock watts**, it listed all six wasteful helpers and nothing for the normal versions.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V20
```
It records On Campus under a mixed load, first with its normal versions, then with one wasteful version of every feature.

Pass when (the script checks all of this):
- With the normal versions, less than 1% of On Campus's energy is its own background work.
- With the wasteful versions, all five helpers are listed with the version that started them: `auth.checkOnCore`, `notices.compressAll`, `search.prefetchGuess`, `attendance.recountClass`, `report.rebuildCourse`.
- No function of Go's runtime or HTTP server is among the candidates.
- Requests and the parts outside add up to On Campus's energy, and the share outside requests is the one `/endpoints` gives (within 3 points).

Read `v20-wasteful.txt` yourself: could somebody new to EcoBPF say what to look at first?

Record in `state/victus.md`: the share outside requests with the normal and the wasteful versions, and each helper's joules and share. S23 compares these with the race results: which candidates were real waste, and which were false alarms.
