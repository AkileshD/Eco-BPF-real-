# V21 — "What if", the predictions

_Created by the Mac for S24; S25 runs it. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration) and V9. `ecobpf whatif FUNCTION PERCENT` predicts the energy saved if a function got so much cheaper: that many percent of the joules of the function and everything it calls, and nothing else changes. V21 predicts eight pairs of On Campus's versions; V22 then races them. Between the two you commit, so nobody can say the predictions were fitted to the result.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V21                 # about 6 minutes
git add victus/results && git commit       # before V22
```
For each pair it records 12 s of both versions at the same request rate. How much cheaper the second version is comes from the CPU cycles per request in these short runs, not from joules. Then it asks `ecobpf whatif` with that percentage. The eight pairs and their request rates are at the top of V21 in the script. To run only some: `sudo PAIRS="search:naive:optimized:search:150" scripts/victus.sh V21`.

Pass when (the script checks all of this):
- Every pair has a prediction, or the second version is not cheaper (then there is nothing to predict).
- Both versions served the same number of requests per second (within 3%). If not, the machine could not keep up: lower that pair's rate with `PAIRS`.
- `whatif`'s joules equal the sum over the recorded stacks, and every answer is called a prediction.

Record in `state/victus.md`: the table in `v21-predictions.md` and the commit that holds it.
