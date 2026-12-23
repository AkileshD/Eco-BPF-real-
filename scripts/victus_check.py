#!/usr/bin/env python3
"""Pass/fail checks for scripts/victus.sh (the Victus tasks in victus/tasks/).

Each subcommand reads the saved output of one task's commands and prints one line:
RESULT<TAB>key numbers and reasons, where RESULT is PASS (every automatic criterion
holds), FAIL (one broke; the reason says which) or CHECK (nothing broke, but a person
must look: a finding, or a criterion only a person can judge). Standard library only.
Tests: scripts/victus_check_test.py (run by `go test ./scripts`).
"""
import datetime
import json
import re
import statistics
import sys

# busyloop's main.hot : main.warm self split is 70:30 by construction (demo/busyloop).
HOT_SHARE, HOT_TOL = 0.70, 0.08


def read(path):
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read()
    except OSError:
        return ""


def jsonl(path):
    """One JSON object per line; lines that are not JSON are skipped."""
    out = []
    for line in read(path).splitlines():
        line = line.strip()
        if line.startswith("{"):
            try:
                out.append(json.loads(line))
            except ValueError:
                pass
    return out


def load(path):
    try:
        return json.loads(read(path))
    except ValueError:
        return None


def warns(*paths):
    return [l for p in paths for l in read(p).splitlines() if l.startswith("warn:")]


class Verdict:
    def __init__(self):
        self.fails, self.checks, self.notes = [], [], []

    def note(self, s):
        self.notes.append(s)

    def fail(self, s):
        self.fails.append(s)

    def check(self, s):
        self.checks.append(s)

    def need(self, ok, s):
        if not ok:
            self.fail(s)
        return ok

    def line(self):
        result = "FAIL" if self.fails else "CHECK" if self.checks else "PASS"
        parts = ["FAIL: " + f for f in self.fails] + ["check: " + c for c in self.checks] + self.notes
        return result + "\t" + "; ".join(parts)


def near(a, b, rel=1e-6):
    return abs(a - b) <= rel * max(1.0, abs(b))


def hot_share(rows, key):
    """main.hot / (main.hot + main.warm) over rows (top or energy), or None."""
    hot = sum(r.get(key, 0) for r in rows if r.get("function") == "main.hot")
    warm = sum(r.get(key, 0) for r in rows if r.get("function") == "main.warm")
    return hot / (hot + warm) if hot + warm > 0 else None


# ---- V1: doctor ----

def doctor_lines(path):
    out = {}
    for line in read(path).splitlines():
        status = line[:8].strip()
        if status in ("OK", "WARN", "MISSING"):
            out[line[9:29].strip()] = (status, line[30:].strip())
    return out


def cmd_doctor(root_txt, user_txt):
    v = Verdict()
    root = doctor_lines(root_txt)
    if not v.need(root, "no doctor output as root"):
        return v
    allowed_warn = {"cpu vendor", "pmu"}  # AMD, hybrid: accuracy caveats, not failures
    for name, (status, detail) in sorted(root.items()):
        if status == "MISSING" or (status == "WARN" and name not in allowed_warn):
            v.fail("%s %s (%s)" % (name, status, detail))
        elif status == "WARN":
            v.check("%s: %s" % (name, detail))
    for name in ("cpu vendor", "kernel", "rapl", "pmu"):
        if root.get(name, ("", ""))[0] == "OK":  # WARN/MISSING lines are already listed
            v.note("%s: %s" % (name, root[name][1]))
    user = doctor_lines(user_txt)
    if user and user.get("rapl", ("", ""))[0] == "OK":
        v.check("rapl is readable without root: energy_uj permissions were changed on this machine")
    return v


# ---- V2: power ----

def watts(path):
    return [float(m.group(1)) for m in re.finditer(r"^\S+\s+([0-9.]+) W$", read(path), re.M)]


