# V14 — M4 per-endpoint joules and doctor pre-flight checks

_Created by the Mac for M4. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 and V7. M4 added `/api/v1/endpoints` (S12's userspace part): each sampled stack's energy goes to the request handler frame found in it (`internal/endpoint`, Go net/http: the frame below the deepest `net/http.…ServeHTTP`, skipping middleware closures and `-fm` wrappers). On the Mac it was tested on synthetic stacks and the mock web app only; On Campus's real stacks need the Victus. M4 also added three `doctor` checks (`pmu`, `cycles`, `kallsyms`) that were only tested on fake trees. `scripts/victus.sh V14` runs the commands below and checks them.

```sh
make build demo loadgen
sudo bin/ecobpf doctor | grep -E 'pmu|cycles|kallsyms'     # as root: cycles OK, kallsyms OK
bin/ecobpf doctor | grep -E 'cycles|kallsyms'               # as your user: both WARN "run as root" (unless paranoid <= 1)
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 5; bin/loadgen -duration 40s -rate 40 > /tmp/loadgen.txt 2>&1 &
sleep 25
curl -s 'http://127.0.0.1:7070/api/v1/endpoints?window=10s&comm=oncampus&n=0' | python3 -c 'import json,sys; d=json.load(sys.stdin); w=d["window"]; s=sum(e["energy_j"] for e in d["endpoints"]); print("shown %.2f J  endpoints %.2f J  other %.2f J  sum-ok %s" % (w["shown_j"], s, d["other_j"], abs(s + d["other_j"] - w["shown_j"]) < 1e-6 * max(1, w["shown_j"]))); [print("  %-40s %8.3f J %5.1f%%" % (e["endpoint"], e["energy_j"], e["pct"])) for e in d["endpoints"]]'
wait %3; kill %2; sudo pkill -INT -f 'bin/ecobpf serve'
```
Then open `http://127.0.0.1:7070/#processes`, click `oncampus`: the Endpoints table lists the handlers.

Pass when:
- `doctor` as root shows `cycles` OK (cycles opens on every online CPU; on a hybrid CPU this covers the E-cores) and `kallsyms` OK; `pmu` names the PMU (a hybrid CPU is a WARN by design: note it, it limits the accuracy claims like AMD does).
- The endpoints list for On Campus names the real handlers: `web.(*Server).search`, `web.(*Server).collegeReport` (or `courseReport`), `web.(*Server).login`, `web.(*Server).noticeBoard`, `web.(*Server).attendance`/`checkIn`, each with J > 0, and search/report/login near the top under the default mix.
- `sum-ok True`: Σ endpoints + other = shown energy.
- No endpoint named after middleware (`requireLogin.func1`, `gated.func1`) or a `-fm` wrapper. If one shows, fix `internal/endpoint` (add the frame shape to its tests first).
- `other_j` for On Campus is a minority (GC, the spare-core pool of redundant versions, the built-in load if running). Record the split.
