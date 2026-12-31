#!/usr/bin/env python3
"""Pass/fail checks for scripts/victus.sh (the Victus tasks in victus/tasks/).

Each subcommand reads the saved output of one task's commands and prints one line:
RESULT<TAB>key numbers and reasons, where RESULT is PASS (every automatic criterion
holds), FAIL (one broke; the reason says which) or CHECK (nothing broke, but a person
must look: a finding, or a criterion only a person can judge). Standard library only.
Tests: scripts/victus_check_test.py (run by `go test ./scripts`).
"""
import datetime
import glob
import json
import math
import os
import re
import shutil
import statistics
import subprocess
import sys

import blame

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


def span(window):
    """The seconds that a window in the API's answers covers."""
    if window.get("covered_s"):
        return window["covered_s"]

    def when(s):  # older Pythons read 6 digits after the dot, no more and no fewer
        s = re.sub(r"\.(\d+)", lambda m: "." + m.group(1)[:6].ljust(6, "0"), s)
        return datetime.datetime.fromisoformat(s.replace("Z", "+00:00"))
    return (when(window["to"]) - when(window["from"])).total_seconds()


# On every busy machine, a few samples lose their stack: two stacks get the same place in the
# kernel's table, or a sample comes just when the table is cleared. V4 says how many there are,
# so the agent's warning about many of them is no fault anywhere else.
LOST_STACK = re.compile(r"samples lost their stack")
MANY_LOST = 0.05  # of the samples


def warns(*paths):
    return [l for p in paths for l in read(p).splitlines() if l.startswith("warn:") and not LOST_STACK.search(l)]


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
        lost = (se + ms) / max(1, sum(iv[0]["samples"] for iv in ivs))
        v.note("%.1f%% of the samples lost their stack (stack-errors %d, missing-stacks %d)" % (100 * lost, se, ms))
        if lost > MANY_LOST:
            v.check("many samples lost their stack: find out why (VICTUS V4)")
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
    """main.hot / (hot + warm) from `perf report --stdio --no-children`, or None. On a CPU with
    two kinds of cores there is a table for each kind, and the line above it says how many cycles
    it stands for."""
    cycles, used = 1, {}
    for line in read(path).splitlines():
        m = re.match(r"^# Event count \(approx\.\): (\d+)", line)
        if m:
            cycles = int(m.group(1))
        m = re.match(r"^\s*([0-9.]+)%.*\]\s+(main\.(?:hot|warm))\b", line)
        if m:
            used[m.group(2)] = used.get(m.group(2), 0) + cycles * float(m.group(1))
    h, w = used.get("main.hot", 0), used.get("main.warm", 0)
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

CLOSE = 10  # percent: with less between the two versions, the next race can have another winner


def less(pct):
    """How many percent less, as text. What still needs 0.3% is not "100% less"."""
    return "%.0f" % pct if pct < 99.5 else "%.1f" % (math.floor(10 * pct) / 10)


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
                                                     ("under " if p.get("at_most") else "") + "%.4g" % p.get("j_per_request", 0) if p.get("have_energy") else "-",
                                                     p.get("ms_per_request", 0)))
        v.need(p.get("have_energy") and p.get("j_per_request", 0) > 0, "%s has no energy (%s)" % (n.get("name"), p.get("note")))
    v.note("winner %s by %s%%" % (c.get("winner") or "-", less(c.get("saving_pct", 0))))
    if winner_name != "-":
        want = [p["variant"].get("label") for p in phases if p.get("variant", {}).get("name") == winner_name]
    else:
        want = [p["variant"].get("label") for p in phases if p.get("variant", {}).get("kind") != loser_kind_or_name]
    if not c.get("winner") and any(p.get("at_most") for p in phases):
        v.check("no winner: too few samples hit these versions, so race them with more requests per second")
    elif c.get("winner") and c.get("winner") not in want and c.get("saving_pct", 0) < CLOSE:
        v.check("winner %s, want %s, but the two are too close to say" % (c.get("winner"), "/".join(want) or winner_name))
    else:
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
    named = {e.get("endpoint", ""): e.get("pct", 0) for e in eps}
    for want in ("web.(*Server).search", "web.(*Server).login"):
        v.need(want in names, "%s missing" % want)
    v.need(any(n in names for n in ("web.(*Server).collegeReport", "web.(*Server).courseReport")), "no report handler")
    # One sample in the login check itself, before it calls a handler, is no fault.
    junk = [n for n in names if re.search(r"\.(func|gowrap)\d+|-fm$", n) and named[n] > 2]
    v.need(not junk, "middleware or wrapper named as endpoint: %s" % junk)
    v.note("other %.1f%% of On Campus" % (100 * d.get("other_j", 0) / w.get("shown_j", 1) if w.get("shown_j") else 0))
    v.note("top: " + ", ".join("%s %.1f%%" % (e["endpoint"], e.get("pct", 0)) for e in eps[:5]))
    return v


# ---- V16: every number for the paper ----

def mean_sd(values, digits=2):
    if not values:
        return "-"
    sd = statistics.stdev(values) if len(values) > 1 else 0
    return "%.*f ± %.*f" % (digits, statistics.mean(values), digits, sd)


def paper(out):
    """The verdict on V16 and the table for the paper, from whichever parts have run. A number that
    does not fit the paper is a finding: the paper has to change then, and not the number."""
    v, table = Verdict(), []
    parts = [paper_platform, paper_accuracy, paper_power, paper_races, paper_endpoints, paper_overhead]
    for part in parts:
        table += part(out, v) + [""]
    title = ["V16, time and commit: %s" % os.path.basename(out), "Each number is the mean ± sample SD of its runs. What a function used is an estimate.", ""]
    if os.environ.get("VICTUS_SELFTEST_MOCK_WATTS"):
        title.insert(0, "MADE-UP WATTS, only to test the script: NOT EVIDENCE")
    return v, title + table


def cmd_paper(out):
    return paper(out)[0]


def cmd_paper_table(out):
    return "\n".join(paper(out)[1])


def paper_platform(out, v):
    text = read(out + "/v16-p0-platform.txt")
    if not text:
        return ["P0 has not run here."]
    said = dict((k.strip(), x.strip()) for k, x in (l.split(":", 1) for l in text.splitlines() if ":" in l))
    idle = (load(out + "/v16-p0-calibration.json") or {}).get("watts")
    v.need(idle, "no idle watts (see v16-p0-calibrate.txt)")
    pmu = doctor_lines(out + "/v16-p0-doctor.txt").get("pmu", ("", "?"))[1]
    last = [l for l in text.splitlines() if l.startswith(("kernel ", "governor "))]
    return ["P0, the machine (section VI): %s" % said.get("Model name", "?"),
            "  %s CPUs, %s threads per core, %s cores per socket; %s; idle %s W" % (
                said.get("CPU(s)", "?"), said.get("Thread(s) per core", "?"), said.get("Core(s) per socket", "?"), ", ".join(last), idle),
            "  %s" % pmu]


def paper_accuracy(out, v):
    ours, perfs = [], []
    for path in sorted(glob.glob(out + "/v16-p1-[0-9]*.json")):
        ivs = jsonl(path)
        v.need(ivs and all(iv.get("event") == "cycles" for iv in ivs), "P1: event is not cycles in %s" % os.path.basename(path))
        ours.append(hot_share([r for iv in ivs for r in iv.get("rows", [])], "self_j"))
        perfs.append(perf_share(path[:-len(".json")] + "-perf-report.txt"))
    if not ours:
        return ["P1 has not run here."]
    table = ["P1, main.hot and main.warm, 70 and 30 by construction (Table III, section VII-A), %d runs of 10 s" % len(ours)]
    means = {}
    for name, shares in (("EcoBPF", ours), ("perf", perfs)):
        if not v.need(None not in shares, "P1: %s did not see main.hot and main.warm in every run" % name):
            continue
        hot = [100 * s for s in shares]
        means[name] = statistics.mean(hot)
        table.append("  %-7s main.hot %s %%   main.warm %s %%   off by %.2f points" % (
            name, mean_sd(hot), mean_sd([100 - h for h in hot]), abs(means[name] - 100 * HOT_SHARE)))
        if abs(means[name] - 100 * HOT_SHARE) > 100 * HOT_TOL:
            v.check("P1: %s has main.hot at %.1f%%, far from 70%%" % (name, means[name]))
    if len(means) == 2:
        table.append("  EcoBPF against perf: %.2f points" % abs(means["EcoBPF"] - means["perf"]))
        v.note("P1 main.hot %.1f%%, perf %.1f%%" % (means["EcoBPF"], means["perf"]))
    return table


