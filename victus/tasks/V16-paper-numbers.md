# V16 — numbers for the conference paper

_Created by the Mac for the conference paper. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/V16-*.txt`._

Run after V3, V5, V6, V9, V12 and V14 pass. The paper (Word, IEEE two-column) has every number it still needs highlighted in yellow as `[TO FILL]`. This task produces each of them on the real hardware, **5 repetitions** each, reported as mean ± sample SD. Nothing here changes code. If a command is wrong for this machine, fix it in this file and say so in `state/victus.md`.

Needs `perf`, `turbostat` and `stress-ng` (`sudo apt install linux-tools-$(uname -r) linux-tools-common stress-ng`). Plug in mains power, close other apps, and keep the governor the same through every part. Every per-function number is an **estimate**: write it that way in the results too.

```sh
make build busyloop demo loadgen
mkdir -p victus/results; R=victus/results
sudo -v        # repeat `sudo -v` before each part: background sudo cannot ask for a password
```

## P0 — platform (paper §VI first sentence)

```sh
{ lscpu | grep -E 'Model name|^CPU\(s\)|Thread|Core|Socket|Vendor'; uname -r
  cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor
  sudo bin/ecobpf doctor; } | tee $R/V16-p0-platform.txt
sudo bin/ecobpf calibrate | tee -a $R/V16-p0-platform.txt      # idle baseline for every part below
```
Fills: CPU model, cores/threads, microarchitecture (from the model name), kernel version, governor; note a hybrid CPU or AMD warning.

## P1 — attribution accuracy, busyloop vs perf (Table III, §VII-A)

```sh
for i in 1 2 3 4 5; do
  bin/busyloop & sleep 3
  sudo bin/ecobpf energy -comm busyloop -count 10 -json > /tmp/bl$i.json
  sudo perf record -e cycles -F 99 -p $(pgrep -x busyloop) -o /tmp/bl$i.data -- sleep 10 2>/dev/null
  sudo perf report -i /tmp/bl$i.data --stdio --no-children --sort sym 2>/dev/null | grep -E 'main\.(hot|warm)' > /tmp/bl$i.perf
  kill %1; wait %1 2>/dev/null; sleep 2
done
python3 - <<'EOF' | tee $R/V16-p1-busyloop.txt
import json, re, statistics as st
def ms(v): return "%.2f ± %.2f" % (st.mean(v), st.stdev(v))
eh, ph = [], []
for i in range(1, 6):
    hot = warm = 0.0
    for d in map(json.loads, open(f"/tmp/bl{i}.json")):
        for r in d["rows"]:
            if r["function"].endswith("main.hot"): hot += r["self_j"]
            if r["function"].endswith("main.warm"): warm += r["self_j"]
    eh.append(100 * hot / (hot + warm))
    p = {m.group(2): float(m.group(1)) for m in re.finditer(r"([\d.]+)%.*?(main\.(?:hot|warm))", open(f"/tmp/bl{i}.perf").read())}
    ph.append(100 * p["main.hot"] / (p["main.hot"] + p["main.warm"]))