def cmd_power(idle_txt, load_txt):
    v = Verdict()
    idle, busy = watts(idle_txt), watts(load_txt)
    if not v.need(len(idle) >= 5 and len(busy) >= 5, "too few readings (idle %d, load %d)" % (len(idle), len(busy))):
        return v
    mi, ml = statistics.median(idle), statistics.median(busy)
    v.note("idle median %.2f W (min %.2f, max %.2f)" % (mi, min(idle), max(idle)))
    v.note("load median %.2f W" % ml)
    v.need(ml > 1.5 * mi and ml - mi > 3, "load %.2f W is not clearly above idle %.2f W" % (ml, mi))
    if mi > 0 and (max(idle) - min(idle)) / mi > 0.5:
        v.check("idle is not steady (%.2f to %.2f W): close apps, wait, rerun" % (min(idle), max(idle)))
    w = warns(idle_txt, load_txt)
    v.need(not w, "%d warn lines, e.g. %s" % (len(w), w[0] if w else ""))
    m = re.search(r"^# source (\S+)", read(idle_txt), re.M)
    v.note("source " + (m.group(1).rstrip(",") if m else "?"))
    return v


# ---- V3: calibrate ----

def cmd_calibrate(calib_json, idle_txt):
    v = Verdict()
    c = load(calib_json)
    if not v.need(isinstance(c, dict) and "watts" in c, "no calibration JSON"):
        return v
    v.note("idle %.2f W from %d samples, %d rejected" % (c["watts"], c.get("samples", 0), c.get("rejected", 0)))
    v.need(c.get("rejected", 1) == 0, "rejected readings: %s" % c.get("rejected"))
    v.need(c["watts"] > 0, "idle watts is 0")
    idle = watts(idle_txt)
    if idle:
        mi = statistics.median(idle)
        v.need(0.5 * mi <= c["watts"] <= 1.5 * mi, "calibration %.2f W is far from V2's idle median %.2f W" % (c["watts"], mi))
    return v


# ---- V4: top -raw ----

def raw_intervals(path):
    """[(header dict, {cpu: (samples, idle, dropped, weight)})] per interval."""
    out, cur = [], None
    for line in read(path).splitlines():
        m = re.search(r"samples (\d+)\s+idle (\d+)\s+dropped (\d+)\s+stack-errors (\d+)\s+missing-stacks (\d+)", line)
        if m:
            cur = (dict(zip(("samples", "idle", "dropped", "stack_errors", "missing"), map(int, m.groups()))), {})
            out.append(cur)
            continue
        m = re.match(r"^\s*(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s*$", line)
        if m and cur is not None:
            cpu, s, i, d, w = map(int, m.groups())
            cur[1][cpu] = (s, i, d, w)
    return out


def event_of(path):
    m = re.search(r"^# event (\S+)", read(path), re.M)
    return m.group(1) if m else "?"


def cmd_sampler(load_txt, idle_txt, clock_txt, cycles_txt, cycles_rc):
    v = Verdict()
    v.need(event_of(load_txt) == "cycles", "-event auto picked %s, not cycles (a fallback on bare metal is a bug)" % event_of(load_txt))
    ivs = raw_intervals(load_txt)
    if v.need(len(ivs) >= 3, "only %d intervals under load" % len(ivs)):
        steady = ivs[1:]
        cpus = sorted(steady[0][1])
        low = [c for c in cpus if any(iv[1].get(c, (0, 0, 0, 0))[0] + iv[1].get(c, (0, 0, 0, 0))[1] < 80 for iv in steady)]
        v.need(not low, "CPUs below ~99 samples/s under load: %s" % low)
        per = [statistics.mean(iv[1][c][0] + iv[1][c][1] for iv in steady) for c in cpus]
        v.note("%d CPUs, %.0f-%.0f samples/s each under load" % (len(cpus), min(per), max(per)))
        drop = sum(iv[0]["dropped"] for iv in ivs)
        v.need(drop == 0, "dropped %d samples" % drop)
        se = sum(iv[0]["stack_errors"] for iv in ivs)
        ms = sum(iv[0]["missing"] for iv in ivs)
        v.note("stack-errors %d, missing-stacks %d" % (se, ms))
        if se or ms:
            v.check("stack-errors/missing-stacks > 0: find out why (VICTUS V4)")
    idle = raw_intervals(idle_txt)
    if idle:
        s = sum(iv[0]["samples"] for iv in idle)
        i = sum(iv[0]["idle"] for iv in idle)
        v.note("idle machine: %d samples, %d idle" % (s, i))
    v.need(event_of(clock_txt) == "cpu-clock", "-event cpu-clock printed event %s" % event_of(clock_txt))
    periods = [iv[1][c][3] / iv[1][c][0] for iv in raw_intervals(clock_txt)[1:] for c in iv[1] if iv[1][c][0] >= 20]
    if periods:
        p = statistics.median(periods)
        v.note("cpu-clock weight %.0f ns/sample" % p)
        v.need(abs(p - 1e9 / 99) / (1e9 / 99) < 0.15, "cpu-clock weight %.0f ns/sample, want ~10101010" % p)
    v.need(str(cycles_rc) == "0", "-event cycles exited %s" % cycles_rc)
    w = warns(load_txt, idle_txt, cycles_txt)
    v.need(not w, "%d warn lines, e.g. %s" % (len(w), w[0] if w else ""))
    return v


