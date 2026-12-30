# V38 — What holds the watts down at full load (for S15)

_Created by the Mac after S35 (2026-12-30). After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Full load drew only 10.79 W, on a CPU that Intel rates at 45 W. S15 has to name the cause. This task collects all clues in one go: the clock speed, the temperature and the watts of every second of a full load, and every limit that Linux knows, before the load and under it.

```sh
sudo apt install linux-tools-$(uname -r) linux-tools-common stress-ng   # turbostat, and the load
sudo scripts/victus.sh V38            # about 1.5 minutes, charger plugged in
```

It ends in CHECK and names the likely cause, or in PASS if nothing holds the CPU down. It fails only if the numbers are missing. The files in the folder of the run:

- `v38-turbostat.txt`: watts, clock and temperature for 75 seconds. If the watts start high and fall after some seconds, a limit with a time window has stepped in.
- `v38-before.txt` and `v38-load.txt`: clock speeds, power limits, throttle counters, temperatures, charger (`scripts/doctor.sh limits`).
- `v38-turbostat-all.txt`: the limits in the CPU's own registers (`PKG Limit #1`, `#2`).

Then change **one** thing, run it again, and commit both runs. What to try depends on the cause:

| Cause | Try |
|---|---|
| A power limit of `intel-rapl-mmio:0` or `intel-rapl:0` | Who sets it? `sudo systemctl stop thermald` and run again. A limit can also be raised until the next reboot: write the rated watts, in millionths, to `constraint_0_power_limit_uw` of that zone. |
| Too hot | Let it cool down, lift the back of the laptop, look at the fans. |
| The settings hold the clock down | `powerprofilesctl set performance`, or put the named setting back to its normal value. |
| No limit that Linux shows | The charger that came with the laptop, plugged straight into the wall. Then the power mode in the firmware's setup, and `v38-turbostat-all.txt`. |

Record in `state/victus.md`: the cause, both runs, and if the numbers of the paper were taken with it. If the watts change, V3 (idle) and V16 (the paper's numbers) have to run again.
