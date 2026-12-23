# V19 — Before and after

_Created by the Mac for S20. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). `ecobpf record` saves 20 s of a running agent to a file, and `ecobpf compare` says what changed between two files: a list in the terminal, and two flamegraphs in one SVG (green uses less, red uses more). It was checked in the cloud with **mock watts**, which are the same at any load. Only the Victus can show whether the watts really fall.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V19
```
It records On Campus's search with Naive, then with Optimized, at 40 searches per second, compares the two files, and then races the same pair in the Staff Room.

Pass when (the script checks all of this):
- Optimized uses less energy per request than Naive.
- The list shows `rankNaive` gone and `rankOptimized` new. Its lines add up to the change of the total, and the totals match the recorded files.
- The energy per request of each version is close to the race's (within 25% for Naive, 50% for the much smaller Optimized). The race computes it in another way: from `/functions` and On Campus's own request counter. If not, the script says CHECK: look at both logs before you trust either.

Then look at two things yourself:
- `v19.svg` in a browser. Could somebody new to EcoBPF say what changed?
- `v19-compare-all.txt`: the whole machine in watts. The watts should fall with Optimized. With mock watts they can't.

Record in `state/victus.md`: joules per request of both versions here and in the race, and the watts of the whole machine. The picture is a candidate for the paper and the slides.