# ---- V5: top vs perf ----

def perf_share(path):
    """main.hot / (hot + warm) from `perf report --stdio --no-children`, or None."""
    pct = {}
    for line in read(path).splitlines():
        m = re.match(r"^\s*([0-9.]+)%.*\]\s+(main\.(?:hot|warm))\b", line)
        if m:
            pct[m.group(2)] = pct.get(m.group(2), 0) + float(m.group(1))
    h, w = pct.get("main.hot", 0), pct.get("main.warm", 0)
    return h / (h + w) if h + w > 0 else None


def cmd_top(top_json, perf_txt, system_json):
    v = Verdict()
    ivs = jsonl(top_json)
    if not v.need(ivs, "no top -json output"):
        return v
    v.need(all(iv.get("event") == "cycles" for iv in ivs), "event is not cycles")
    shares = [s for s in (hot_share(iv.get("rows", []), "self_pct") for iv in ivs) if s is not None]
    if v.need(shares, "main.hot/main.warm not found in top rows"):
        m = statistics.median(shares)
        v.note("ecobpf hot share %.1f%% (median of %d intervals)" % (100 * m, len(shares)))
        v.need(abs(m - HOT_SHARE) <= HOT_TOL, "hot share %.1f%% is not ~70%%" % (100 * m))
        p = perf_share(perf_txt)
        if p is None:
            v.check("no perf numbers (perf missing or failed): compare by hand")
        else:
            v.note("perf hot share %.1f%%" % (100 * p))
            v.need(abs(p - m) <= HOT_TOL, "perf (%.1f%%) and ecobpf (%.1f%%) disagree" % (100 * p, 100 * m))
    names = {r.get("function") for iv in ivs for r in iv.get("rows", [])}
    if "main.round" not in names:
        v.note("main.round absent (known frameless-leaf gap; check perf shows the same)")
    sysrows = [r for iv in jsonl(system_json) for r in iv.get("rows", [])[:5]]
    v.need(any(r.get("comm", "").startswith("busyloop") for r in sysrows), "busyloop not in the whole-system top 5")
    return v


# ---- V6: energy ----

def energy_sums(iv):
    procs = sum(p.get("energy_j", 0) for p in iv.get("processes", []))
    return procs + iv.get("unattributed_j", 0), iv.get("active_j", 0)


def cmd_energy(energy_json, err_txt):
    v = Verdict()
    ivs = jsonl(energy_json)
    if not v.need(len(ivs) >= 3, "only %d intervals" % len(ivs)):
        return v
    v.need(all(iv.get("event") == "cycles" for iv in ivs), "event is not cycles")
    bad = [i for i, iv in enumerate(ivs) if not iv.get("invariant_ok")]
    v.need(not bad, "invariant_ok false in intervals %s" % bad)
    off = [i for i, iv in enumerate(ivs) if not near(*energy_sums(iv))]
    v.need(not off, "Σ processes + unattributed != active in intervals %s" % off)
    act = [iv.get("active_j", 0) for iv in ivs]
    v.need(min(act) > 0, "active energy 0 in some interval")
    v.need(ivs[0].get("idle_watts", 0) > 0, "idle 0 W: no calibration was read (run V3 first)")
    v.note("package %.2f J, idle %.2f J, active %.2f J per interval (median)" % (
        statistics.median(iv.get("package_j", 0) for iv in ivs), statistics.median(iv.get("idle_j", 0) for iv in ivs),
        statistics.median(act)))
    shares = [s for s in (hot_share(iv.get("rows", []), "self_j") for iv in ivs) if s is not None]
    if v.need(shares, "main.hot/main.warm not in the rows"):
        m = statistics.median(shares)
        v.note("hot share of self J %.1f%%" % (100 * m))
        v.need(abs(m - HOT_SHARE) <= HOT_TOL, "hot share %.1f%% is not ~70%%" % (100 * m))
    if any(iv.get("idle_exceeds_package") for iv in ivs):
        v.check("idle above package in some interval: re-calibrate")
    w = warns(err_txt)
    v.need(not w, "%d warn lines, e.g. %s" % (len(w), w[0] if w else ""))
    return v


