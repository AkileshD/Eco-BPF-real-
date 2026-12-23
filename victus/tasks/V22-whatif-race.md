# V22 — "What if", the race

_Created by the Mac for S24; S25 runs it. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V21, with its results committed. It runs both versions of every pair again and compares what **RAPL** shows for the whole CPU package with V21's predictions. It does not use our own split per function, which would only agree with itself.

```sh
sudo scripts/victus.sh V22                 # about 12 minutes; leave the machine alone meanwhile
```
Each pair runs in the order first, second, second, first version, 16 s each, at V21's request rate. In this order a machine that slowly warms up favours neither. The newest `victus/results/*/v21-predictions.md` is the one it checks. `PAIRS` works as in V21.

The result is always **CHECK**, because S25 also asks for a reason that only a person can give:
- `v22-table.md` has all eight pairs: the prediction, the race, how far two equal runs were apart, and the error.
- FAIL if a run is missing or the versions did not serve the same number of requests per second.
- **You:** say in `state/victus.md` why the worst prediction is off.

What the cloud already hints at (mock watts with every CPU busy, which follow CPU time; no joules): the prediction was within 1% for login and "rebuild all", 8% for attendance and 18% for the two big search changes, and it missed about half of the saving for notices and "batched". Most of the error for search was garbage collection: the prediction does not count the garbage that a function leaves behind. A real CPU adds clock speed and sleep states on top.

Record in `state/victus.md`: the table, the reason for the worst error, and whether counting the garbage (`runtime.mallocgc` under the function) would have helped.