def turbostat(path):
    """[{column: number}] of `turbostat --Summary`, one for each interval."""
    names, rows = [], []
    for line in read(path).splitlines():
        words = line.split()
        if "PkgWatt" in words:
            names = words
        elif names and len(words) == len(names):
            try:
                rows.append(dict(zip(names, map(float, words))))
            except ValueError:
                pass
    return rows


def paper_power(out, v):
    table = []
    for cpus in ("half", "all"):
        ivs = jsonl(out + "/v16-p2-%s.json" % cpus)
        if not ivs:
            continue
        broken = sum(not iv.get("invariant_ok") for iv in ivs)
        v.need(not broken, "P2: the sums are off in %d intervals with %s of the CPUs busy" % (broken, cpus))
        worst = max(abs(iv.get("invariant_err_uj", 0)) / max(1.0, iv.get("active_j", 0) * 1e6) for iv in ivs)
        skipped = [l for l in warns(out + "/v16-p2-%s-err.txt" % cpus) if "skipped" in l]
        watts = [iv["package_j"] / iv["interval_ms"] * 1000 for iv in ivs]
        table.append("  %s CPUs busy: %d intervals, %d left out, largest relative error of the sums %.1e, package %s W" % (cpus, len(ivs), len(skipped), worst, mean_sd(watts)))
        rows = turbostat(out + "/v16-p2-%s-turbostat.txt" % cpus)
        if not v.need(len(rows) > 10, "P2: turbostat has no numbers (see v16-p2-%s-turbostat.txt)" % cpus):
            continue
        theirs = [r["PkgWatt"] for r in rows]
        off = statistics.mean(watts) - statistics.mean(theirs)
        table.append("    turbostat %s W, so EcoBPF is %+.2f W (%+.1f%%) away; %s" % (mean_sd(theirs), off, 100 * off / statistics.mean(theirs), ", ".join(
            "%s %.0f" % (name, statistics.mean(r[name] for r in rows)) for name in ("Busy%", "Bzy_MHz", "PkgTmp") if name in rows[0])))
        v.note("P2 with %s CPUs busy: %.1f W, turbostat %.1f W" % (cpus, statistics.mean(watts), statistics.mean(theirs)))
        if abs(off) > 0.05 * statistics.mean(theirs):
            v.check("P2: EcoBPF and turbostat differ by %.1f%% with %s of the CPUs busy" % (100 * off / statistics.mean(theirs), cpus))
    return ["P2, the sums and the package power (section VII-B)"] + table if table else ["P2 has not run here."]


def paper_races(out, v):
    races, order = {}, {}  # order: the joules of each version when it ran first, and when second
    for status in jsonl(out + "/v16-p3-races.jsonl"):
        c = (status.get("compare") or {}).get("last") or {}
        if len(c.get("phases", [])) == 2:
            a, b = (p["variant"]["name"] for p in c["phases"])
            for place, p in enumerate(c["phases"]):
                order.setdefault((c["slot"], p["variant"]["name"]), ([], []))[place].append(p.get("j_per_request", 0))
            if (c["slot"], b, a) in races:  # every other round runs them the other way round
                c["phases"].reverse()
                a, b = b, a
            races.setdefault((c["slot"], a, b), []).append(c)
    if not races:
        return ["P3 has not run here."]
    table = ["P3, races of first / second version (Table IV, section VII-C): mJ and ms per request, and how much less the better one needs"]
    lost, savings, slower = 0, [], []
    for (slot, a, b), runs in races.items():
        ok = [r for r in runs if all(p.get("have_energy") and p.get("j_per_request", 0) > 0 for p in r["phases"])]
        v.need(len(ok) == len(runs), "P3: %d of %d races %s against %s have no energy" % (len(runs) - len(ok), len(runs), a, b))
        if not ok:
            continue
        # A version that no sample hit in a race counts as 0 there. Only its limit is known, but leaving
        # the race out would make the mean too high.
        joules = [[0 if p.get("at_most") else p["j_per_request"] for p in r["phases"]] for r in ok]
        unseen = sum(p.get("at_most", False) for r in ok for p in r["phases"])
        column = lambda i: [1000 * j[i] for j in joules]
        ms = lambda i: [r["phases"][i]["ms_per_request"] for r in ok]
        redundant = [ok[0]["phases"][i]["variant"].get("kind") == "redundant" for i in (0, 1)]
        good, bad = (0, 1) if redundant[1] else (1, 0)  # of the other pairs, the second one is the better one
        saving = [100 * (1 - j[good] / j[bad]) for j in joules if j[bad]]
        if not v.need(saving, "P3: %s against %s was never seen by a sample" % (a, b)):
            continue
        change = [100 * (y / x - 1) for x, y in zip(ms(good), ms(bad)) if x]
        table.append("  %-10s %-11s / %-11s %s / %s mJ   %s / %s ms   %s %%   (%d races%s)" % (
            slot, a, b, mean_sd(column(0)), mean_sd(column(1)), mean_sd(ms(0), 3), mean_sd(ms(1), 3), mean_sd(saving, 1),
            len(ok), ", %d times too cheap to be seen" % unseen if unseen else ""))
        if any(redundant):
            lost += sum(s <= 0 for s in saving)
            savings.append(statistics.mean(saving))
            slower += [statistics.mean(change)] if change else []
        if statistics.mean(saving) <= (statistics.stdev(saving) if len(saving) > 1 else 0):
            v.check("P3: %s against %s has no clear winner" % (a, b))
    moved = [100 * (statistics.mean(second) / statistics.mean(first) - 1) for first, second in order.values() if second and any(first)]
    if moved:
        table.append("  Running second instead of first changed what a version needs by %+.0f%% (the middle one of %d versions)." % (statistics.median(moved), len(moved)))
    if savings:
        table.append("  The normal versions need %s to %s%% less than the energy-redundant ones, which change the time per request by %+.0f to %+.0f%%." % (
            less(min(savings)), less(max(savings)), min(slower or [0]), max(slower or [0])))
        v.note("P3 an energy-redundant version won %d of %d races" % (lost, sum(len(r) for k, r in races.items() if any(p["variant"].get("kind") == "redundant" for p in r[0]["phases"]))))
        if lost:
            v.check("P3: energy-redundant versions won %d races" % lost)
    return table


def paper_endpoints(out, v):
    windows = jsonl(out + "/v16-p5-endpoints.jsonl")
    if not windows:
        return ["P5 has not run here."]
    table = ["P5, joules per endpoint (section VII-E), %d windows of 10 s" % len(windows)]
    for d in windows:
        shown, eps = d["window"].get("shown_j", 0), d.get("endpoints", [])
        same = near(sum(e["energy_j"] for e in eps) + d.get("other_j", 0), shown)
        v.need(eps and same, "P5: endpoints and the rest are not the energy of On Campus in every window")
        table.append("  %.1f J, sums %s: %s" % (shown, "hold" if same else "DO NOT HOLD", " > ".join(
            "%s %.0f%%" % (e["endpoint"].split(".")[-1], 100 * e["energy_j"] / shown if shown else 0) for e in eps[:6])))
    v.note("P5 the sums hold in %d windows" % len(windows))
    return table