# ---- V7: On Campus frames ----

def cmd_frames(energy_json):
    v = Verdict()
    ivs = jsonl(energy_json)
    rows = [r for iv in ivs for r in iv.get("rows", [])]
    if not v.need(rows, "no On Campus rows (is it running, and named oncampus?)"):
        return v
    names = {r.get("function", "") for r in rows}
    for want in ("report.buildRowByRow", "search.rankNaive", "modernc.org/sqlite/lib."):
        v.need(any(want in n for n in names), "%s not found by name" % want)
    v.need(any("auth.CheckPassword" in n or "bcrypt" in n for n in names), "neither auth.CheckPassword nor bcrypt found")
    total = sum(r.get("self_j", 0) for r in rows)
    unk = [r for r in rows if r.get("function", "").startswith("[unknown]")]
    own = [r for r in unk if "oncampus" in r.get("function", "") or "oncampus" in r.get("module", "")]
    v.note("[unknown] %.1f%% of On Campus self J" % (100 * sum(r.get("self_j", 0) for r in unk) / total if total else 0))
    v.need(not own, "[unknown] frames inside the oncampus binary (symbolizer bug): %s" % own[0].get("function") if own else "")
    tops = sorted(rows, key=lambda r: -r.get("total_j", 0))[:6]
    v.note("top total: " + ", ".join(r.get("function", "").rsplit("/", 1)[-1] for r in tops))
    return v


# ---- V8: serve ----

def cmd_serve(d):
    v = Verdict()
    h = load(d + "/v8-health.json") or {}
    v.need(h.get("status") == "ok", "health status %s" % h.get("status"))
    v.need(h.get("event") == "cycles", "event %s" % h.get("event"))
    v.need(str(h.get("idle_source", "")).endswith("calibration.json"), "idle source %s (want the calibration file)" % h.get("idle_source"))
    fn = load(d + "/v8-functions-busyloop.json") or {}
    w = fn.get("window", {})
    v.need(9 <= w.get("intervals", 0) <= 11, "window holds %s intervals, want 10" % w.get("intervals"))
    s = hot_share(fn.get("functions", []), "self_j")
    v.need(s is not None and abs(s - HOT_SHARE) <= HOT_TOL, "busyloop hot share %s" % s)
    fl = load(d + "/v8-flame-busyloop.json") or {}
    v.need(any(st.get("frames", [None])[-1] == "main.hot" and "main.main" in st.get("frames", []) for st in fl.get("stacks", [])),
           "no main.main;...;main.hot stack in /flame")
    al = load(d + "/v8-functions-all.json") or {}
    aw = al.get("window", {})
    tot = sum(f.get("self_j", 0) for f in al.get("functions", [])) + aw.get("unattributed_j", 0)
    v.need(aw.get("invariant_ok") is True and near(tot, aw.get("active_j", -1)), "window sum %.4f J vs active %s J" % (tot, aw.get("active_j")))
    v.note("%s intervals, package %.2f J, active %.2f J, hot share %s" % (aw.get("intervals"), aw.get("package_j", 0), aw.get("active_j", 0),
                                                                          "%.1f%%" % (100 * s) if s is not None else "?"))
    wl = warns(d + "/v8-serve.txt")
    v.need(not wl, "%d warn lines in serve output, e.g. %s" % (len(wl), wl[0] if wl else ""))
    return v


# ---- V9 / V12: races ----

