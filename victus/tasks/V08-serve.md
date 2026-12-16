# V8 — S10 serve

_Created by the Mac for S10. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

(after V3):

```sh
make build busyloop
bin/busyloop &
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
sleep 12
curl -s http://127.0.0.1:7070/api/v1/health; echo
curl -s 'http://127.0.0.1:7070/api/v1/functions?window=10s&comm=busyloop&n=5'; echo
curl -s 'http://127.0.0.1:7070/api/v1/flame?window=10s&comm=busyloop' | head -c 1500; echo
curl -s 'http://127.0.0.1:7070/api/v1/functions?window=10s&n=0' | python3 -c 'import json,sys; d=json.load(sys.stdin); w=d["window"]; s=sum(f["self_j"] for f in d["functions"]); print("intervals %d  package %.2f J  active %.3f J  sum %.3f J  invariant_ok %s" % (w["intervals"], w["package_j"], w["active_j"], s + w["unattributed_j"], w["invariant_ok"]))'
curl -s 'http://127.0.0.1:7070/api/v1/processes?window=10s&n=5'; echo
sudo pkill -INT -f 'bin/ecobpf serve'; sleep 1; cat /tmp/serve.out
kill %1
```
Pass when: `/health` shows status ok, event cycles and the calibration path; the window has 10 intervals; `/functions` splits 70/30; `/flame` has `main.main;…;main.hot`; `sum` equals `active` with `invariant_ok True`; and `serve.out` has no `warn:` lines.