def paper_overhead(out, v):
    folder, seen = out + "/v16-p4/", {}
    for path in glob.glob(folder + "stress-*.txt"):
        hz, round = map(int, re.findall(r"\d+", os.path.basename(path)))
        ops = re.search(r"\bcpu\s+\d+\s+[\d.]+\s+[\d.]+\s+[\d.]+\s+([\d.]+)", read(path))
        web = re.search(r"\(([\d.]+) req/s\)", read(folder + "web-%d-%d.txt" % (hz, round)))
        if ops and web:
            seen.setdefault(hz, {})[round] = (float(ops.group(1)), float(web.group(1)))
    if not seen:
        return ["P4 has not run here."]
    if not v.need(0 in seen and len(seen) == 5 and len({len(r) for r in seen.values()}) == 1, "P4: some runs have no numbers (see v16-p4/)"):
        return ["P4 is not complete."]
    table, own = ["P4, what the agent costs (Table V, section VII-D): work done next to it, in %% of the same round without it, and its own CPU time in %% of one CPU, %d runs" % len(seen[0])], []
    for hz in sorted(seen)[1:]:
        cpu = {"stress": [], "web": []}
        for round in seen[hz]:
            looks = [tuple(map(int, l.split())) for l in read(folder + "cpu-%d-%d.txt" % (hz, round)).splitlines()]
            if v.need(len(looks) == 3, "P4: the agent's CPU time is not known at %d Hz in round %d" % (hz, round)):
                for name, a, b in (("stress", looks[0], looks[1]), ("web", looks[1], looks[2])):
                    cpu[name].append(100 * (b[0] - a[0]) / (b[1] - a[1]))
        part = [[100 * seen[hz][r][i] / seen[0][r][i] for r in seen[hz]] for i in (0, 1)]
        own.append(statistics.mean(cpu["web"] or [0]))
        table.append("  %3d Hz   stress-ng %s %%   On Campus %s %%   agent %s %% and %s %%" % (hz, mean_sd(part[0], 1), mean_sd(part[1], 1), mean_sd(cpu["stress"]), mean_sd(cpu["web"])))
        if hz == 99:
            v.note("P4 at 99 Hz: stress-ng %.1f%%, On Campus %.1f%%, the agent %.1f%% of one CPU" % (statistics.mean(part[0]), statistics.mean(part[1]), own[-1]))
            if min(map(statistics.mean, part)) < 97:
                v.check("P4: at 99 Hz more than 3% of the work is lost")
    if own != sorted(own):
        v.check("P4: the agent's CPU time does not grow with the rate")
    return table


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


# ---- V32: energy per site and page ----

# On Campus's request handlers, and the page each is for.
HANDLERS = {"search": "GET /search", "noticeBoard": "GET /", "login": "POST /login", "collegeReport": "GET /reports/college",
            "checkIn": "POST /attendance/checkin", "courseReport": "GET /reports/course/{id}", "notice": "GET /notices/{id}"}


def cmd_requests(out):
    v = Verdict()
    pages, sites, count, eps = (load("%s/v32-%s.json" % (out, n)) or {} for n in ("requests", "sites", "count", "endpoints"))
    servers = {s.get("comm"): s for s in pages.get("servers", [])}
    v.note(read(out + "/v32-caddy-version.txt").split(" ")[0].strip() or "version unknown")
    for s in (servers.get(comm) for comm in ("caddy", "oncampus")):
        if not v.need(s, "a server is missing: did it get requests, and a probe? (see v32-serve.txt)"):
            return v
        for name, r in (("pages", s), ("sites", next((o for o in sites.get("servers", []) if o.get("pid") == s.get("pid")), {}))):
            tot = sum(p.get("energy_j", 0) for p in r.get("pages", [])) + r.get("more_j", 0) + r.get("rest_j", 0)
            v.need(near(tot, s["energy_j"]), "%s: the %s add up to %.4f J, not %.4f J" % (s["comm"], name, tot, s["energy_j"]))
        top = ["%s %s%s %.1f%%" % (p.get("method"), p.get("host"), p.get("path"), p.get("pct", 0)) for p in s["pages"][:4]]
        v.note("%s: %s; for no page %.1f%%" % (s["comm"], ", ".join(top), 100 * s["rest_j"] / s["energy_j"]))
        # /count/1001 must have become /count/{id}: nobody's number or key may be kept.
        bad = [p["path"] for p in s["pages"] if any(part.isdigit() or len(re.sub(r"\D", "", part)) > 2 for part in p["path"].split("/")) or "?" in p["path"]]
        v.need(not bad, "%s: numbers are left in %s" % (s["comm"], bad[:3]))

    # Function names can't tell two sites apart that use the same part of Caddy.
    hosts = {p.get("host"): p.get("energy_j", 0) for s in sites.get("servers", []) if s.get("pid") == servers["caddy"]["pid"] for p in s.get("pages", [])}
    for host in ("127.0.0.1:8081", "shop.localhost:8081", "docs.localhost:8081"):
        v.need(hosts.get(host, 0) > 0, "no energy for Caddy's site %s" % host)
    v.note("Caddy's sites: " + ", ".join("%s %.1f%%" % (h, 100 * j / servers["caddy"]["energy_j"]) for h, j in sorted(hosts.items(), key=lambda r: -r[1])))

    asked = {p.get("path"): p.get("requests") for s in count.get("servers", []) for p in s.get("pages", [])}
    for path, how in (("/one/{id}/a", "HTTP/1.1"), ("/two/{id}/b", "HTTP/2")):
        v.need(asked.get(path) == 500, "%s requests for %s counted, 500 were made (%s)" % (asked.get(path), path, how))
    v.need(set(read(out + "/v32-http2.txt").split()) == {"2"}, "curl did not use HTTP/2 (see v32-http2.txt)")

    # A page is its handler and what is around it: reading the request, writing the answer.
    byname = {}
    for p in servers["oncampus"]["pages"]:
        byname[p["method"] + " " + p["path"]] = byname.get(p["method"] + " " + p["path"], 0) + p["energy_j"]
    compared = []
    for e in eps.get("endpoints", []):
        page = HANDLERS.get(e.get("handler", "").rsplit(".", 1)[-1])
        if page and e.get("samples", 0) >= 100:
            ratio = byname.get(page, 0) / e["energy_j"]
            compared.append("%s %.2f" % (page, ratio))
            v.need(0.97 <= ratio <= 1.35, "%s has %.2f times the energy of its handler" % (page, ratio))
    v.need(compared, "no handler of On Campus has 100 samples to compare with")
    v.note("page : handler " + ", ".join(compared))

    cost = {}
    for l in read(out + "/v32-cost.txt").splitlines():
        cost.setdefault(l.split()[0], []).append(int(l.split()[1]))
    if v.need(len(cost) == 2, "the cost of a probe is missing (v32-cost.txt)"):
        plain, probe = (statistics.median(cost[k]) / 1000 for k in ("plain", "-requests"))
        v.note("a probe costs about %.1f µs per request (Caddy: %.1f µs without, %.1f µs with)" % (probe - plain, plain, probe))
        if probe - plain > 10:
            v.check("that is a lot: is something else running?")
    return v


# ---- V35: the request X-ray ----

def cmd_xray(out):
    """Prefetch works on eight guesses next to the answer and after it; Optimized is done with it."""
    v = Verdict()
    for version in ("prefetch", "optimized"):
        x = next(iter((load("%s/v35-%s.json" % (out, version)) or {}).get("pages", [])), None)
        if not v.need(x and x["before"]["samples"] and x["after"]["samples"], "%s: no search has an X-ray (did On Campus get its two probes? see v35-serve.txt)" % version):
            return v
        own, rest = 0, x["meanwhile"] # rest: what a search started, and what ran while other requests did
        v.need(near(sum(w["energy_j"] for w in rest["work"]), rest["energy_j"]), "%s: the work before or after the answer does not add up" % version)
        for when in ("before", "after"):
            p = x[when]
            steps, work = sum(s["request_j"] + s["beside_j"] for s in p["steps"]), sum(w["energy_j"] for w in p["work"])
            v.need(near(steps, p["energy_j"]) and near(work, p["energy_j"]),
                   "%s, %s the answer: the steps add up to %.6f J and the work to %.6f J, not %.6f J" % (version, when, steps, work, p["energy_j"]))
            own += sum(w["energy_j"] for w in p["work"] if w["kind"] == "request")
        pages = [p for s in (load("%s/v35-%s-requests.json" % (out, version)) or {}).get("servers", []) for p in s["pages"]]
        page = next((p for p in pages if (p["method"], p["path"]) == ("GET", "/search")), {"energy_j": 0, "requests": 0})
        v.need(near(own, page["energy_j"]) and x["requests"] == page["requests"], "%s: %.6f J on the goroutines of %d searches, but /requests has %.6f J and %d" % (
            version, own, x["requests"], page["energy_j"], page["requests"]))

        # Go's own work after an answer, such as the garbage collector's, is there with both.
        whole = x["before"]["energy_j"] + x["after"]["energy_j"] + rest["energy_j"]
        late = {w["name"].split("/")[-1]: w for w in x["after"]["work"] if w["kind"] == "function"}
        percent = 100 * sum(w["energy_j"] for w in late.values()) / whole
        each = lambda j: 1000 * j / x["requests"]
        v.note("%s: %d searches, %d samples, each %.2f mJ before its answer and %.2f mJ after it; %.1f%% of all is late work of On Campus's own" % (
            version, x["requests"], x["before"]["samples"] + x["after"]["samples"], each(x["before"]["energy_j"]), each(x["after"]["energy_j"]), percent))
        if rest["energy_j"] >= whole / 100:
            v.note("%.2f mJ of it can be before the answer or after it" % each(rest["energy_j"]))
        if version == "prefetch":
            guesses = 100 * sum(w["energy_j"] for when in ("before", "after", "meanwhile") for w in x[when]["work"] if w["name"].endswith("search.prefetchGuess")) / whole
            v.note("its guesses are %.0f%%" % guesses)
            v.need(guesses >= 20, "Prefetch: only %.1f%% of a search's energy is search.prefetchGuess, want at least 20%%" % guesses)
            v.need(late.get("search.prefetchGuess", {}).get("started_by", "").endswith("search.rankPrefetch"), "Prefetch: search.prefetchGuess is not in what ran after the answer")
            if percent < 3: # with many free cores, the guesses can be done before the page is written
                v.check("Prefetch: only %.1f%% of a search's energy is late work" % percent)
        else:
            v.need(percent < 1, "Optimized: %.1f%% of a search's energy is its own late work, want none: %s" % (percent, ", ".join(late)))

    cost = {}
    for l in read(out + "/v35-cost.txt").splitlines():
        cost.setdefault(l.split()[0], []).append(int(l.split()[1]))
    if v.need(len(cost) == 2, "the cost of the second probe is missing (v35-cost.txt)"):
        one, two = (statistics.median(cost[k]) / 1000 for k in ("-requests", "-xray"))
        v.note("the second probe costs about %.1f µs per request (On Campus: %.1f µs with -requests, %.1f µs with -xray)" % (two - one, one, two))
        if two - one > 10:
            v.check("that is a lot: is something else running?")
    return v


