# V23 — Redis and Postgres, as the distribution ships them

_Created by the Mac for S29. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). Distributions strip the function names from their programs and keep them in separate debug files. S29 reads those (only the table of names, no DWARF), so Redis and Postgres show functions instead of `[unknown] postgres+0x3582ed`. It was checked in the cloud with **mock watts**; the joules need the Victus. S33 builds on this.

```sh
sudo apt install redis-server postgresql postgresql-contrib binutils
sudo systemctl disable --now redis-server postgresql     # only if you don't use them; the script starts its own
make build busyloop demo loadgen
sudo scripts/victus.sh V23
```
The first run usually ends in CHECK and prints the command that gets the missing names, such as `sudo scripts/debugfiles.sh /usr/bin/redis-check-rdb /usr/lib/postgresql/16/bin/postgres`. It downloads debug files from Ubuntu's own server into `/usr/lib/debug`. Run it, then run V23 again.

The script starts a Redis and a Postgres of its own, on other ports and in a temporary folder, loads both for 22 s (`redis-benchmark`, `pgbench` and two report queries) and reads 15 s of it from the API.

Pass when (the script checks all of this):
- Less than 5% of each program's energy is on unnamed code.
- Every interval's sum equals the active energy.

Record in `state/victus.md`: the versions, the unnamed share of each program **before and after** the debug files, what is left and in which file, and the four functions with the most energy.

Which Ubuntu it is matters for the callers, not for the names: since 24.04 all packages keep frame pointers, before that Postgres does and Redis does not. Without them the function at work is right, but the ones that called it are missing.
