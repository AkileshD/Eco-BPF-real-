# V10 — S11 dashboard on real data

_Created by the Mac for S11. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

(after V3; needs a desktop browser on the Victus, or an SSH tunnel `ssh -L 7070:127.0.0.1:7070 -L 8080:127.0.0.1:8080 victus` and a browser elsewhere):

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
Pass when: every check above holds, the status bar says `event cycles` and `invariant ok`, and the page keeps up at 1 s with no flicker. If `/flame?window=10s` takes more than ~100 ms or is more than ~1 MB, apply the `min_pct` backlog item (`state/backlog.md`, from S10) in `internal/export`. Record the timings and a screenshot of each tab under "Victus results" in `state/victus.md` (screenshots in `victus/results/`).