# ---- V23: Redis and Postgres ----

def cmd_names(out):
    v = Verdict()
    v.note(", ".join(re.findall(r"v=[\d.]+|PostgreSQL\) [\d.]+", read(out + "/v23-versions.txt"))).replace("v=", "Redis ").replace("PostgreSQL) ", "Postgres "))
    for comm in ("redis-server", "postgres"):
        r = load("%s/v23-%s.json" % (out, comm)) or {}
        fs, shown = r.get("functions", []), r.get("window", {}).get("shown_j", 0)
        if not v.need(fs and shown > 0, "no energy for %s (did it run? see the v23 files)" % comm):
            continue
        files, names = {}, {}  # unnamed code by the file it is in, named functions; in percent
        for f in fs:
            name, p = f.get("function", ""), 100 * f.get("self_j", 0) / shown
            if name.startswith("[unknown]"):
                files[f.get("module") or "no file"] = files.get(f.get("module") or "no file", 0) + p
            elif name != "[kernel]":
                names[name] = names.get(name, 0) + p
        top = lambda rows, n: ", ".join("%s %.1f%%" % r for r in sorted(rows.items(), key=lambda r: -r[1])[:n])
        unnamed = sum(files.values())
        v.note("%s: %.1f%% on unnamed code%s, most on %s" % (comm, unnamed, " (%s)" % top(files, 3) if files else "", top(names, 4)))
        if unnamed >= 5:
            need = [m for m, p in sorted(files.items(), key=lambda r: -r[1]) if m.startswith("/") and p >= 0.2]
            v.check("%s has %.1f%% on unnamed code, want < 5%%. Get the names, then run V23 again: sudo scripts/debugfiles.sh %s" % (comm, unnamed, " ".join(need)))
    bad = [i.get("seq") for i in (load(out + "/v23-intervals.json") or {}).get("intervals", []) if not i.get("invariant_ok")]
    v.need(not bad, "interval sums differ from the active energy: %s" % bad)
    return v


# ---- V24: lab mode ----

def cmd_lab(out):
    v = Verdict()
    exits = dict(line.split() for line in read(out + "/v24-exits.txt").splitlines())
    said = lambda patch: read("%s/v24-%s.txt" % (out, patch)).strip()
    r = load(out + "/v24-good.json")
    if v.need(exits.get("good") == "0" and r, "good.patch: exit %s: %s" % (exits.get("good"), said("good")[-300:])):
        before, after = r["original"], r["patched"]
        v.note("good.patch: %.1f > %.1f mJ and %.1f > %.1f ms per request" % (
            1000 * before["j_per_request"], 1000 * after["j_per_request"], before["ms_mean"], after["ms_mean"]))
        v.need(r["same_answers"], "good.patch answers %s differently" % r["differs"])
        v.need(before["errors"] + after["errors"] == 0, "failed requests: %d and %d" % (before["errors"], after["errors"]))
        v.need(after["j_per_request"] < before["j_per_request"], "good.patch saves nothing")
    for patch, want in (("endless", "it gave no answer for /search"), ("network", "it tried to open a network connection")):
        if v.need(exits.get(patch) == "1" and want in said(patch), "%s.patch was not stopped as planned: exit %s: %s" % (patch, exits.get(patch), said(patch)[-300:])):
            v.note(patch + ".patch stopped")
    left = read(out + "/v24-left.txt").split("\n")
    v.need(not any(left), "left behind: %s" % left)
    return v


# ---- V25, V27: energy per service ----

def cmd_services(out, task):
    v = Verdict()
    r = load("%s/%s-services.json" % (out, task)) or {}
    w, rows = r.get("window", {}), r.get("services", [])
    if not v.need(rows and w.get("shown_j", 0) > 0, "no services (did the agent run? see %s-serve.txt)" % task):
        return v
    for name, kind in (("ecobpf-%s.service" % task, "systemd"), ("ecobpf-%s-box" % task, "container")):
        mine = [s for s in rows if s["service"] == name and s["service_kind"] == kind]
        if v.need(len(mine) == 1, "no %s called %s (see %s-setup.txt)" % (kind, name, task)):
            v.note("%s: %.2f J (%.1f%%)" % (name, mine[0]["energy_j"], mine[0]["pct"]))
    total = sum(s["energy_j"] for s in rows)
    v.need(near(total + w["unattributed_j"], w["active_j"]), "the services add up to %.6f J, active energy is %.6f J" % (total, w["active_j"]))
    v.note("%d services, %.2f J in all" % (len(rows), total))
    unknown = sum(s["pct"] for s in rows if not s["service_kind"])
    if unknown >= 1:
        v.check("%.1f%% of the energy is in no service that has a name" % unknown)
    share = hot_share((load("%s/%s-box.json" % (out, task)) or {}).get("functions", []), "self_j")
    v.need(share is not None and abs(share - HOT_SHARE) <= HOT_TOL, "inside the container, main.hot has %s of hot + warm, want %.0f%%" % (
        "no share" if share is None else "%.0f%%" % (100 * share), 100 * HOT_SHARE))
    h = load("%s/%s-health.json" % (out, task)) or {}
    v.note("%s, idle %.2f W from %s" % (h.get("source"), h.get("idle_watts", 0), h.get("idle_source")))
    v.need(h.get("source") == "mock" or h.get("idle_watts", 0) > 0, "the agent found no calibration: %s" % h.get("idle_source"))
    return v


# ---- V26: the Prometheus page ----

def scrape(path):
    """{(metric, node, source, the other labels): value} of a saved /metrics page."""
    rows = {}
    for line in read(path).splitlines():
        m = re.match(r'ecobpf_(\w+)_total\{(.*)\} (\S+)$', line)
        if m:
            labels = dict(re.findall(r'(\w+)="((?:[^"\\]|\\.)*)"', m.group(2)))
            rows[m.group(1), labels.pop("node"), labels.pop("source"), tuple(labels.values())] = float(m.group(3))
    return rows