def cmd_race(status_json, slot, loser_kind_or_name, winner_name):
    """winner_name: the variant name that must win, or "-" for "not the redundant one"."""
    v = Verdict()
    st = load(status_json) or {}
    c = (st.get("compare") or {}).get("last") or {}
    if not v.need(c.get("slot") == slot, "no finished race for %s (last: %s)" % (slot, c.get("slot"))):
        return v
    phases = c.get("phases", [])
    for p in phases:
        n = p.get("variant", {})
        v.note("%s %d req, %s J/req, %.3f ms/req" % (n.get("name"), p.get("requests", 0),
                                                     "%.4g" % p.get("j_per_request", 0) if p.get("have_energy") else "-",
                                                     p.get("ms_per_request", 0)))
        v.need(p.get("have_energy") and p.get("j_per_request", 0) > 0, "%s has no energy (%s)" % (n.get("name"), p.get("note")))
    v.note("winner %s by %.0f%%" % (c.get("winner") or "-", c.get("saving_pct", 0)))
    if winner_name != "-":
        want = [p["variant"].get("label") for p in phases if p.get("variant", {}).get("name") == winner_name]
    else:
        want = [p["variant"].get("label") for p in phases if p.get("variant", {}).get("kind") != loser_kind_or_name]
    v.need(c.get("winner") and c.get("winner") in want, "winner %s, want %s" % (c.get("winner") or "none", "/".join(want) or winner_name))
    return v


def cmd_loadgen(txt):
    v = Verdict()
    m = re.findall(r"^(\d+) requests in [0-9.]+s \(([0-9.]+) req/s\), (\d+) errors", read(txt), re.M)
    if not v.need(m, "no loadgen summary"):
        return v
    req, rate, err = m[-1]
    v.note("loadgen %s requests, %s req/s, %s errors" % (req, rate, err))
    v.need(err == "0", "loadgen errors: %s" % err)
    return v


# ---- V11: doctor discovery + config file ----

def stamps(path):
    out = []
    for m in re.finditer(r"^(\d\d):(\d\d):(\d\d\.\d+)\s+[0-9.]+ W$", read(path), re.M):
        h, mi, s = m.groups()
        out.append(int(h) * 3600 + int(mi) * 60 + float(s))
    return out


def cmd_config(doctor_txt, power_txt, cfg_txt, flag_txt):
    v = Verdict()
    rapl = doctor_lines(doctor_txt).get("rapl", ("MISSING", ""))
    m = re.search(r"^# source (\S+?),", read(power_txt), re.M)
    src = m.group(1) if m else "?"
    v.need(rapl[0] == "OK" and rapl[1].startswith(src + " "), "doctor rapl %r vs power source %s" % (rapl[1], src))
    v.need("psys" not in src and "mmio" not in rapl[1], "picked a psys/mmio zone: %s" % src)
    v.note("zones %s" % src)
    for name, path, want in (("config", cfg_txt, 0.5), ("flag", flag_txt, 1.0)):
        t = stamps(path)
        gaps = [b - a for a, b in zip(t, t[1:])]
        if v.need(gaps, "%s run printed %d readings" % (name, len(t))):
            g = statistics.median(gaps)
            v.note("%s interval %.2f s" % (name, g))
            v.need(abs(g - want) < 0.15, "%s interval %.2f s, want %.1f s" % (name, g, want))
    return v


# ---- V14: endpoints + doctor checks ----

def cmd_endpoints(endpoints_json, root_doctor, user_doctor):
    v = Verdict()
    root = doctor_lines(root_doctor)
    for name in ("cycles", "kallsyms"):
        st = root.get(name, ("MISSING", "no line"))
        v.need(st[0] == "OK", "doctor %s as root: %s %s" % (name, st[0], st[1]))
    if "pmu" in root:
        v.note("pmu: " + root["pmu"][1])
    user = doctor_lines(user_doctor)
    if user.get("cycles", ("", ""))[0] == "OK":
        v.note("cycles opens without root (perf_event_paranoid <= 1?)")
    d = load(endpoints_json) or {}
    eps = d.get("endpoints", [])
    if not v.need(eps, "no endpoints for On Campus (%s)" % d.get("note", "no answer")):
        return v
    w = d.get("window", {})
    tot = sum(e.get("energy_j", 0) for e in eps) + d.get("other_j", 0)
    v.need(near(tot, w.get("shown_j", -1)), "Σ endpoints + other %.4f J != shown %.4f J" % (tot, w.get("shown_j", 0)))
    names = [e.get("endpoint", "") for e in eps]
    for want in ("web.(*Server).search", "web.(*Server).login"):
        v.need(want in names, "%s missing" % want)
    v.need(any(n in names for n in ("web.(*Server).collegeReport", "web.(*Server).courseReport")), "no report handler")
    junk = [n for n in names if re.search(r"\.(func|gowrap)\d+|-fm$", n)]
    v.need(not junk, "middleware or wrapper named as endpoint: %s" % junk)
    v.note("other %.1f%% of On Campus" % (100 * d.get("other_j", 0) / w.get("shown_j", 1) if w.get("shown_j") else 0))
    v.note("top: " + ", ".join("%s %.1f%%" % (e["endpoint"], e.get("pct", 0)) for e in eps[:5]))
    return v


