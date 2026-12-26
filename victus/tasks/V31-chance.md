# V31 — Is the ± right?

_Created by the Mac for S48. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). Every number now has a ±, for example `4.2 ± 0.3 W`: if you look at the same work 20 times, about 19 of the values are off by no more than that. The cloud confirmed it, but there every sample counts the same. On the Victus a sample from a busy core stands for more cycles than one from an idle core, and only a real run shows whether the ± still holds.

## 1. The ±

Plug in and close everything else.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V31            # about 2.5 minutes
```

It looks 30 times, 2 seconds each, at six functions that always have the same share of the work (`busyloop -spread`). Then it records On Campus twice under the same load, without a change.

Pass when (the script checks this):
- All six functions are in the looks.
- About 1 in 20 of the 180 values is outside its ± around the average. More than 19 of 180 is a FAIL: then the ± is too small on this machine. Write down the six lines and tell the Mac.

The last number, "On Campus recorded twice: N of M functions differ by more than their ±", has no pass or fail. In the cloud it is more than 1 in 20, because requests differ from second to second. The paper needs it: it says how much two recordings of a real server differ without any change.

## 2. The sampler changed, so check it again

The kernel part now also counts samples (one more addition per sample).

```sh
sudo scripts/victus.sh V4 V5          # it still samples cycles, and 70/30 still comes out
```

Then repeat only part P4 of `victus/tasks/V16-paper-numbers.md` (overhead against sampling rate). The new numbers replace the old ones in the paper, even if they are the same.
