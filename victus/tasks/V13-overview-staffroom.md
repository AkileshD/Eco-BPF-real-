# V13 — M3 dashboard overview and Staff Room table on real data

_Created by the Mac for M3. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

(after V10, V12). M3 made Live a plain-language overview and the Staff Room a compact table. On the Mac the mock agent never samples On Campus, so the On Campus names and the Staff Room's Power column could only be checked as "—" and in node tests (`friendlyName`, `variantJ`, `movers`):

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
Stop with `kill %3 %2; sudo pkill -INT -f 'bin/ecobpf serve'`. Record a screenshot of Live and of the Staff Room under "Victus results" in `state/victus.md` (screenshots in `victus/results/`).