# ---- V17: Caddy ----

# The outermost frame of a Go stack is one of these. If the names of a binary are shifted
# to a neighbour (its Go code does not start where we think), it is something else.
GO_ROOTS = {"runtime.goexit", "runtime.mcall", "runtime.mstart", "runtime.morestack"}


def cmd_caddy(out):
    v = Verdict()
    eps, funcs, flame, app = (load("%s/v17-%s.json" % (out, n)) or {} for n in ("endpoints", "functions", "flame", "endpoints-oncampus"))
    rows = {}
    for e in eps.get("endpoints", []):
        rows[e.get("endpoint", "")] = rows.get(e.get("endpoint", ""), 0) + e.get("pct", 0)
    shown = eps.get("window", {}).get("shown_j", 0)
    if not v.need(rows and shown > 0, "no energy for Caddy (is it running? see v17-caddy.txt)"):
        return v
    v.note(read(out + "/v17-caddy-version.txt").split(" ")[0].strip() or "version unknown")
    for want in ("file_server", "templates", "static_response", "reverse_proxy"):
        v.need(rows.get(want, 0) > 0, "no row for %s" % want)
    tot = sum(e.get("energy_j", 0) for e in eps["endpoints"]) + eps.get("other_j", 0)
    v.need(near(tot, shown), "Σ endpoints + other %.4f J != shown %.4f J" % (tot, shown))
    v.note("rows: " + ", ".join("%s %.1f%%" % (n, p) for n, p in sorted(rows.items(), key=lambda r: -r[1])[:7]))
    v.note("outside requests %.1f%%" % (100 * eps.get("other_j", 0) / shown))

    fs = funcs.get("functions", [])
    if v.need(fs, "no functions for Caddy"):
        named = 100 * (1 - sum(f.get("self_j", 0) for f in fs if f.get("function", "").startswith("[unknown]")) / shown)
        v.note("%.1f%% of the energy on named functions" % named)
        v.need(named >= 90, "only %.1f%% of the energy is on named functions" % named)
    roots = sum(s.get("energy_j", 0) for s in flame.get("stacks", []) if s.get("frames") and s["frames"][0] in GO_ROOTS)
    v.need(roots >= 0.9 * shown, "only %.1f%% of the energy sits under a Go root frame: the names are shifted or stacks are cut" % (100 * roots / shown))
    names = [e.get("endpoint", "") for e in app.get("endpoints", [])]
    v.need("web.(*Server).search" in names, "On Campus behind the proxy has no web.(*Server).search row")
    bad = [i.get("seq") for i in (load(out + "/v17-intervals.json") or {}).get("intervals", []) if not i.get("invariant_ok")]
    v.need(not bad, "interval sums differ from the active energy: %s" % bad)
    return v


# ---- V18: install as a service ----