print("EcoBPF main.hot %", ms(eh), " main.warm %", ms([100 - x for x in eh]))
print("perf   main.hot %", ms(ph), " main.warm %", ms([100 - x for x in ph]))
print("abs error vs 70/30 (pp): EcoBPF %.2f  perf %.2f" % (abs(st.mean(eh) - 70), abs(st.mean(ph) - 70)))
print("EcoBPF vs perf (pp): %.2f" % abs(st.mean(eh) - st.mean(ph)))
EOF
```
Fills: Table III (all six cells), §VII-A `X.X`, `Y.Y`, `e`, `d`. Shares are of main.hot + main.warm only (main.round is the known frameless-leaf gap, `state/backlog.md`).

## P2 — conservation and RAPL vs turbostat (§VII-B)

```sh
stress-ng --cpu $(( $(nproc) / 2 )) -t 75s > /dev/null 2>&1 &
sleep 5
sudo bin/ecobpf energy -count 60 -json > /tmp/p2.json 2> /tmp/p2.err &
sudo turbostat --quiet --Summary --show PkgWatt --interval 1 --num_iterations 60 > /tmp/p2.turbo 2>&1
wait
python3 - <<'EOF' | tee $R/V16-p2-conservation.txt
import json, statistics as st
rows = [json.loads(l) for l in open("/tmp/p2.json")]
rel = [abs(d["invariant_err_uj"]) / max(1.0, d["active_j"] * 1e6) for d in rows]
ok = all(d["invariant_ok"] for d in rows)
ew = [d["package_j"] / (d["interval_ms"] / 1000) for d in rows]
tw = [float(x) for x in open("/tmp/p2.turbo").read().split() if x.replace(".", "", 1).isdigit()]
tw = tw[1:] if len(tw) > len(ew) else tw          # first turbostat line can be a summary
print("intervals", len(rows), " invariant_ok all", ok, " max relative error %.2e" % max(rel))
print("EcoBPF package W %.2f ± %.2f   turbostat PkgWatt %.2f ± %.2f" % (st.mean(ew), st.stdev(ew), st.mean(tw), st.stdev(tw)))
print("difference %.2f W (%.1f%%)" % (st.mean(ew) - st.mean(tw), 100 * (st.mean(ew) - st.mean(tw)) / st.mean(tw)))
EOF
grep -c 'interval skipped' /tmp/p2.err | sed 's/^/skipped intervals: /' | tee -a $R/V16-p2-conservation.txt
```
Fills: §VII-B `N` (also add the interval counts from P1, P3 and P5 if they were kept), the max relative error, rejected intervals (if any, say when), `m` W and `p`%. Also run once with `--cpu $(nproc)` and keep both lines in the file.

## P3 — races, 8 pairs × 5 (Table IV, §VII-C)

Same set-up and `race()` as V12, with the result appended to a file:

```sh
sudo bin/ecobpf serve > /tmp/serve.out 2>&1 &
bin/oncampus > /tmp/oncampus.out 2>&1 &
sleep 8
J=/tmp/oc-admin.jar; U=http://127.0.0.1:8080; H='Content-Type: application/json'
curl -s -c $J -o /dev/null -d username=admin -d password=admin $U/login
race() {  # slot, version A, version B, load action
  curl -s -o /dev/null -b $J -H "$H" -d "{\"action\":\"start\",\"users\":8,\"rate\":40,\"mix\":{\"$4\":4,\"notices\":1}}" $U/staff-room/api/traffic
  curl -s -o /dev/null -b $J -H "$H" -d "{\"slot\":\"$1\",\"a\":\"$2\",\"b\":\"$3\",\"settle\":3,\"run\":20}" $U/staff-room/api/race
  sleep 2; while curl -s $U/staff-room/status.json | grep -q '"running":true'; do sleep 2; done
  curl -s $U/staff-room/status.json | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["compare"]["last"]))' >> /tmp/races.jsonl
  curl -s -o /dev/null -b $J -H "$H" -d '{"action":"stop"}' $U/staff-room/api/traffic; sleep 3
}
: > /tmp/races.jsonl
for i in 1 2 3 4 5; do
  race notices standard precompress notices
  race login standard everycore login
  race search optimized prefetch search
  race search naive allcores search
  race attendance standard recount attendance
  race report batched rebuildall report
  race search naive optimized search
  race report rowbyrow batched report
done
python3 - <<'EOF' | tee $R/V16-p3-races.txt
import json, statistics as st, collections
g = collections.defaultdict(list)
for c in map(json.loads, open("/tmp/races.jsonl")):
    a, b = c["phases"]
    g[(c["slot"], a["variant"]["name"], b["variant"]["name"])].append((a, b, c["saving_pct"], c["winner"]))
def ms(v): return "%.2f ± %.2f" % (st.mean(v), st.stdev(v)) if len(v) > 1 else "%.2f" % v[0]
for (slot, an, bn), rs in g.items():
    print(f"{slot:10s} {an} / {bn}  n={len(rs)}")
    print("   mJ/req ", ms([1000 * r[0]["j_per_request"] for r in rs]), "/", ms([1000 * r[1]["j_per_request"] for r in rs]))
    print("   ms/req ", ms([r[0]["ms_per_request"] for r in rs]), "/", ms([r[1]["ms_per_request"] for r in rs]))
    print("   saving %", ms([r[2] for r in rs]), "  winners", collections.Counter(r[3] for r in rs).most_common())
EOF
cp /tmp/races.jsonl $R/V16-p3-races.jsonl
```
Keep `serve` and `oncampus` running for P5. Fills: Table IV (mJ/req and ms/req as "first / second", saving %), §VII-C `a`–`b` (range of the six redundant-pair savings), `c` (range of latency change), `x` (Prefetch − Optimized ms/req), `y` (Prefetch saving %).

## P5 — endpoints (§VII-E)

```sh
bin/loadgen -duration 70s -rate 40 > /tmp/loadgen-p5.txt 2>&1 &
sleep 15
for i in 1 2 3 4 5; do
  curl -s 'http://127.0.0.1:7070/api/v1/endpoints?window=10s&comm=oncampus&n=0' | python3 -c 'import json,sys; d=json.load(sys.stdin); w=d["window"]; s=sum(e["energy_j"] for e in d["endpoints"]); print("shown %.2f J  endpoints %.2f J  other %.2f J  sum-ok %s  rank %s" % (w["shown_j"], s, d["other_j"], abs(s + d["other_j"] - w["shown_j"]) < 1e-6 * max(1, w["shown_j"]), " > ".join(e["endpoint"] for e in d["endpoints"][:6])))'
  sleep 10