def cmd_metrics(out):
    v = Verdict()
    before, after = scrape(out + "/v26-before.txt"), scrape(out + "/v26-after.txt")
    r = load(out + "/v26-intervals.json") or {}
    ivs = r.get("intervals", [])
    if not v.need(before and after and ivs, "no metrics or no intervals (did the agent run? see v26-serve.txt)"):
        return v
    v.need({k[1:3] for k in after} == {(r["node"], ivs[0]["source"])}, "rows are marked %s, want %s and %s" % (sorted({k[1:3] for k in after}), r["node"], ivs[0]["source"]))
    get = lambda rows, metric, *names: rows.get((metric, r["node"], ivs[0]["source"], names), 0)

    def seen(rows):  # the counters started with the first interval: how many of them are in this page?
        n, total = 0, 0.0
        while n < len(ivs) and not near(total, get(rows, "package_joules")):
            total, n = total + ivs[n]["package_j"], n + 1
        return n if near(total, get(rows, "package_joules")) else None
    first, last = seen(before), seen(after)
    if not v.need(ivs[0]["seq"] == 1 and first and last and first < last, "the package counter fits no interval of the API"):
        return v
    between = ivs[first:last]
    grown = lambda metric, *names: get(after, metric, *names) - get(before, metric, *names)
    active = sum(i["active_j"] for i in between)
    v.need(near(grown("active_joules"), active), "active energy grew by %.6f J, the API says %.6f J" % (grown("active_joules"), active))
    want = {}
    for i in between:
        for p in i["processes"]:
            want[p["service"], p["service_kind"]] = want.get((p["service"], p["service_kind"]), 0) + p["energy_j"]
    seconds = sum(i["interval_ms"] for i in between) / 1000
    rows = {k[3]: grown("service_joules", *k[3]) for k in after if k[0] == "service_joules"}
    old = {k[3] for k in before if k[0] == "service_joules"}
    wrong = ["%s: %.6f J, the API says %.6f J" % (n[0], j, want.get(n, 0)) for n, j in rows.items() if len(n) == 2 and n in old and abs(j - want.get(n, 0)) > 1e-6 * active]
    v.need(not wrong, "; ".join(wrong[:3]))
    for metric in ("service_joules", "program_joules", "function_self_joules", "endpoint_joules"):
        names = [k[3] for k in after if k[0] == metric]
        total = sum(get(after, metric, *n) for n in names)
        v.need(near(total + get(after, "unattributed_joules"), get(after, "active_joules")), "%s add up to %.6f J, active is %.6f J" % (metric, total, get(after, "active_joules")))
        v.need(len(names) <= 101, "%s has %d rows" % (metric, len(names)))
    top = sorted(((j, n) for n, j in rows.items() if len(n) == 2), reverse=True)[:3]
    v.note("%d rows from %s; %s" % (len(after), ivs[0]["source"], ", ".join("%s %.2f W" % (n[0], j / seconds) for j, n in top)))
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
    history = h.get("history") or {}
    v.need(history.get("limit_bytes") and not history.get("last_error"), "the service saves no history: %s" % (h.get("history"),))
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

def table_rows(text):
    """The rows of `ecobpf compare`: (change, before, after, name). The ± is left out."""
    return re.findall(r"^ *([+-]?[0-9.]+)(?: +[0-9.]+)? +([0-9.]+|-) +([0-9.]+|-)  (\S.*)$", text, re.M)


def cmd_compare(out, rate=40.0):
    """compare's numbers, computed again from the two recorded files, and a race of the same pair."""
    v = Verdict()
    runs = [load("%s/v19-%s.json" % (out, n)) for n in ("naive", "optimized")]
    if not v.need(all(runs), "a recording is missing (see v19-record.txt)"):
        return v

    def per_request(run, frame=None):  # mJ of On Campus per request, or of the stacks with this frame
        j = sum(s["energy_j"] for s in run["flame"]["stacks"]
                if s["comm"] == "oncampus" and (frame is None or any(f.endswith(frame) for f in s["frames"])))
        return 1000 * j / span(run["flame"]["window"]) / rate

    want = [per_request(r) for r in runs]
    rows = table_rows(read(out + "/v19-compare.txt"))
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
    v.need(any(r[2] == "-" and "search.rankNaive" in r[3] for r in rows), "the list does not show that rankNaive is gone")
    # Optimized does so little that it can be one of the "other functions", within its ±.
    v.need(per_request(runs[1], "search.rankOptimized") > 0, "no rankOptimized in the second recording")
    svg = read(out + "/v19.svg")
    v.need("search.rankNaive" in svg and svg.rstrip().endswith("</svg>"), "no flamegraphs in v19.svg")

    # The Staff Room's race gets joules per request in another way: from /functions and its own request counter.
    phases = (((load(out + "/v19-race.json") or {}).get("compare") or {}).get("last") or {}).get("phases", [])
    race = {p["variant"]["name"]: 1000 * p.get("j_per_request", 0) for p in phases if p.get("have_energy")}
    if v.need(len(race) == 2, "no finished race to compare with"):
        for run, name, frame, tolerance in ((runs[0], "naive", "search.rankNaive", 0.25), (runs[1], "optimized", "search.rankOptimized", 0.5)):
            here = per_request(run, frame)
            v.note("%s %.3g mJ here, %.3g in the race" % (name, here, race[name]))
            stacks = [s for s in run["flame"]["stacks"] if s["comm"] == "oncampus" and any(f.endswith(frame) for f in s["frames"])]
            variance, samples = sum(s.get("variance_j2", 0) for s in stacks), sum(s.get("samples", 0) for s in stacks)
            chance = 1000 * 1.96 * math.sqrt(variance * (1 + 1 / samples)) / span(run["flame"]["window"]) / rate if samples else 0
            if abs(here - race[name]) > max(chance, tolerance * race[name]):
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


# ---- V21 and V22: "what if", predicted and raced ----

class Pair:
    """One pair of versions ("search-naive-optimized") in V21's folder."""

    def __init__(self, out, name):
        self.out, self.name = out, name
        self.slot, self.now, self.then = name.split("-")
        slots = (load(out + "/v21-status.json") or {}).get("slots", [])
        self.functions = {v["name"]: [v["func"]] + v["helpers"] for s in slots if s["name"] == self.slot for v in s["variants"]}
        # A file from before 2026-12-30 has its one function at the top.
        self.predictions = [dict(p, **p["functions"][0]) if "functions" in p else p for p in jsonl("%s/v21-%s-whatif.json" % (out, name))]
        self.title = "%s %s > %s" % (self.slot, self.now, self.then)

    def cycles(self, version):
        """Cycles of the version's functions, with all they call, per request."""
        answer = load("%s/v21-%s-%s-functions.json" % (self.out, self.name, version)) or {"functions": []}
        weight = sum(f["total_weight"] for f in answer["functions"] if f["function"] in self.functions[version])
        return weight / span(answer["window"]) / self.rate(version)

    def rate(self, version):
        return rates(self.out)["v21-%s-%s" % (self.name, version)]

    def cheaper(self):
        """How many percent cheaper the other version is, counted in cycles per request."""
        return 100 * (1 - self.cycles(self.then) / self.cycles(self.now))

    def percent(self):
        """The same, as it was predicted with; 0 if there was nothing to predict."""
        return self.predictions[0]["percent"] if self.predictions else 0.0

    def watts(self):
        """The predicted saving. A version's helpers run beside it, so their savings add up."""
        return sum(p["saved_j"] / p["seconds"] for p in self.predictions)


def pairs(out, file=r"v21-(\w+-\w+-\w+)-whatif\.json"):
    """The pairs that have such a file, by name."""
    names = [re.fullmatch(file, f) for f in sorted(os.listdir(out))]
    return {m.group(1): Pair(out, m.group(1)) for m in names if m}


def raced_pairs(out, predicted):
    """The pairs that V22 raced, each with its prediction (None if V21 had none)."""
    known = pairs(predicted)
    return {name: known.get(name) for name in pairs(out, r"v22-(\w+-\w+-\w+)-1\.json")}


def rates(out):
    """Requests per second of every run, from the lines "name requests seconds requests seconds"."""
    found = {}
    for line in read(out + "/whatif-served.txt").splitlines():
        name, r0, s0, r1, s1 = line.split()
        found[name] = (float(r1) - float(r0)) / (float(s1) - float(s0))
    return found


def cmd_served():
    traffic = json.load(sys.stdin)["traffic"]
    return "%d %.3f" % (traffic["requests"], traffic["elapsed_s"])


def cmd_cheaper(out, name):
    """Lines "function percent" for `ecobpf whatif`; none if the other version is not cheaper."""
    p = Pair(out, name)
    percent = p.cheaper()
    return "\n".join("%s %.3f" % (f, percent) for f in p.functions[p.now] if percent > 0)


def cmd_predictions(out):
    """V21's table."""
    rows = ["| Pair | Functions that get cheaper | By (cycles per request) | Predicted saving |", "|---|---|---|---|"]
    for p in pairs(out).values():
        names = ", ".join("`%s`" % a["function"].split("/")[-1] for a in p.predictions)
        rows.append("| %s | %s | %.1f%% | %.2f W |" % (p.title, names or "none", p.percent(), p.watts()))
    return "\n".join(rows)


def same_rate(v, what, found):
    return v.need(max(found) - min(found) <= 0.03 * max(found),
                  "%s: %s requests per second, not the same load (lower the rate with PAIRS)" % (what, " and ".join("%.1f" % r for r in found)))


