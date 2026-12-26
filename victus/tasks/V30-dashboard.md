# V30 — The new dashboard on real joules

_Created by the Mac for S47. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). It replaces V10, V13, steps 2 to 5 and 7 of V15, and the `#processes` step of V14: the pages they talk about are gone. On the Mac the new pages were checked with a made-up server, and in the cloud with real functions and **mock watts**. Real watts and real eyes are missing.

## 1. What the pages ask for

```sh
make build demo loadgen
sudo env "PATH=$PATH" scripts/victus.sh V30        # about 2 minutes; draws the pages too if node is installed
```

Pass when (the script checks all of this):
- Every answer comes within half a second and has less than 5 MB.
- In `/flow`, the programs add up to the energy that is shown, and no program's steps have more than the program.
- On Campus has its search requests, and the Staff Room gets watts for the search.
- Every page can be drawn from these answers, without an "undefined", a "NaN" or a name beside the picture.

It always ends in CHECK, because of part 2.

## 2. Look at it

In a browser on the Victus, or elsewhere over `ssh -L 7070:127.0.0.1:7070 -L 8080:127.0.0.1:8080 victus`:

```sh
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &      # not needed if the installed service runs (V28)
bin/oncampus > /tmp/oncampus.out 2>&1 &
```

1. **Now** (`http://127.0.0.1:7070/`). The header says "The split is an estimate", without "Mock". Idle has the watts of the calibration.
2. **Traffic.** In the Staff Room (`http://127.0.0.1:8080/staff-room`, admin / admin) → Traffic, start "Library hour". Within 15 s the headline on Now names a function of On Campus, and "On Campus" stands in the picture instead of `oncampus`.
3. **A switch.** Staff Room → Versions → Search ranking: Naive, a minute later Optimized. Now shows both switches with their time under the picture, and the headline follows.
4. **The Staff Room's numbers.** Every feature in use has watts and a line of its last five minutes. The feature that could use less is in the headline.
5. **A race** of Naive against Optimized gives millijoules per request for both, in the Staff Room and on Compare → Two versions.
6. **The agent stops** (`sudo pkill -INT -f 'bin/ecobpf serve'`). Within 5 s Now says "No reading since …". Start it again: the page goes on by itself.
7. **How sure** (the link in the header): samples per second, how many names were found, "adds up: yes". Write these numbers down.
8. **Stacks and Functions.** Click a few pieces. No name covers another one, and the names are the right ones.
9. **History**, if the installed service has run for some hours: the curve is there, and the events under it are true.
10. **On the projector:** `p` starts the presentation, the arrows change the slide, Escape ends it. Read it from the last row.
11. **Phone width** (375 px in the browser's device mode): no page of the dashboard or the Staff Room moves sideways, except Stacks inside itself.

**Pass:** every step as described. Save a screenshot of steps 1, 3, 5 and 10 in the run's folder in `victus/results/` (for the paper and the review).

Record in `state/victus.md`: the result, the headline of step 2 word for word, the numbers of step 7, and every name or sentence that reads wrong.

**Where a fix goes:** the pictures and texts → `web/static/` (one file per page; `node web/pages_test.js http://127.0.0.1:7070 any` prints what every page says); what the pages ask for → `internal/flow/`, `internal/api/`; the Staff Room → `demo/app/web/static/staffroom/`.