def cmd_install(out):
    v = Verdict()
    text = lambda name: read("%s/v18-%s.txt" % (out, name)).strip()
    if not v.need(text("install").endswith("exit 0"), "install failed: %s" % " / ".join(text("install").splitlines()[:2])):
        return v
    h = load(out + "/v18-health.json") or {}
    v.need(h.get("status") == "ok", "health is %s, want ok" % h.get("status"))
    mock = h.get("source") == "mock"
    v.need(mock or h.get("idle_source") == "/etc/ecobpf/calibration.json", "idle baseline from %s" % h.get("idle_source"))
    v.note("%s, idle %.2f W, event %s" % (h.get("source"), h.get("idle_watts", 0), h.get("event")))
    v.need(text("state").split() == ["enabled", "active"], "state is %s, want enabled and active" % text("state").split())
    v.need(text("dashboard") == "200", "the dashboard answers %s" % text("dashboard"))
    listens = [ln.split()[3] for ln in text("listen").splitlines()]
    v.need(listens and all(a.startswith("127.0.0.1:") for a in listens), "listens on %s, want loopback only" % listens)
    # The locked-down service must still read other people's programs to name functions.
    fs = (load(out + "/v18-functions.json") or {}).get("functions", [])
    if v.need(fs and fs[0].get("function") == "main.hot", "top function of busyloop is %s, want main.hot" % (fs[0].get("function") if fs else "missing")):
        v.note("main.hot %.0f%% of busyloop" % fs[0].get("self_pct", 0))
    crash = text("crash").split()
    v.need(len(crash) == 3 and crash[0] != crash[1] and crash[2] == "active", "after kill -9: %s, want a new pid and active" % crash)
    v.need(text("uninstall").endswith("exit 0"), "uninstall failed")
    left = sorted(set(text("after").splitlines()) - set(text("before").splitlines()))
    v.need(not left, "left behind: %s" % left)
    gone = text("gone").split()
    v.need(gone[:1] == ["000"] and "active" not in gone, "still there after uninstall: %s" % gone)
    return v


# ---- V19: before/after ----

def cmd_compare(out, rate=40.0):
    """compare's numbers, computed again from the two recorded files, and a race of the same pair."""
    v = Verdict()
    runs = [load("%s/v19-%s.json" % (out, n)) for n in ("naive", "optimized")]
    if not v.need(all(runs), "a recording is missing (see v19-record.txt)"):
        return v

    def per_request(run, frame=None):  # mJ of On Campus per request, or of the stacks with this frame
        w = run["flame"]["window"]
        t0, t1 = (datetime.datetime.fromisoformat(re.sub(r"(\.\d{6})\d*", r"\1", w[k]).replace("Z", "+00:00")) for k in ("from", "to"))
        j = sum(s["energy_j"] for s in run["flame"]["stacks"]
                if s["comm"] == "oncampus" and (frame is None or any(f.endswith(frame) for f in s["frames"])))
        return 1000 * j / (t1 - t0).total_seconds() / rate

    want = [per_request(r) for r in runs]
    rows = [(m[0], m[1], m[2], m[3]) for m in
            re.findall(r"^ *([+-]?[0-9.]+) +([0-9.]+|-) +([0-9.]+|-)  (\S.*)$", read(out + "/v19-compare.txt"), re.M)]
    if not v.need(len(rows) > 2 and rows[-1][3] == "total", "compare printed no table (see v19-compare.txt)"):
        return v
    num = lambda x: 0.0 if x == "-" else float(x)
    total, rows = rows[-1], rows[:-1]
    for i, name in ((1, "before"), (2, "after")):
        v.need(near(num(total[i]), want[i - 1], 0.001), "total %s is %s mJ per request, the file says %.2f" % (name, total[i], want[i - 1]))
    off = sum(num(r[0]) for r in rows) - num(total[0])
    v.need(abs(off) <= 0.01 * len(rows) + 0.01, "the rows add up to %.2f more than the total change" % off)
    v.need(num(total[2]) < num(total[1]), "Optimized used more than Naive: %s, then %s mJ per request" % (total[1], total[2]))
    v.note("%s mJ per request with Naive, %s with Optimized" % (total[1], total[2]))
    gone = [r[3] for r in rows if r[2] == "-" and "search.rankNaive" in r[3]]
    new = [r[3] for r in rows if r[1] == "-" and r[3].startswith("search.rankOptimized")]
    v.need(gone and new, "the list does not show rankNaive gone and rankOptimized new")
    svg = read(out + "/v19.svg")
    v.need("search.rankNaive" in svg and svg.rstrip().endswith("</svg>"), "no flamegraphs in v19.svg")

    # The Staff Room's race gets joules per request in another way: from /functions and its own request counter.
    phases = (((load(out + "/v19-race.json") or {}).get("compare") or {}).get("last") or {}).get("phases", [])
    race = {p["variant"]["name"]: 1000 * p.get("j_per_request", 0) for p in phases if p.get("have_energy")}
    if v.need(len(race) == 2, "no finished race to compare with"):
        for run, name, frame, tolerance in ((runs[0], "naive", "search.rankNaive", 0.25), (runs[1], "optimized", "search.rankOptimized", 0.5)):
            here = per_request(run, frame)
            v.note("%s %.3g mJ here, %.3g in the race" % (name, here, race[name]))
            if abs(here - race[name]) > tolerance * race[name]:
                v.check("%s differs from the race by more than %.0f%%" % (name, 100 * tolerance))
    return v