def cmd_predicted(out):
    v = Verdict()
    v.need(pairs(out), "no predictions (see whatif-runs.txt)")
    for p in pairs(out).values():
        run = load("%s/v21-%s-%s.json" % (out, p.name, p.now))
        if not v.need(run and (p.predictions or p.cheaper() <= 0), "%s: no recording or no prediction" % p.title):
            continue
        same_rate(v, p.title, [p.rate(p.now), p.rate(p.then)])
        for a in p.predictions:  # the same arithmetic, done here from the recorded stacks
            whole = sum(s["energy_j"] for s in run["flame"]["stacks"] if s["comm"] == "oncampus" and a["function"] in s["frames"])
            v.need(near(a["saved_j"], whole * a["percent"] / 100, 1e-6) and near(a["seconds"], span(run["flame"]["window"]), 1e-3),
                   "%s: whatif says %.3f J for %s, the stacks say %.3f" % (p.title, a["saved_j"], a["function"], whole * a["percent"] / 100))
            v.need("prediction" in a["note"], "%s: an answer that is not called a prediction" % p.title)
        v.note("%s: %.1f%% cheaper, %.2f W less" % (p.title, p.percent(), p.watts()))
    return v


def raced(out, p):
    """The saving RAPL showed for the pair and how far two equal runs were apart, in watts; None if a run is missing."""
    watts = []
    for i in range(1, 5):  # now, then, then, now
        w = (load("%s/v22-%s-%d.json" % (out, p.name, i)) or {}).get("window")
        if not w:
            return None
        watts.append(w["package_j"] / span(w))
    now, then = (watts[0], watts[3]), (watts[1], watts[2])
    return sum(now) / 2 - sum(then) / 2, max(abs(now[0] - now[1]), abs(then[0] - then[1]))


def race_error(predicted, saved, spread):
    """How far a prediction is from the race, in watts. In percent too, if the race itself shows a clear saving."""
    off = predicted - saved
    if abs(off) <= spread:
        return "%+.2f W, within that" % off
    if abs(saved) <= max(spread, 0.05):
        return "%+.2f W; the race shows no clear saving" % off
    return "%+.2f W (%+.0f%%)" % (off, 100 * off / abs(saved))


def cmd_whatif_table(out, predicted):
    """V22's table, the one S25 asks for."""
    rows = ["| Pair | Cheaper by | Predicted saving | Raced (RAPL, same request rate) | Two equal runs differ by | Error |", "|---|---|---|---|---|---|"]
    for p in raced_pairs(out, predicted).values():
        r = p and raced(out, p)
        if r:
            rows.append("| %s | %.1f%% | %.2f W | %.2f W | %.2f W | %s |" % (p.title, p.percent(), p.watts(), *r, race_error(p.watts(), *r)))
    return "\n".join(rows)


def cmd_whatif(out, predicted):
    v = Verdict()
    worst = None
    v.need(raced_pairs(out, predicted), "no races (see v22-oncampus.txt)")
    for name, p in raced_pairs(out, predicted).items():
        if not v.need(p, "%s: raced, but V21 has no prediction for it" % name):
            continue
        r = raced(out, p)
        if not v.need(r, "%s: a race run is missing" % p.title):
            continue
        same_rate(v, p.title, [p.rate(p.now)] + [rates(out)["v22-%s-%d" % (p.name, i)] for i in range(1, 5)])
        off = p.watts() - r[0]
        v.note("%s: predicted %.2f W, raced %.2f W" % (p.title, p.watts(), r[0]))
        if worst is None or abs(off) > abs(worst[0]):
            worst = off, p.title
    if (load(out + "/v22-health.json") or {}).get("source") == "mock":
        v.check("mock watts are the same at any load, so these races say nothing")
    elif worst:
        v.check("say in state/victus.md why the worst one is off: %s, by %+.2f W" % (worst[1], worst[0]))
    return v


# ---- V29: energy git blame ----

PLANTED = "auth: keep only a hash of each session token"  # scripts/testdata/planted/0006*
# The patch's own function is so small that Go inlines it into the one that calls it, and
# inlined code counts for the function it is in.
WASTED_IN = ("auth.(*Sessions).Get", "auth.sessionKey")


def cmd_blame(out):
    """The answer for ten commits, worked out again from the log: only the planted one is to blame."""
    v = Verdict()
    try:
        with blame.opened(out + "/v29-blame.json.gz", "rt") as f:
            log = json.load(f)
    except (OSError, ValueError):
        v.need(False, "no log: " + (read(out + "/v29-range.txt") + read(out + "/v29-progress.txt")).strip()[-300:])
        return v
    judged = blame.judge(log)
    if len(judged) != 11:
        v.check("only %d commits, and the test needs all 10" % (len(judged) - 1))
    more = [c["subject"] for c in judged if c["what"] == "MORE"]
    v.need(more == [PLANTED], "it blames %s, and only %r wastes energy" % (more or "nobody", PLANTED))
    odd = [c["subject"] for c in judged if c["what"] == "less"]
    v.need(not odd, "it says that these use less: %s" % odd)
    change = lambda c: statistics.median(c["after"]) / statistics.median(c["before"]) - 1
    for c in judged:
        if c["subject"] == PLANTED and c.get("functions"):
            (function, _, _), joules = c["functions"][0]
            v.note("the planted commit: %.2f > %.2f mJ per request (%+.0f%%), %+.2f mJ of it in %s" % (
                1000 * statistics.median(c["before"]), 1000 * statistics.median(c["after"]), 100 * change(c), 1000 * joules, blame.short(function)))
            v.need(blame.short(function) in WASTED_IN, "the biggest change is in %s, not in %s" % (blame.short(function), WASTED_IN[0]))
    rest = [100 * change(c) for c in judged if c["subject"] != PLANTED and "after" in c]
    if rest:
        v.note("the other %d: %+.0f%% to %+.0f%%" % (len(rest), min(rest), max(rest)))
    v.need(PLANTED in read(out + "/v29-blame.txt").split("more energy:")[-1], "v29-blame.txt does not name the commit")
    v.note("source %s" % log["agent"]["source"])
    return v


# ---- V30: the dashboard ----

def cmd_dashboard(out):
    """What the dashboard asks for: every answer is there, quick and small, and the flow adds up."""
    v = Verdict()
    rows = [l.split(" ", 3) for l in read(out + "/v30-answers.txt").splitlines()]
    if not v.need(len(rows) == 6 and all(r[0] == "200" for r in rows), "an answer is missing: %s" % [r[3] for r in rows if r[0] != "200"]):
        return v
    for _, seconds, size, what in rows:
        if float(seconds) > 0.5 or int(size) > 5e6:
            v.check("/%s took %.2f s for %.1f MB" % (what, float(seconds), int(size) / 1e6))
    flow = load(out + "/v30-1.json") or {}
    programs, w = flow.get("programs", []), flow.get("window", {})
    total = sum(p["energy_j"] for p in programs)
    v.need(near(total, w.get("shown_j", -1)), "the programs add up to %.4f J, shown is %.4f J" % (total, w.get("shown_j", 0)))
    for p in programs:
        steps = sum(s["energy_j"] for s in p["steps"])
        v.need(steps <= p["energy_j"] * (1 + 1e-6), "%s: its steps have %.4f J, it has only %.4f J" % (p["comm"], steps, p["energy_j"]))
    campus = next((p for p in programs if p["comm"] == "oncampus"), {"steps": [], "energy_j": 0})
    requests = [s for s in campus["steps"] if s["kind"] == "request"]
    v.need(any(s["name"].endswith("web.(*Server).search") for s in requests), "On Campus has no search requests in /flow: %s" % [s["name"] for s in campus["steps"]][:5])
    pages = read(out + "/v30-pages.txt").strip()
    if pages != "no node":
        v.need(pages.endswith("pages ok"), "the pages: " + pages[-300:])
    lanes = (load(out + "/v30-lanes.json") or {}).get("slots", {})
    v.need(max(lanes.get("search", [0])) > 0, "the Staff Room has no watts for the search")
    v.check("now look at it in a browser: victus/tasks/V30-dashboard.md")
    v.note("%s; the biggest request: %s" % (pages.splitlines()[-1] if pages else "no pages", ", ".join("%s %.2f W" % (s["name"].split("/")[-1], s["energy_j"] / w["seconds"]) for s in requests[:1])))
    return v


# ---- V31: the ± ----

