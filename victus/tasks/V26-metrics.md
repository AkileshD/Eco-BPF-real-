# V26 — The Prometheus page

_Created by the Mac for S31. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). The agent has a page for Prometheus at `/metrics`. This checks its counters against the API on real joules. It was checked in the cloud with **mock watts**, there with a real Prometheus that read two agents.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V26                 # under a minute; no Prometheus needed
```

Pass when (the script checks all of this):
- Every row is marked `source="package-0"` and with this machine's name.
- Between two looks at the page, the counters grow by what `/api/v1/intervals` says, in total and for every service.
- Every table adds up to the active energy, and has at most 101 rows.

Record in `state/victus.md`: the watts of the three services that use the most, from the notes in the result.