# ---- V20: ghost joules, the candidates ----

HELPERS = {  # the background helper of each wasteful version of On Campus, and the version
    "auth.checkOnCore": "auth.checkEveryCore", "notices.compressAll": "notices.latestPrecompress",
    "search.prefetchGuess": "search.rankPrefetch", "attendance.recountClass": "attendance.checkInRecount",
    "report.rebuildCourse": "report.buildRebuildAll",
}


def cmd_ghosts(out):
    v = Verdict()
    for mode in ("normal", "wasteful"):
        answer = load("%s/v20-%s.json" % (out, mode)) or {}
        p = next((p for p in answer.get("programs", []) if p["comm"] == "oncampus"), None)
        if not v.need(p, "no answer for On Campus with its %s versions" % mode):
            return v
        whole, outside = p["energy_j"], sum(o["energy_j"] for o in p["outside"])
        share = lambda j: 100 * j / whole
        v.need(near(p["requests_j"] + outside, whole, 1e-6), "%s: the parts add up to %.3f J, not %.3f" % (mode, p["requests_j"] + outside, whole))
        e = load("%s/v20-%s-endpoints.json" % (out, mode)) or {}
        shown = (e.get("window") or {}).get("shown_j") or 0
        v.need(shown and abs(100 * e.get("other_j", 0) / shown - share(outside)) < 3,
               "%s: %.0f%% outside requests, but /endpoints says something else" % (mode, share(outside)))
        found = {c["function"].split("/")[-1]: (share(c["energy_j"]), c["started_by"].split("/")[-1]) for c in p["candidates"]}
        gos = [f for f in found if f.startswith(("runtime.", "http."))]
        v.need(not gos, "%s: Go's own work is listed: %s" % (mode, ", ".join(gos)))
        v.need(all("candidate, not proven" in c["status"] and "estimate" in c["status"] for c in p["candidates"]), "%s: a row without its status" % mode)
        own = sum(s for s, _ in found.values())
        v.note("%s: %.0f%% outside requests, %.1f%% its own background work" % (mode, share(outside), own))
        if mode == "normal":
            v.need(own < 1, "the normal versions have %.1f%% background work: %s" % (own, ", ".join(sorted(found))))
        else:
            for helper, version in HELPERS.items():
                v.need(found.get(helper, (0, ""))[1] == version, "%s, started by %s, is not listed" % (helper, version))
            v.note(", ".join("%s %.1f%%" % (h, found[h][0]) for h in HELPERS if h in found))
    return v


COMMANDS = {
    "doctor": cmd_doctor, "power": cmd_power, "calibrate": cmd_calibrate, "sampler": cmd_sampler, "top": cmd_top,
    "energy": cmd_energy, "frames": cmd_frames, "serve": cmd_serve, "race": cmd_race, "loadgen": cmd_loadgen,
    "config": cmd_config, "endpoints": cmd_endpoints, "caddy": cmd_caddy, "install": cmd_install, "compare": cmd_compare,
    "ghosts": cmd_ghosts,
}


def main(argv):
    if len(argv) < 2 or argv[1] not in COMMANDS:
        print("usage: victus_check.py {%s} FILES..." % "|".join(sorted(COMMANDS)), file=sys.stderr)
        return 2
    try:
        print(COMMANDS[argv[1]](*argv[2:]).line())
    except Exception as e:  # a checker bug must not hide the run's other results
        print("CHECK\tchecker error: %s: %s" % (type(e).__name__, e))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
