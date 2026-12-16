# V4 — S5 sampler

_Created by the Mac for S5. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

```sh
make build
uname -r; ls -l /sys/kernel/btf/vmlinux; cat /proc/sys/kernel/perf_event_paranoid
stress-ng --cpu 0 --timeout 25s &
sleep 2; sudo bin/ecobpf top -raw -count 5 -n 5           # "event cycles", ~99 samples on EVERY cpu, dropped 0
wait
sudo bin/ecobpf top -raw -count 3 -n 5                    # idle machine: few samples, most counted as idle
sudo bin/ecobpf top -raw -event cpu-clock -count 3        # forced fallback: "event cpu-clock", weight ~10101010 ns per sample
sudo bin/ecobpf top -raw -event cycles -count 1           # must NOT fail on bare metal
sudo env "PATH=$PATH" go test -count=1 -run TestPrivilegedSmoke -v ./internal/sampler
```
Pass when: all of the above, with no `warn:` line. A cycles fallback under `auto` on bare metal is a bug: fix it in `internal/sampler` or `internal/bpf`. Non-zero `dropped`, `stack-errors` or `missing-stacks`: find out why, and fix it or record why it is expected.