def cmd_chance(out):
    """30 looks at the busyloop's six functions, whose work never changes: about 19 of 20
    values have to be inside their ± around the average. Then On Campus, recorded twice without
    a change: how much of what differs is more than chance. That is the load, no error."""
    v = Verdict()
    looks = [load(out + "/v31-%02d.json" % i) for i in range(30)]
    if not v.need(all(a and a["window"]["samples"] for a in looks), "a look without samples"):
        return v
    if not v.need(all(a["window"]["active_j"] > a["window"]["unattributed_j"] for a in looks), "a look without active energy: is the idle baseline too high? (V3)"):
        return v
    outside, count = 0, 0
    for part in range(1, 7):
        seen = []  # by look: the function's share of the energy, and the ± of that, in percent
        for a in looks:
            all_j = (a["window"]["active_j"] - a["window"]["unattributed_j"]) / 100
            seen += [(f["self_j"] / all_j, f["self_margin_j"] / all_j) for f in a["functions"] if f["comm"] == "busyloop" and f["function"] == "main.part%d" % part]
        if not v.need(len(seen) >= 28, "main.part%d is in %d of 30 looks" % (part, len(seen))):
            continue
        mean = sum(x[0] for x in seen) / len(seen)
        off = sum(abs(share - mean) > pm for share, pm in seen)
        outside, count = outside + off, count + len(seen)
        v.note("part%d %.1f%% ± %.1f%%, %d outside" % (part, mean, sum(x[1] for x in seen) / len(seen), off))
    if count:  # 5% of 180 values are 9. More than 19 come by chance once in 1,000 runs
        v.need(outside <= 0.105 * count, "%d of %d values are outside their ±, want about 1 in 20" % (outside, count))
        v.note("%d of %d values outside their ± (%.1f%%, want about 5%%)" % (outside, count, 100.0 * outside / count))
    listed = [r for r in table_rows(read(out + "/v31-compare.txt")) if r[3] != "total"]
    rest = [int(m.group(1)) for m in (re.match(r"(\d+) other function", r[3]) for r in listed) if m]
    if v.need(listed, "no comparison of the two recordings (see v31-compare.txt)"):
        more = len(listed) - len(rest)
        v.note("On Campus recorded twice: %d of %d functions differ by more than their ±" % (more, more + sum(rest)))
    return v


# ---- V36: programs that end within a moment ----

def cmd_ended(out):
    v = Verdict()
    ivs = jsonl(out + "/v36-energy.json")
    if not v.need(len(ivs) >= 10, "only %d intervals (see v36-warnings.txt)" % len(ivs)):
        return v
    joules, short, functions = {}, set(), 0  # by program
    for iv in ivs:
        for p in iv["processes"]:
            joules[p["comm"]] = joules.get(p["comm"], 0) + p["energy_j"]
            if p["comm"] == "sha256sum":
                short.add(p["pid"])
        functions += sum(r["self_j"] for r in iv["rows"] if not r["function"].startswith("[unknown]"))
    total = sum(joules.values())
    pct = lambda j: 100 * j / total
    v.note("%d programs called sha256sum used %.1f%% of the energy" % (len(short), pct(joules.get("sha256sum", 0))))
    v.need(pct(joules.get("?", 0)) < 1, "%.1f%% of the energy is of programs without a name, want < 1%%" % pct(joules.get("?", 0)))
    v.need(all(iv["invariant_ok"] for iv in ivs), "the sums differ from the active energy")
    if len(short) < 200:
        v.check("only %d short programs had a sample, too few to say anything" % len(short))
    v.note("%.1f%% is in functions with a name; the agent itself used %.1f%%" % (pct(functions), pct(joules.get("ecobpf", 0))))
    lost = [w for w in warns(out + "/v36-warnings.txt") if "reports about programs" in w]
    v.need(not lost, " ".join(lost))
    return v


# ---- V37: the computer sleeps ----

def cmd_slept(out):
    v = Verdict()
    said = re.search(r"the computer slept for (\S+)", read(out + "/v37-energy.txt"))
    if said:
        v.note("slept for %s" % said.group(1))
    else:
        v.check("no interval was left out: did it sleep at all? %s" % " ".join(read(out + "/v37-sleep.txt").split())[:200])
    ivs = raw_intervals(out + "/v37-top.txt")
    if v.need(len(ivs) >= 20, "only %d intervals (see v37-top.txt)" % len(ivs)):
        rate = lambda iv, cpu: sum(iv[1].get(cpu, (0, 0))[:2])
        slow = [cpu for cpu in sorted(ivs[0][1]) if min(rate(iv, cpu) for iv in ivs[-5:]) < 50]
        v.need(not slow, "these CPUs have hardly any samples after the sleep: %s" % slow)
        again = any("counters of some CPUs had stopped" in w for w in warns(out + "/v37-top.txt"))
        v.note("%d CPUs, their counters %s" % (len(ivs[0][1]), "had stopped and were opened again" if again else "went on by themselves"))
    es = jsonl(out + "/v37-energy.txt")
    if v.need(len(es) >= 15, "only %d intervals with joules (see v37-energy.txt)" % len(es)):
        watts = [e["package_j"] / e["interval_ms"] * 1000 for e in es]
        v.note("%.1f W in the middle, %.1f W at most" % (statistics.median(watts), max(watts)))
        v.need(max(watts) < 3 * statistics.median(watts), "one interval has the energy of the sleep in it")
        v.need(all(e["invariant_ok"] for e in es), "the sums differ from the active energy")
    return v


# ---- `victus.sh todo`: which tasks still need a run ----

GO_PATH = 'go (run it as: sudo env "PATH=$PATH" scripts/victus.sh todo)'
BOXES = "Docker or Podman"

# ---- V38: what holds the watts down ----

