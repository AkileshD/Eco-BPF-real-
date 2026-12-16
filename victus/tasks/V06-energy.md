# V6 — S9 energy

_Created by the Mac for S9. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

(after V3):

```sh
make build busyloop
bin/busyloop &
sleep 2; sudo bin/ecobpf energy -comm busyloop -count 5    # event cycles, idle W from calibration.json; ~70/30 of self J
sudo bin/ecobpf energy -count 5 -n 15                      # whole system: busyloop at the top; active J clearly above 0
sudo bin/ecobpf energy -count 5 -json > /tmp/energy.json
python3 -c 'import json; [print("package %.2f J  idle %.2f J  active %.3f J  sum %.3f J  invariant_ok %s" % (d["package_j"], d["idle_j"], d["active_j"], sum(p["energy_j"] for p in d["processes"]) + d["unattributed_j"], d["invariant_ok"])) for d in map(json.loads, open("/tmp/energy.json"))]'
kill %1
```
Pass when: the split is 70/30, `sum` equals `active` on every line, `invariant_ok True`, and there are no `warn:` lines (`interval skipped` or `idle ... above package` are findings to explain).
