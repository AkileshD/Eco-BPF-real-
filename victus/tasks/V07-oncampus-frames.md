# V7 — S8a On Campus frames

_Created by the Mac for S8a. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

```sh
make build demo
bin/oncampus &
sleep 3
curl -s -c /tmp/oc.jar -o /dev/null -d username=teacher -d password=teacher http://127.0.0.1:8080/login
( for i in $(seq 150); do curl -s -b /tmp/oc.jar -o /dev/null http://127.0.0.1:8080/reports/college; curl -s -b /tmp/oc.jar -o /dev/null "http://127.0.0.1:8080/search?q=binary+trees"; curl -s -o /dev/null -d username=teacher -d password=teacher http://127.0.0.1:8080/login; done ) &
sleep 2; sudo bin/ecobpf top -comm oncampus -count 3 -n 15
sudo bin/ecobpf energy -comm oncampus -count 3 -n 15
wait %2; kill %1
```
Pass when: the report builder, search ranker and `auth.CheckPassword` (or bcrypt under it) show up by name with a high total %, and SQLite shows as `modernc.org/sqlite/lib.*`. Any `[unknown]` rows from the oncampus binary are a symbolizer bug to fix (`internal/symbol`).
