# V24 — Lab mode

_Created by the Mac for S39. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). Lab mode builds On Campus twice, with and without a patch, runs both in a sandbox (no network, no other files, limits on time and memory) and compares their joules per request. It was checked in the cloud with **mock watts**. The sandbox is the same everywhere; the joules need the Victus.

```sh
make build busyloop demo loadgen lab
sudo env "PATH=$PATH" scripts/victus.sh V24
```
`env "PATH=$PATH"` lets the script find your Go. Lab mode itself runs as your user, because it refuses to run as root. The first run compiles On Campus for the sandbox, which takes a minute or two. After that the script needs about 2 minutes.

It tries three patches from `internal/lab/testdata/`:
- `good.patch` makes the Naive search use the index, like Optimized.
- `endless.patch` never answers a search.
- `network.patch` calls a server on the internet.

Pass when (the script checks all of this):
- `good.patch` answers every page like the original and needs fewer joules per request.
- The other two are stopped, each with the right reason.
- Nothing is left behind: no process, no folder in `/tmp`.

Then compare with V19, which records the same two searches: `v19-compare.txt` should show about the same mJ per request for both versions (the rate is 40 a second in both). If they are far apart, say so in `state/victus.md`.

Record in `state/victus.md`: mJ and ms per request of both copies. If the sandbox does not start, also the output of `cat /sys/kernel/security/lsm` (it must list `landlock`) and `uname -r`.