def limits(path):
    """What `scripts/doctor.sh limits` said: {"clocks": [(now, highest allowed, highest possible) in MHz],
    "power": [(zone, name, watts)], "throttled": {core or package: times}, and the single settings by name}."""
    said = {"clocks": [], "power": [], "throttled": {}}
    for line in read(path).splitlines():
        name, _, text = line.partition(": ")
        words = text.split()
        if re.match(r"cpu\d+$", name) and len(words) >= 4 and words[3].isdigit():
            said["clocks"].append(tuple(int(w) // 1000 if w.isdigit() else 0 for w in (words[0], words[2], words[3])))
        elif name.startswith("power limit"):
            m = re.match(r"([\d.]+) W .*rated (\S+) W, enabled (\S+)", text)
            if m and m.group(3) != "0" and float(m.group(1)) > 0:
                said["power"].append((name.split()[2], name.split()[-1], float(m.group(1))))
            if m and m.group(2) not in ("-", "0.00"):
                said["rated"] = float(m.group(2))
        elif name.startswith("throttled ") and words and words[0].isdigit():
            said["throttled"][name[len("throttled ("):-1]] = int(words[0])
        elif words:
            said[name] = text
    return said


def cmd_limits(out):
    """The likely reason for the watts at full load. Every finding is a CHECK: the owner decides what to change."""
    v = Verdict()
    rows, before, load = turbostat(out + "/v38-turbostat.txt"), limits(out + "/v38-before.txt"), limits(out + "/v38-load.txt")
    if not v.need(len(rows) >= 60 and "PkgWatt" in rows[0], "turbostat has no numbers (see v38-turbostat.txt)"):
        return v
    column = lambda name, part: statistics.mean(r.get(name, 0) for r in part)
    early, late = rows[2:7], rows[-20:]
    watts, mhz, heat = (column(n, late) for n in ("PkgWatt", "Bzy_MHz", "PkgTmp"))
    v.need(column("Busy%", late) > 90, "the CPUs were only %.0f%% busy" % column("Busy%", late))
    fell = watts < 0.7 * column("PkgWatt", early)
    v.note("%.1f W and %.0f MHz at %.0f °C after a minute, %.1f W and %.0f MHz in the first seconds" % (watts, mhz, heat, column("PkgWatt", early), column("Bzy_MHz", early)))
    if load.get("rated"):
        v.note("the CPU is rated for %.0f W" % load["rated"])
    allowed = max([c[1] for c in load["clocks"]] or [0])
    possible = max([c[2] for c in load["clocks"]] or [0])
    found = ["the power limit %s of %s is %.1f W" % (name, zone, w) for zone, name, w in load["power"] if 0.9 * w <= watts <= 1.1 * w]
    hotter = ["%d times (%s)" % (n - before["throttled"].get(k, 0), k) for k, n in load["throttled"].items() if n > before["throttled"].get(k, 0)]
    if hotter:
        found.append("it was too hot and slowed down %s" % ", ".join(hotter))
    settings = ["%s is %s" % (k, load[k]) for k, free in (("no_turbo", "0"), ("max_perf_pct", "100"), ("boost", "1")) if load.get(k, free) != free]
    if allowed < 0.95 * possible:
        settings.append("scaling_max_freq is %d MHz" % allowed)
    if settings:
        found.append("the settings hold the clock down: %s" % ", ".join(settings))
    if found:
        v.check("likely cause: %s" % "; ".join(found))
    elif fell or possible and mhz < 0.6 * possible:
        v.check("%s, and no limit that Linux shows says why: look at the charger and at the firmware (v38-load.txt, v38-turbostat-all.txt)" % (
            "the watts fall under load" if fell else "the clock stays far below the %d MHz that the CPU can do" % possible))
    else:
        v.note("nothing holds it down")
    return v


# ---- V39: the demo ----

def cmd_demo(out):
    v = Verdict()
    said = read(out + "/v39-demo.txt").strip()
    for line in re.findall(r"^  FAIL  (.*)$", said, re.M):
        v.fail(" ".join(line.split()))
    v.need(v.fails or "PASS: the demo ran twice in a row" in said, said.split("\n")[-1])
    for step in "the slow function", "race", "fix it, live":  # what the talk is about, from the last time
        found = re.findall(r"^  PASS  %s +\S+ s  (.*)$" % step, said, re.M)
        if found:
            v.note(found[-1])
    return v


# The tasks that need no hands, in the order to run them: minutes, and what each one needs. V37
# comes last, because the laptop sleeps in it.
TASKS = [
    ("V1", 0.2), ("V2", 1), ("V3", 1), ("V38", 1.5, "turbostat"), ("V4", 0.5), ("V5", 0.5), ("V6", 0.5), ("V7", 1), ("V8", 1), ("V9", 2), ("V11", 0.5), ("V14", 1),
    ("V12", 6), ("V17", 1, "caddy"), ("V32", 2, "caddy"), ("V35", 2), ("V18", 1.5, "no installed agent"), ("V19", 2), ("V20", 1),
    ("V21", 6), ("V22", 12, "V21's predictions, committed"), ("V23", 1, "redis-server", "postgres"), ("V24", 3, GO_PATH, "bin/ecobpf-lab"),
    ("V25", 1, BOXES), ("V26", 0.5), ("V27", 1, "the image ecobpf:dev"), ("V30", 2), ("V31", 2.5), ("V36", 0.5), ("V39", 7, "caddy", "no installed agent"), ("V29", 17, GO_PATH),
    ("V16", 70, "V3 V5 V6 V9 V12 V14 first", "perf", "turbostat", "stress-ng"), ("V37", 1, "rtcwake"),
]
BY_HAND = "V15 (steps 1 and 6), V28, the second half of V30, V33, V34"
KERNEL_PART = "internal/bpf/sampler.bpf.c"  # when it has changed, V4 and V5 have to run again


def run(*argv):
    """What a command prints, or None if it fails."""
    try:
        p = subprocess.run(argv, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, universal_newlines=True)
    except OSError:
        return None
    return p.stdout.strip() if p.returncode == 0 else None


def git(*argv):
    return run("git", "-c", "safe.directory=" + os.getcwd(), *argv)


def there(need, done):
    """Is this need of a task there?"""
    if need.endswith(" first"):  # other tasks, because their results decide whether this one makes sense
        return all(done.get(t, ("",))[0] in ("PASS", "CHECK") for t in need.split()[:-1])
    if need in ("perf", "turbostat"):  # Ubuntu has a stand-in for them that only says what to install
        return run(need, "--version") is not None
    boxes = shutil.which("docker") or shutil.which("podman")
    if need == BOXES:
        return bool(boxes)
    if need.startswith("the image "):
        return bool(boxes) and run(boxes, "image", "inspect", need.split()[-1]) is not None
    if need == "no installed agent":
        return not os.path.exists("/etc/systemd/system/ecobpf.service")
    if need == "V21's predictions, committed":
        return bool(git("ls-files", "victus/results/*/v21-predictions.md"))
    if need == "postgres":
        return bool(glob.glob(os.environ.get("PGBIN", "/usr/lib/postgresql/*/bin") + "/postgres"))
    if need == "caddy":
        return shutil.which(os.environ.get("CADDY", "caddy")) is not None
    if "/" in need.split()[0]:
        return os.access(need, os.X_OK)
    return shutil.which(need.split()[0]) is not None


def results(folder):
    """{task: (result, folder of the run)} of the newest run of each task that counts."""
    kernel_part = git("log", "-1", "--format=%h", "--", KERNEL_PART)
    newest = {}
    for path in sorted(glob.glob(folder + "/*/summary.md")):  # their names begin with the time
        text = read(path)
        if "NOT EVIDENCE" in text and not os.environ.get("VICTUS_SELFTEST_MOCK_WATTS"):
            continue  # mock watts
        where = os.path.dirname(path)
        commit = os.path.basename(where).split("-")[1]
        for task, result in re.findall(r"^\| (V\d+) \| (PASS|FAIL|CHECK) \|", text, re.M):
            old = task in ("V4", "V5") and kernel_part and git("merge-base", "--is-ancestor", kernel_part, commit) is None
            newest[task] = ("the kernel part has changed since" if old else result, where)
    return newest


def cmd_todo(folder="victus/results"):
    """Prints the tasks to run on stdout, for the script, and the plan for the person on stderr."""
    say = lambda *words: print(*words, file=sys.stderr)
    done, now, later = results(folder), [], []
    for task, minutes, *needs in TASKS:
        result, where = done.get(task, ("not run yet", ""))
        if result in ("PASS", "CHECK"):
            continue
        missing = [n for n in needs if not there(n, done)]
        if missing:
            later.append((task, ", ".join(missing)))
        else:
            now.append((task, minutes, result))
    if any(t[0] == "V3" for t in now) and not any(t[0] == "V2" for t in now):
        now.insert(0, ("V2", 1, "V3 needs its numbers"))
    if now:
        say("To run now, about %.0f minutes in all:" % sum(t[1] for t in now))
        for task, _, why in now:
            say("  %-4s %s" % (task, why))
    if later:
        say("Something is missing for these, and victus/tasks/ says how to get it:")
        for task, missing in later:
            say("  %-4s needs %s" % (task, missing))
    look = ["%s (%s)" % (t, done[t][1]) for t, *_ in TASKS if done.get(t, ("",))[0] == "CHECK"]
    if look:
        say("Ended in CHECK, so somebody has to look at them once: " + ", ".join(look))
    say("By hand, not from here: " + BY_HAND)
    return " ".join(t[0] for t in now)


COMMANDS = {
    "doctor": cmd_doctor, "power": cmd_power, "calibrate": cmd_calibrate, "sampler": cmd_sampler, "top": cmd_top,
    "energy": cmd_energy, "frames": cmd_frames, "serve": cmd_serve, "race": cmd_race, "loadgen": cmd_loadgen,
    "config": cmd_config, "endpoints": cmd_endpoints, "caddy": cmd_caddy, "install": cmd_install, "compare": cmd_compare,
    "ghosts": cmd_ghosts, "served": cmd_served, "cheaper": cmd_cheaper, "predictions": cmd_predictions,
    "predicted": cmd_predicted, "whatif-table": cmd_whatif_table, "whatif": cmd_whatif, "names": cmd_names,
    "lab": cmd_lab, "services": cmd_services, "metrics": cmd_metrics, "blame": cmd_blame, "dashboard": cmd_dashboard, "chance": cmd_chance,
    "requests": cmd_requests, "xray": cmd_xray, "ended": cmd_ended, "slept": cmd_slept, "todo": cmd_todo,
    "paper": cmd_paper, "paper-table": cmd_paper_table, "limits": cmd_limits, "demo": cmd_demo,
}


def main(argv):
    if len(argv) < 2 or argv[1] not in COMMANDS:
        print("usage: victus_check.py {%s} FILES..." % "|".join(sorted(COMMANDS)), file=sys.stderr)
        return 2
    try:
        answer = COMMANDS[argv[1]](*argv[2:])
        print(answer if isinstance(answer, str) else answer.line())
    except Exception as e:  # a checker bug must not hide the run's other results
        print("CHECK\tchecker error: %s: %s" % (type(e).__name__, e))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
