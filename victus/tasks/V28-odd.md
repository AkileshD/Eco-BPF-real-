# V28 — Count false alarms over 3 days, then hide a miner

_Created by the Mac for S36. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

`ecobpf odd` lists programs that use a lot of power and hardly ran before. S36's plan asks for its false alarms over at least 3 days of recordings. **Start part 1 early**, because it has to run for 3 days next to everything else. The agent must be from S36 or later: older ones don't save which programs ran.

**Part 1: record (once, then leave it alone)**
```sh
make build busyloop demo loadgen
sudo bin/ecobpf install                                # measures the idle baseline first: keep the laptop quiet for 30 s
curl -s 127.0.0.1:7070/api/v1/health | grep -o '"history":{[^}]*}'
```
Use the laptop as usual, with On Campus and some load on it for a few hours each day. When it is off, nothing is recorded, so it needs 72 hours of being on. `minutes` in the last line has to reach 4320. The victus.sh tasks start an agent of their own on port 7070, so stop this one meanwhile (`sudo systemctl stop ecobpf`, later `start`).

**Part 2: count the false alarms**
```sh
bin/ecobpf odd -window 48h | tee victus/results/v28-3days.txt      # learned from the first day
```
Every program in this list that did normal work is a false alarm. Record how many there are, which ones, and in how many recorded hours. There is no limit to pass. The number itself is the result.

**Part 3: more visitors, and a hidden miner**
```sh
bin/loadgen -mix search=3,login=1 -duration 12m        # On Campus at full speed, far above the usual
bin/ecobpf odd -window 30m
mkdir -p /tmp/.cache-x && cp bin/busyloop /tmp/.cache-x/updaterd && /tmp/.cache-x/updaterd -duration 12m
bin/ecobpf odd -window 30m | tee victus/results/v28-miner.txt
rm -r /tmp/.cache-x
```

Pass when:
- After the load, `oncampus` is **not** in the list. (`loadgen` may be, if it never ran for that long before.)
- After the busyloop, `updaterd` is in the list with its file, and `mostly in main.hot`.
- `ecobpf odd` answers within 10 s with 3 days saved.

Record in `state/victus.md`: the number of false alarms with their names, the hours recorded, how long the command took, and the size of the history (`used_bytes` above).
