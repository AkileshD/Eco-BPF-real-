# V2 — S3 power

_Created by the Mac for S3. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Machine idle, then under load:

```sh
make build
ls /sys/class/powercap/; cat /sys/class/powercap/*/name   # which zones exist
sudo bin/ecobpf power -count 15                           # idle: a few W, steady
stress-ng --cpu 0 --timeout 40s &                         # all CPUs busy
sleep 5; sudo bin/ecobpf power -count 15                  # much higher W
wait
```
Pass when: the zone list matches what `rapl.Sysfs` picked, idle is steady, load is clearly higher, and there are no `warn: reading skipped` lines. If not, the fix is in `internal/rapl` (zone discovery, wrap, plausibility).