done | tee $R/V16-p5-endpoints.txt
wait %3; kill %2; sudo pkill -INT -f 'bin/ecobpf serve'
```
Fills: §VII-E the ranking (write it with feature names) and the sentence "matched in every window" (only if every line says `sum-ok True`).

## P4 — overhead vs sampling rate (Table V, §VII-D)

Run last, with nothing else running. Each line is one 30 s run; five runs per row. "Off" is the baseline without the agent.

```sh
cpu() {  # stress-ng bogo ops/s (real time) for 30 s
  stress-ng --cpu $(nproc) -t 30s --metrics-brief 2>&1 | awk '/ cpu /{print $9}' | tail -1
}
web() {  # On Campus req/s for 30 s, load generator as fast as the app answers
  bin/loadgen -duration 30s -rate 0 2>&1 | sed -n 's/.*(\([0-9.]*\) req\/s).*/\1/p'
}
agent() {  # $1 = Hz; runs the agent for 40 s and prints its CPU % of one core
  sudo /usr/bin/time -f '%U %S %e' bin/ecobpf energy -freq $1 -count 40 > /dev/null 2> /tmp/agent.time
  tail -1 /tmp/agent.time | awk '{printf "%.2f\n", 100*($1+$2)/$3}'
}
bin/oncampus > /tmp/oncampus.out 2>&1 & sleep 8
: > $R/V16-p4-overhead.txt
for i in 1 2 3 4 5; do
  echo "off cpu $(cpu) web $(web)" | tee -a $R/V16-p4-overhead.txt
  for hz in 49 99 199 499; do
    agent $hz > /tmp/a.$hz & sleep 4
    c=$(cpu); sleep 1; wait
    agent $hz > /tmp/b.$hz & sleep 4
    w=$(web); wait
    echo "$hz cpu $c web $w agent% $(cat /tmp/a.$hz) $(cat /tmp/b.$hz)" | tee -a $R/V16-p4-overhead.txt
  done
done
kill %1
python3 - <<'EOF' | tee -a $R/V16-p4-overhead.txt
import statistics as st, collections
g = collections.defaultdict(lambda: {"cpu": [], "web": [], "agent": []})
for l in open("victus/results/V16-p4-overhead.txt"):
    p = l.split()
    if len(p) < 5 or p[1] != "cpu": continue
    g[p[0]]["cpu"].append(float(p[2])); g[p[0]]["web"].append(float(p[4]))
    if p[0] != "off": g[p[0]]["agent"] += [float(p[6]), float(p[7])]
base_c, base_w = st.mean(g["off"]["cpu"]), st.mean(g["off"]["web"])
def ms(v, b=None):
    v = [100 * x / b for x in v] if b else v
    return "%.1f ± %.1f%%" % (st.mean(v), st.stdev(v))
for k in ["49", "99", "199", "499"]:
    print(f"{k:>4} Hz  stress-ng {ms(g[k]['cpu'], base_c)}  On Campus {ms(g[k]['web'], base_w)}  agent CPU {ms(g[k]['agent'])}")
EOF
```
Fills: Table V (relative throughput = with agent / off, and agent CPU as % of one core), §VII-D `o` and `q` (100 − the 99 Hz row), `u`, and the shape of the growth ("roughly linearly" is a placeholder: write what the numbers show).

## Pass when

- Every `$R/V16-*` file exists and has 5 repetitions (P2: one run of 60 intervals at each load).
- P1: both tools near 70/30. P2: `invariant_ok all True`. P3: the redundant version wins **no** race. P5: every line `sum-ok True`. P4: agent CPU grows with Hz.
- A result that contradicts the paper (a redundant version that wins, a split far from 70/30, overhead above a few % at 99 Hz) is a **finding**: record it in `state/victus.md` exactly as it came out. The paper text is changed to match the numbers, never the other way round.
- Record a summary (one line per part, with the numbers) under V16 in `state/victus.md`, commit `V16: paper numbers`, push.
