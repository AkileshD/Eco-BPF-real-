# V15: M5 usability fixes on real data

_Created by the Mac for M5 (2026-12-16). After creation only the Victus edits this file (results, notes, fixes); see VICTUS.md §0 and `state/mac.md` → M5._

M5 fixed usability and visual bugs in the CLI, the dashboard, On Campus and the Staff Room. The Mac checked them on mock energy and a fake workload. This task checks them on the real sampler, real RAPL and a real process list. Most steps need a browser; `scripts/victus.sh` lists V15 as CHECK.

## Setup
```sh
make build demo loadgen                        # as your user
sudo bin/ecobpf serve &                        # real sampler, real RAPL, no -mock-watts
bin/oncampus & bin/loadgen -duration 15m &
```
Open `http://127.0.0.1:7070/` and, in a second tab, `http://127.0.0.1:8080/staff-room` (admin / admin).

## Steps and pass criteria
1. **CLI.** `bin/ecobpf` lists every command with a one-line description. `bin/ecobpf version` prints the commit shown by `git log -1 --format=%h` (without `-dirty` on a clean tree). As your user (not root), `bin/ecobpf power` fails with a `hint:` line that says to run it as root. `sudo bin/ecobpf doctor` ends with a `summary:` line: `all N checks OK`, or it names the count of MISSING and WARN lines.
2. **Dashboard at projector size** (1280×800 or the real projector). The Live power chart fills about a quarter of the window height. The flamegraph rows are 22 px with readable labels. Keys 1–6 switch tabs and keep a process filter (click a process row first).
3. **Processes on a real machine.** The table shows the top 12 processes and a "Show all N processes" button (N is the real count); the button toggles. The Endpoints table stays in view and lists On Campus handlers (`web.(*Server).search`, `collegeReport`, ...; see V14).
4. **Agent down.** Stop `ecobpf serve` (Ctrl+C or `sudo kill`). Within about 2 s the dashboard shows a red banner ("EcoBPF agent not reachable; the numbers below are from …") and greys out the numbers. Start it again: the banner clears by itself and data resumes without a reload.
5. **Races.** Run a Quick race in the Staff Room (Search ranking, Naive vs Optimized). Times under 1 ms show in µs on both the dashboard (Variants → Last race) and the Staff Room. On real data both versions get joules per request and a winner line (no "joules are missing" note). The Staff Room's EcoBPF readout links to the dashboard, and the dashboard's Variants caption links to the Staff Room.
6. **On Campus.** An unknown URL (e.g. `/nope`) shows the portal's own "Not Found" page with the menu. A roll call (Attendance → Take roll call, as teacher / teacher) keeps its Save bar at the bottom of the window while scrolling.
7. **Phone width.** In the browser's device mode at 375 px, no dashboard tab, Staff Room or On Campus page scrolls sideways; wide tables scroll inside themselves. On Campus roll numbers and dates are never broken mid-code, and Attendance shows "Take roll call" without scrolling sideways. Opening `/#advisor` on the phone shows the Advisor tab underlined in the tab strip.

**Pass:** every step as described. Record the result (and screenshots for the paper, if useful) under "Victus results" in `state/victus.md`.

**Where a fix goes:** dashboard → `web/static/` (`go test ./web` runs the JS tests); On Campus and Staff Room → `demo/app/web/`; CLI → `cmd/ecobpf/`; doctor → `internal/doctor/`.
