# V5 — S7 top vs perf

_Created by the Mac for S7. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

```sh
make build busyloop
bin/busyloop &                                             # prints "busyloop pid N"
sleep 2; sudo bin/ecobpf top -comm busyloop -count 5       # event cycles; main.hot ~70%, main.warm ~30% self
sudo timeout -s INT 12 perf top -p $(pgrep -x busyloop) --stdio -d 5 -E 10 2>&1 | tail -40
sudo perf record -F 99 -p $(pgrep -x busyloop) -o /tmp/bl.data -- sleep 5 && sudo perf report -i /tmp/bl.data --stdio --no-children 2>/dev/null | grep -v '^#' | head -15
sudo bin/ecobpf top -comm busyloop -count 1 -kernel-detail -n 15           # kernel names, not [unknown]
sudo bin/ecobpf top -count 2 -n 15                         # whole system: busyloop at the top
sudo bin/ecobpf top -comm busyloop -count 2 -json | head -c 1500; echo
kill %1
```
Pass when: ecobpf and perf show the same two top functions at roughly 70/30, and there are no `warn:` lines. A kallsyms or missing-stacks warning is a finding, not a failure. `main.round` missing is the known frameless-leaf gap (`state/backlog.md`); check that perf shows the same gap.
