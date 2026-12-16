# V12 — M2 energy-redundant versions on real joules

_Created by the Mac for M2. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

(after V9). M2 added a version tagged "Energy-redundant" to every feature: quick for the user, wasteful in energy. Most do their extra work on spare cores after the answer (`demo/app/spare`), under helper functions that Compare adds to the variant (`variant.Info.Helpers`). On the Mac only the latency side could be checked:

```sh
make build demo loadgen
sudo -v
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 8
J=/tmp/oc-admin.jar; U=http://127.0.0.1:8080; H='Content-Type: application/json'
curl -s -c $J -o /dev/null -d username=admin -d password=admin $U/login
race() {  # slot, version A, version B, load action
  curl -s -o /dev/null -b $J -H "$H" -d "{\"action\":\"start\",\"users\":8,\"rate\":40,\"mix\":{\"$4\":4,\"notices\":1}}" $U/staff-room/api/traffic
  curl -s -o /dev/null -b $J -H "$H" -d "{\"slot\":\"$1\",\"a\":\"$2\",\"b\":\"$3\",\"settle\":3,\"run\":20}" $U/staff-room/api/race
  sleep 2; while curl -s $U/staff-room/status.json | grep -q '"running":true'; do sleep 2; done
  curl -s $U/staff-room/status.json | python3 -c 'import json,sys; c=json.load(sys.stdin)["compare"]["last"]; print(c["slot"], "Winner:", c["winner"] or "-", round(c["saving_pct"]), "%", c["note"]); [print(" ", p["variant"]["name"], p["requests"], "req", p["j_per_request"], "J/req", round(p["ms_per_request"], 3), "ms/req", p["note"]) for p in c["phases"]]'
}
race notices standard precompress notices
race login standard everycore login
race search optimized prefetch search
race search naive allcores search
race attendance standard recount attendance
race report batched rebuildall report
curl -s -b $J -H "$H" -d '{"slot":"search","variant":"prefetch"}' $U/staff-room/api/variant; echo
curl -s -b $J -H "$H" -d '{"action":"start","users":8,"rate":40,"mix":{"search":4}}' $U/staff-room/api/traffic; echo
sleep 8; curl -s -b $J $U/staff-room/api/state | python3 -c 'import json,sys; print(json.load(sys.stdin)["live_energy"])'
sudo bin/ecobpf energy -comm oncampus -count 2 -n 20 | grep -E 'prefetch|rankOptimized'
curl -s -b $J -H "$H" -d '{"action":"stop"}' $U/staff-room/api/traffic; echo
kill %2; sudo pkill -INT -f 'bin/ecobpf serve'; sleep 1; cat /tmp/oncampus.out
```
Then open `http://127.0.0.1:8080/staff-room` as admin (Simple view): play "Library hour", switch Search ranking between Optimized and Prefetch, and watch the Power column and the top bar's "App power".
Pass when: the redundant version loses every race on J/request (no "No winner"), with a clear % (record each); its ms/request stays close to its rival's at rate 40 (record both; the Mac at a saturating 100 req/s gave login 52 → 76 ms and report 189 → 282 ms, the others within 0.1 ms; Naive vs All cores: All cores faster); `search.prefetchGuess` shows by name in `energy`; `live_energy.slots.search` is above 0; and the Staff Room's Power column moves within a few seconds of a switch. A redundant version that wins, or J/request that ignores its helper, is a bug: check `variant.Info.Helpers` and Compare's `Owns`.
