# V9 — S8b Staff Room Compare

_Created by the Mac for S8b. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

(after V3). This is where real joules decide the Compare winner. M2 replaced the Staff Room's forms with a JSON API (`/staff-room/api/`), and Compare is now called a Race; the commands below use the API:

```sh
make build demo loadgen
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 8
J=/tmp/oc-admin.jar; U=http://127.0.0.1:8080; H='Content-Type: application/json'
curl -s -c $J -o /dev/null -d username=admin -d password=admin $U/login
last() { curl -s $U/staff-room/status.json | python3 -c 'import json,sys; c=json.load(sys.stdin)["compare"]["last"]; print("Winner:", c["winner"] or "-", round(c["saving_pct"]), "%", c["note"]); [print(" ", p["variant"]["name"], p["requests"], "req", p["j_per_request"], "J/req", round(p["ms_per_request"], 3), "ms/req", p["note"]) for p in c["phases"]]'; }
waitrace() { sleep 2; while curl -s $U/staff-room/status.json | grep -q '"running":true'; do sleep 2; done; last; }
curl -s -b $J -H "$H" -d '{"action":"apply","users":4,"rate":0,"mix":{"search":8,"attendance":1,"report":1}}' $U/staff-room/api/traffic; echo
curl -s -b $J -H "$H" -d '{"slot":"search","a":"naive","b":"optimized","settle":3,"run":20}' $U/staff-room/api/race; echo; waitrace
curl -s -b $J -H "$H" -d '{"slot":"report","a":"rowbyrow","b":"batched","settle":3,"run":20}' $U/staff-room/api/race; echo; waitrace
bin/loadgen -duration 20s -every 5s &
sleep 5; sudo bin/ecobpf energy -comm oncampus -count 3 -n 15
wait %3
kill %2; sudo pkill -INT -f 'bin/ecobpf serve'; sleep 1; cat /tmp/serve.out /tmp/oncampus.out
```
Pass when: both races show J/request for both variants and a `Winner:` line, with Optimized beating Naive and Batched beating Row-by-row by a clear %; `search.rankNaive` and `report.buildRowByRow` show by name in `energy`; and loadgen shows 0 errors. "EcoBPF saw no samples of ..." here is a bug (pid filter, symbol name, or window), so fix it.
