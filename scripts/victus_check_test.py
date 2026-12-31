#!/usr/bin/env python3
"""Tests for victus_check.py on outputs shaped like the real commands'. Run by
`go test ./scripts` (skipped without python3), or directly: python3 victus_check_test.py"""
import contextlib
import io
import gzip
import json
import os
import re
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import victus_check as vc  # noqa: E402


def doctor(*lines):
    return "".join("%-8s %-20s %s\n" % l for l in lines)


GOOD_DOCTOR = doctor(("OK", "platform", "linux/amd64"), ("OK", "kernel", "6.8.0-45-generic"),
                     ("OK", "rapl", "package-0 readable (/sys/class/powercap/intel-rapl:0), max range 262143328850 uJ"),
                     ("OK", "root", "running as root"), ("OK", "perf_event_paranoid", "4 (root bypasses it)"),
                     ("OK", "btf", "/sys/kernel/btf/vmlinux"), ("OK", "cpu vendor", "GenuineIntel"),
                     ("WARN", "pmu", "hybrid CPU (cpu_core + cpu_atom): ..."),
                     ("OK", "cycles", "the CPU cycles event opens on every online CPU"),
                     ("OK", "kallsyms", "kptr_restrict 1, kernel addresses visible"))


def power(*ws, start=0.0, step=1.0, source="package-0"):
    out = "# source %s, interval 1s, max 500 W\n" % source
    for i, w in enumerate(ws):
        t = start + i * step
        out += "12:00:%06.3f  %8.2f W\n" % (t, w)
    return out


# The warnings about samples without a stack, which every busy machine has a few of.
LOST = ("warn: 3 stacks were gone from the stack table when read; those samples count as [unknown] (shown once)\n"
        "warn: 14 stack-table collisions (stack_errors); those samples lost a stack (shown once)\n")


def raw(event, intervals, cpus=4, lost=0):
    """top -raw output: intervals = [(samples_per_cpu, idle_per_cpu, weight_per_sample, dropped)]"""
    out = "# event %s @ 99 Hz on %d CPUs, interval 1s\n" % (event, cpus)
    for s, i, w, d in intervals:
        out += "\n12:00:00  samples %d  idle %d  dropped %d  stack-errors %d  missing-stacks 1  keys 50\n" % (s * cpus, i * cpus, d, lost)
        out += "%5s %9s %7s %8s %16s\n" % ("cpu", "samples", "idle", "dropped", "weight")
        for c in range(cpus):
            out += "%5d %9d %7d %8d %16d\n" % (c, s, i, d, s * w)
        out += "top 2 stack id pairs by weight:\n%16d %5.1f%% %8d %8d %8d %6s %18s\n" % (1000, 50.0, 42, 1, -14, "u", "0x401000")
    return out


def energy_line(hot, warm, active=10.0, idle_w=5.0, ok=True, unattributed=0.0):
    rows = [{"function": "main.hot", "self_j": hot, "total_j": hot, "module": "/bin/busyloop", "comm": "busyloop"},
            {"function": "main.warm", "self_j": warm, "total_j": warm, "module": "/bin/busyloop", "comm": "busyloop"}]
    return json.dumps({"event": "cycles", "idle_watts": idle_w, "package_j": active + idle_w, "idle_j": idle_w,
                       "active_j": active, "unattributed_j": unattributed, "invariant_ok": ok, "rows": rows,
                       "processes": [{"pid": 1, "comm": "busyloop", "energy_j": hot + warm},
                                     {"pid": 2, "comm": "other", "energy_j": active - hot - warm - unattributed}]})


class Files:
    def __init__(self):
        self.dir = tempfile.mkdtemp()

    def put(self, name, text):
        p = os.path.join(self.dir, name)
        with open(p, "w") as f:
            f.write(text)
        return p


class CheckTest(unittest.TestCase):
    def setUp(self):
        self.f = Files()

    def result(self, verdict):
        return verdict.line().split("\t")[0]

    def assertResult(self, verdict, want, contains=""):
        line = verdict.line()
        self.assertEqual(line.split("\t")[0], want, line)
        self.assertIn(contains, line)

    def test_doctor(self):
        r = self.f.put("root.txt", GOOD_DOCTOR)
        u = self.f.put("user.txt", doctor(("WARN", "rapl", "package zone exists but energy_uj is not readable (run as root)")))
        self.assertResult(vc.cmd_doctor(r, u), "CHECK", "pmu: hybrid")  # hybrid is a caveat, not a failure
        bad = self.f.put("bad.txt", GOOD_DOCTOR.replace("OK       btf ", "MISSING  btf "))
        self.assertResult(vc.cmd_doctor(bad, u), "FAIL", "btf MISSING")
        self.assertResult(vc.cmd_doctor(self.f.put("empty.txt", ""), u), "FAIL", "no doctor output")

    def test_power(self):
        idle = self.f.put("idle.txt", power(*[6.1, 6.0, 6.2, 6.0, 6.1, 6.0, 6.3, 6.1, 6.0, 6.2]))
        load = self.f.put("load.txt", power(*[31.0] * 10))
        self.assertResult(vc.cmd_power(idle, load), "PASS", "idle median 6.10 W")
        flat = self.f.put("flat.txt", power(*[7.0] * 10))
        self.assertResult(vc.cmd_power(idle, flat), "FAIL", "not clearly above")
        warned = self.f.put("warn.txt", power(*[31.0] * 10) + "warn: reading skipped: x\n")
        self.assertResult(vc.cmd_power(idle, warned), "FAIL", "warn lines")

    def test_calibrate(self):
        idle = self.f.put("idle.txt", power(*[6.0] * 10))
        good = self.f.put("c.json", json.dumps({"watts": 5.8, "samples": 30, "rejected": 0}))
        self.assertResult(vc.cmd_calibrate(good, idle), "PASS", "5.80 W")
        far = self.f.put("far.json", json.dumps({"watts": 15.0, "samples": 30, "rejected": 0}))
        self.assertResult(vc.cmd_calibrate(far, idle), "FAIL", "far from")
        rej = self.f.put("rej.json", json.dumps({"watts": 6.0, "samples": 28, "rejected": 2}))
        self.assertResult(vc.cmd_calibrate(rej, idle), "FAIL", "rejected")

    def test_sampler(self):
        load = self.f.put("load.txt", raw("cycles", [(60, 0, 30000000, 0)] + [(99, 0, 30000000, 0)] * 4))
        idle = self.f.put("idle.txt", raw("cycles", [(3, 90, 1000000, 0)] * 3))
        clock = self.f.put("clock.txt", raw("cpu-clock", [(99, 0, 10101010, 0)] * 3))
        cyc = self.f.put("cyc.txt", raw("cycles", [(99, 0, 1, 0)]))
        self.assertResult(vc.cmd_sampler(load, idle, clock, cyc, "0"), "PASS", "4 CPUs, 99-99 samples/s")
        fallback = self.f.put("fb.txt", "warn: cpu cycles event unavailable\n" + raw("cpu-clock", [(99, 0, 10101010, 0)] * 5))
        self.assertResult(vc.cmd_sampler(fallback, idle, clock, cyc, "0"), "FAIL", "picked cpu-clock")
        dropped = self.f.put("dr.txt", raw("cycles", [(99, 0, 3, 5)] * 5))
        self.assertResult(vc.cmd_sampler(dropped, idle, clock, cyc, "1"), "FAIL", "dropped")
        slow = self.f.put("slow.txt", raw("cycles", [(99, 0, 3, 0)] * 2 + [(40, 0, 3, 0)] * 3))
        self.assertResult(vc.cmd_sampler(slow, idle, clock, cyc, "0"), "FAIL", "below ~99")
        few = self.f.put("few.txt", LOST + raw("cycles", [(99, 0, 3, 0)] * 5, lost=3))
        self.assertResult(vc.cmd_sampler(few, idle, clock, cyc, "0"), "PASS", "1.0% of the samples lost their stack (stack-errors 15, missing-stacks 5)")
        many = self.f.put("many.txt", LOST + raw("cycles", [(99, 0, 3, 0)] * 5, lost=39))
        self.assertResult(vc.cmd_sampler(many, idle, clock, cyc, "0"), "CHECK", "10.1% of the samples lost their stack")
        other = self.f.put("other.txt", LOST + "warn: the counters of some CPUs had stopped\n" + raw("cycles", [(99, 0, 3, 0)] * 5))
        self.assertResult(vc.cmd_sampler(other, idle, clock, cyc, "0"), "FAIL", "1 warn lines, e.g. warn: the counters")

    def test_top(self):
        def line(hot, warm):
            return json.dumps({"event": "cycles", "rows": [{"function": "main.hot", "self_pct": hot, "comm": "busyloop"},
                                                            {"function": "main.warm", "self_pct": warm, "comm": "busyloop"}]})
        top = self.f.put("top.json", "\n".join(line(70, 30) for _ in range(5)))
        perf = self.f.put("perf.txt", "# comment\n    69.86%  busyloop  busyloop  [.] main.hot\n    29.90%  busyloop  busyloop  [.] main.warm\n")
        system = self.f.put("sys.json", line(70, 30))
        self.assertResult(vc.cmd_top(top, perf, system), "PASS", "perf hot share 70.0%")
        # Two kinds of cores: three samples on the small ones, and all others on the large ones.
        both = ("# Samples: 3  of event 'cpu_atom/cycles/P'\n# Event count (approx.): 90000000\n#\n   100.00%  busyloop  [.] main.warm\n"
                "# Samples: 495  of event 'cpu_core/cycles/P'\n# Event count (approx.): 21000000000\n#\n"
                "    70.01%  busyloop  [.] main.hot\n    29.90%  busyloop  [.] main.warm\n")
        self.assertResult(vc.cmd_top(top, self.f.put("both.txt", both), system), "PASS", "perf hot share 69.8%")
        self.assertResult(vc.cmd_top(top, self.f.put("none.txt", ""), system), "CHECK", "no perf numbers")
        skew = self.f.put("skew.json", "\n".join(line(50, 50) for _ in range(5)))
        self.assertResult(vc.cmd_top(skew, perf, system), "FAIL", "not ~70%")

    def test_energy(self):
        good = self.f.put("e.json", "\n".join(energy_line(7.0, 3.0) for _ in range(5)))
        err = self.f.put("err.txt", "")
        self.assertResult(vc.cmd_energy(good, err), "PASS", "hot share of self J 70.0%")
        broken = self.f.put("b.json", "\n".join([energy_line(7.0, 3.0)] * 4 + [energy_line(7.0, 3.0, ok=False)]))
        self.assertResult(vc.cmd_energy(broken, err), "FAIL", "invariant_ok false in intervals [4]")
        noidle = self.f.put("n.json", "\n".join(energy_line(7.0, 3.0, idle_w=0) for _ in range(5)))
        self.assertResult(vc.cmd_energy(noidle, err), "FAIL", "no calibration")

    def test_serve(self):
        def run(log="", hot=7.0, unattributed=0.0):
            rows = [{"function": "main.hot", "self_j": hot, "comm": "busyloop"}, {"function": "main.warm", "self_j": 10 - hot, "comm": "busyloop"}]
            files = {
                "health.json": {"status": "ok", "event": "cycles", "idle_source": "/home/v/.config/ecobpf/calibration.json"},
                "functions-busyloop.json": {"window": {"intervals": 10}, "functions": rows},
                "flame-busyloop.json": {"stacks": [{"frames": ["main.main", "main.hot"]}]},
                "functions-all.json": {"window": {"intervals": 10, "invariant_ok": True, "active_j": 10.0, "package_j": 60.0,
                                                  "unattributed_j": unattributed}, "functions": rows}}
            for name, data in files.items():
                self.f.put("v8-" + name, json.dumps(data))
            self.f.put("v8-serve.txt", log)
            return vc.cmd_serve(self.f.dir)
        self.assertResult(run(), "PASS", "hot share 70.0%")
        self.assertResult(run(LOST), "PASS", "10 intervals")
        self.assertResult(run(LOST + "warn: energy read failed\n"), "FAIL", "1 warn lines in serve output, e.g. warn: energy")
        self.assertResult(run(hot=5.0), "FAIL", "busyloop hot share 0.5")
        self.assertResult(run(unattributed=1.0), "FAIL", "window sum 11.0000 J vs active 10.0 J")

    def test_frames(self):
        rows = [{"function": f, "self_j": 1.0, "total_j": 2.0, "module": "/home/v/ecobpf/bin/oncampus"} for f in (
            "github.com/AkileshD/Eco-BPF-real-/demo/app/report.buildRowByRow",
            "github.com/AkileshD/Eco-BPF-real-/demo/app/search.rankNaive",
            "golang.org/x/crypto/bcrypt.bcrypt", "modernc.org/sqlite/lib._sqlite3VdbeExec")]
        good = self.f.put("f.json", json.dumps({"rows": rows}))
        self.assertResult(vc.cmd_frames(good), "PASS", "top total")
        unk = self.f.put("u.json", json.dumps({"rows": rows + [{"function": "[unknown] oncampus+0x1234", "self_j": 1.0,
                                                                   "module": "-"}]}))
        self.assertResult(vc.cmd_frames(unk), "FAIL", "symbolizer bug")

    def test_race(self):
        def status(winner, j_a=2.0, j_b=0.5, energy=True, kind_b="efficient", saving=75, at_most=False):
            ph = [{"variant": {"name": "naive", "label": "Naive", "kind": "baseline"}, "requests": 900, "have_energy": energy,
                   "j_per_request": j_a, "ms_per_request": 3.6, "note": ""},
                  {"variant": {"name": "optimized", "label": "Optimized", "kind": kind_b}, "requests": 1500,
                   "have_energy": energy, "j_per_request": j_b, "at_most": at_most, "ms_per_request": 0.1, "note": ""}]
            return self.f.put("s.json", json.dumps({"compare": {"running": False, "last": {
                "slot": "search", "phases": ph, "winner": winner, "saving_pct": saving}}}))
        self.assertResult(vc.cmd_race(status("Optimized"), "search", "-", "optimized"), "PASS", "winner Optimized by 75%")
        self.assertResult(vc.cmd_race(status("Optimized", saving=99.716), "search", "-", "optimized"), "PASS", "winner Optimized by 99.7%")
        self.assertResult(vc.cmd_race(status("Naive"), "search", "-", "optimized"), "FAIL", "winner Naive")
        self.assertResult(vc.cmd_race(status("Naive", saving=5), "search", "-", "optimized"), "CHECK", "too close to say")
        self.assertResult(vc.cmd_race(status("", energy=False), "search", "-", "optimized"), "FAIL", "has no energy")
        self.assertResult(vc.cmd_race(status("Optimized", at_most=True), "search", "-", "optimized"), "PASS", "optimized 1500 req, under 0.5 J/req")
        self.assertResult(vc.cmd_race(status("", at_most=True), "search", "-", "optimized"), "CHECK", "too few samples")
        self.assertResult(vc.cmd_race(status("Naive", kind_b="redundant"), "search", "redundant", "-"), "PASS", "winner Naive")
        self.assertResult(vc.cmd_race(status("Optimized"), "report", "-", "batched"), "FAIL", "no finished race for report")

    def test_loadgen(self):
        ok = self.f.put("l.txt", "    20s  40.0 req/s  800 requests  0 errors\n\n812 requests in 20.0s (40.6 req/s), 0 errors\n")
        self.assertResult(vc.cmd_loadgen(ok), "PASS", "812 requests")
        bad = self.f.put("b.txt", "812 requests in 20.0s (40.6 req/s), 3 errors\n")
        self.assertResult(vc.cmd_loadgen(bad), "FAIL", "errors: 3")

    def test_config(self):
        d = self.f.put("d.txt", GOOD_DOCTOR)
        p = self.f.put("p.txt", power(6, 6))
        cfg = self.f.put("c.txt", power(6, 6, 6, 6, step=0.5))
        flag = self.f.put("f.txt", power(6, 6, 6))
        self.assertResult(vc.cmd_config(d, p, cfg, flag), "PASS", "config interval 0.50 s")
        self.assertResult(vc.cmd_config(d, p, flag, flag), "FAIL", "want 0.5 s")
        psys = self.f.put("ps.txt", power(6, 6, source="psys"))
        self.assertResult(vc.cmd_config(d, psys, cfg, flag), "FAIL", "doctor rapl")

    def test_endpoints(self):
        r = self.f.put("r.txt", GOOD_DOCTOR)
        u = self.f.put("u.txt", "")
        eps = [{"endpoint": "web.(*Server).search", "energy_j": 3.0, "pct": 30},
               {"endpoint": "web.(*Server).collegeReport", "energy_j": 4.0, "pct": 40},
               {"endpoint": "web.(*Server).login", "energy_j": 2.0, "pct": 20}]
        good = self.f.put("e.json", json.dumps({"window": {"shown_j": 10.0}, "endpoints": eps, "other_j": 1.0, "note": "n"}))
        self.assertResult(vc.cmd_endpoints(good, r, u), "PASS", "other 10.0%")
        def closure(joules):
            return self.f.put("j.json", json.dumps({"window": {"shown_j": 10 + joules}, "endpoints": eps + [
                {"endpoint": "web.(*Server).requireLogin.func1", "energy_j": joules, "pct": 100 * joules / (10 + joules)}], "other_j": 1.0}))
        self.assertResult(vc.cmd_endpoints(closure(1.0), r, u), "FAIL", "middleware")
        self.assertResult(vc.cmd_endpoints(closure(0.1), r, u), "PASS", "requireLogin.func1 1.0%")
        off = self.f.put("o.json", json.dumps({"window": {"shown_j": 20.0}, "endpoints": eps, "other_j": 1.0}))
        self.assertResult(vc.cmd_endpoints(off, r, u), "FAIL", "!= shown")
        nocyc = self.f.put("nc.txt", GOOD_DOCTOR.replace("OK       cycles", "WARN     cycles"))
        self.assertResult(vc.cmd_endpoints(good, nocyc, u), "FAIL", "doctor cycles")

    def caddy(self, **change):
        """A results folder for V17 as a good run leaves it, with some files changed."""
        eps = [{"endpoint": n, "energy_j": j, "pct": 10 * j} for n, j in
               (("file_server", 4.0), ("templates", 2.0), ("reverse_proxy", 1.5), ("static_response", 0.5), ("static_response", 0.5))]
        files = {
            "endpoints": {"window": {"shown_j": 10.0}, "endpoints": eps, "other_j": 1.5},
            "functions": {"functions": [{"function": "runtime.memmove", "self_j": 9.8}, {"function": "[unknown] libc.so.6+0x1", "self_j": 0.2}]},
            "flame": {"stacks": [{"frames": ["runtime.goexit", "main.x"], "energy_j": 9.5}, {"frames": ["[unknown]"], "energy_j": 0.5}]},
            "endpoints-oncampus": {"endpoints": [{"endpoint": "web.(*Server).search"}]},
            "intervals": {"intervals": [{"seq": 1, "invariant_ok": True}]},
        }
        files.update(change)
        for name, data in files.items():
            self.f.put("v17-%s.json" % name, json.dumps(data))
        self.f.put("v17-caddy-version.txt", "v2.11.9 h1:abc=\n")
        return self.f.dir

    def test_caddy(self):
        self.assertResult(vc.cmd_caddy(self.caddy()), "PASS", "v2.11.9; rows: file_server 40.0%")
        self.assertResult(vc.cmd_caddy(self.caddy()), "PASS", "98.0% of the energy on named functions")
        one_row = {"window": {"shown_j": 10.0}, "endpoints": [{"endpoint": "caddyhttp.(*Server).ServeHTTP", "energy_j": 8.5}], "other_j": 1.5}
        self.assertResult(vc.cmd_caddy(self.caddy(endpoints=one_row)), "FAIL", "no row for file_server")
        self.assertResult(vc.cmd_caddy(self.caddy(endpoints={"endpoints": []})), "FAIL", "no energy for Caddy")
        shifted = {"stacks": [{"frames": ["runtime.gcWriteBarrier7", "main.x"], "energy_j": 10.0}]}
        self.assertResult(vc.cmd_caddy(self.caddy(flame=shifted)), "FAIL", "names are shifted")
        unnamed = {"functions": [{"function": "[unknown] caddy+0x1", "self_j": 3.0}]}
        self.assertResult(vc.cmd_caddy(self.caddy(functions=unnamed)), "FAIL", "only 70.0%")
        self.assertResult(vc.cmd_caddy(self.caddy(intervals={"intervals": [{"seq": 7, "invariant_ok": False}]})), "FAIL", "[7]")

    def requested(self, **change):
        """A results folder for V32 as a good run leaves it, with some files changed."""
        page = lambda m, h, p, j: {"method": m, "host": h, "path": p, "energy_j": j, "pct": 10 * j, "requests": 5}
        server = lambda comm, pid, *pages: {"comm": comm, "pid": pid, "energy_j": 10.0, "more_j": 0, "rest_j": 1.0, "pages": list(pages)}
        site = lambda pid, *hosts: {"pid": pid, "energy_j": 10.0, "more_j": 0, "rest_j": 1.0, "pages": [{"host": h, "energy_j": j} for h, j in hosts]}
        files = {
            "requests": {"servers": [server("oncampus", 1, page("GET", "a", "/search", 7.0), page("GET", "a", "/", 2.0)),
                                     server("caddy", 2, page("GET", "b", "/timetable/{id}", 6.0), page("GET", "a", "/search", 3.0))]},
            "sites": {"servers": [site(1, ("a", 9.0)), site(2, ("docs.localhost:8081", 6.0), ("shop.localhost:8081", 2.0), ("127.0.0.1:8081", 1.0))]},
            "count": {"servers": [{"pages": [{"path": "/one/{id}/a", "requests": 500}, {"path": "/two/{id}/b", "requests": 500}]}]},
            "endpoints": {"endpoints": [{"handler": "github.com/x/web.(*Server).search", "energy_j": 6.8, "samples": 400},
                                        {"handler": "github.com/x/web.(*Server).noticeBoard", "energy_j": 0.1, "samples": 6}]},
        }
        files.update(change)
        for name, data in files.items():
            self.f.put("v32-%s.json" % name, json.dumps(data))
        self.f.put("v32-caddy-version.txt", "v2.11.9 h1:abc=\n")
        self.f.put("v32-http2.txt", "2\n2\n")
        self.f.put("v32-cost.txt", "plain 40000 ns per request\n-requests 42000 ns per request\nplain 41000 ns\n-requests 43000 ns\nplain 90000 ns\n-requests 91000 ns\n")
        return self.f.dir

    def test_requests(self):
        good = vc.cmd_requests(self.requested())
        self.assertResult(good, "PASS", "caddy: GET b/timetable/{id} 60.0%, GET a/search 30.0%; for no page 10.0%")
        self.assertResult(good, "PASS", "Caddy's sites: docs.localhost:8081 60.0%, shop.localhost:8081 20.0%, 127.0.0.1:8081 10.0%")
        self.assertResult(good, "PASS", "page : handler GET /search 1.03")
        mixed = json.loads(vc.read(self.f.dir + "/v32-sites.json").replace("shop.localhost", "docs.localhost"))
        self.assertResult(vc.cmd_requests(self.requested(sites=mixed)), "FAIL", "no energy for Caddy's site shop.localhost:8081")
        self.assertResult(good, "PASS", "a probe costs about 2.0 µs per request (Caddy: 41.0 µs without, 43.0 µs with)")
        self.assertResult(vc.cmd_requests(self.requested(requests={"servers": []})), "FAIL", "a server is missing")
        self.assertResult(vc.cmd_requests(self.requested(sites={"servers": []})), "FAIL", "oncampus: the sites add up to 0.0000 J")
        self.assertResult(vc.cmd_requests(self.requested(count={"servers": [{"pages": [{"path": "/one/{id}/a", "requests": 499}]}]})), "FAIL", "499 requests for /one/{id}/a")
        other = {"endpoints": [{"handler": "github.com/x/web.(*Server).search", "energy_j": 3.0, "samples": 400}]}
        self.assertResult(vc.cmd_requests(self.requested(endpoints=other)), "FAIL", "2.33 times")
        bad = json.loads(vc.read(self.f.dir + "/v32-requests.json").replace("/timetable/{id}", "/timetable/101"))
        self.assertResult(vc.cmd_requests(self.requested(requests=bad)), "FAIL", "numbers are left in")

    def xrayed(self, **change):
        """A results folder for V35 as a good run leaves it, with some files changed."""
        work = lambda kind, name, j, by="": {"kind": kind, "name": name, "started_by": by, "energy_j": j}
        phase = lambda samples, own, beside, *others: {"energy_j": own + beside, "samples": samples, "work": [work("request", "", own)] + list(others),
                                                       "steps": [{"request_j": own, "beside_j": 0}, {"request_j": 0, "beside_j": beside}]}
        page = lambda before, after, *others: {"pages": [{"requests": 1000, "before": before, "after": after,
                                                          "meanwhile": {"energy_j": sum(w["energy_j"] for w in others), "samples": 100, "work": others, "steps": []}}]}
        guess = lambda j: work("function", "github.com/x/search.prefetchGuess", j, "github.com/x/search.rankPrefetch")
        gc = work("other", "Go's garbage collector", 0.5)
        asked = lambda j: {"servers": [{"pages": [{"method": "GET", "path": "/", "energy_j": 9, "requests": 9}, {"method": "GET", "path": "/search", "energy_j": j, "requests": 1000}]}]}
        files = {
            "prefetch": page(phase(600, 2.0, 1.0, guess(1.0)), phase(900, 0.1, 5.5, guess(5.0), gc)), "prefetch-requests": asked(2.1),
            "optimized": page(phase(500, 2.5, 0.0), phase(70, 0.1, 0.5, gc)), "optimized-requests": asked(2.6),
        }
        files.update(change)
        for name, data in files.items():
            self.f.put("v35-%s.json" % name, json.dumps(data))
        self.f.put("v35-cost.txt", "-requests 60000 ns per request\n-xray 63000 ns per request\n")
        return self.f.dir, page, phase, guess, gc

    def test_xray(self):
        out, page, phase, guess, gc = self.xrayed()
        good = vc.cmd_xray(out)
        self.assertResult(good, "PASS", "prefetch: 1000 searches, 1500 samples, each 3.00 mJ before its answer and 5.60 mJ after it; 58.1% of all is late work of On Campus's own; its guesses are 70%")
        self.assertResult(good, "PASS", "optimized: 1000 searches, 570 samples, each 2.50 mJ before its answer and 0.60 mJ after it; 0.0% of all")
        self.assertResult(good, "PASS", "the second probe costs about 3.0 µs per request (On Campus: 60.0 µs with -requests, 63.0 µs with -xray)")
        change = lambda **files: vc.cmd_xray(self.xrayed(**files)[0])
        self.assertResult(change(prefetch={"error": "start it with -xray"}), "FAIL", "prefetch: no search has an X-ray")
        self.assertResult(change(optimized=page(phase(500, 2.5, 0.0), phase(70, 0.1, 0.6, gc))), "FAIL", "after the answer: the steps add up to 0.700000 J and the work to 0.600000 J")
        self.assertResult(change(prefetch=page(phase(600, 2.0, 6.0, guess(6.0)), phase(900, 0.1, 0.5, gc))), "FAIL", "prefetchGuess is not in what ran after the answer")
        self.assertResult(change(prefetch=page(phase(600, 2.1, 6.0, guess(6.0)), phase(900, 0.0, 0.1, guess(0.1)))), "CHECK", "check: Prefetch: only 1.2% of a search's energy is late work")
        self.assertResult(change(prefetch=page(phase(600, 2.1, 0.0), phase(900, 0.0, 0.1, guess(0.1)))), "FAIL", "only 4.5% of a search's energy is search.prefetchGuess")
        self.assertResult(change(optimized=page(phase(500, 2.5, 0.0), phase(70, 0.1, 0.5, guess(0.5)))), "FAIL", "Optimized: 16.1% of a search's energy is its own late work, want none: search.prefetchGuess")
        self.assertResult(change(prefetch=page(phase(600, 2.0, 1.0, guess(1.0)), phase(900, 0.1, 0.9, guess(0.4), gc), guess(1.0))), "PASS",
                          "each 3.00 mJ before its answer and 1.00 mJ after it; 8.0% of all is late work of On Campus's own; 1.00 mJ of it can be before the answer or after it; its guesses are 48%")
        self.assertResult(change(**{"prefetch-requests": {"servers": []}}), "FAIL", "but /requests has 0.000000 J and 0")
        self.assertResult(change(), "PASS")

    def test_ended(self):
        def run(short=300, nameless=0.0, warnings="", count=20, ok=True):
            ivs = [{"invariant_ok": ok, "rows": [{"function": "sha256_process", "self_j": 6.0}, {"function": "[unknown] sha256sum+0x1", "self_j": 4.0 + nameless}],
                    "processes": [{"pid": 1000 + p, "comm": "sha256sum", "energy_j": 9.0 / (short / count)} for p in range(i, short, count)] +
                                 [{"pid": 7, "comm": "ecobpf", "energy_j": 1.0}, {"pid": 8, "comm": "?", "energy_j": nameless}]} for i in range(count)]
            self.f.put("v36-energy.json", "\n".join(json.dumps(iv) for iv in ivs))
            self.f.put("v36-warnings.txt", warnings)
            return vc.cmd_ended(self.f.dir)
        self.assertResult(run(), "PASS", "300 programs called sha256sum used 90.0% of the energy; 60.0% is in functions with a name; the agent itself used 10.0%")
        self.assertResult(run(nameless=5.0), "FAIL", "33.3% of the energy is of programs without a name")
        self.assertResult(run(short=100), "CHECK", "only 100 short programs")
        self.assertResult(run(count=5), "FAIL", "only 5 intervals")
        self.assertResult(run(ok=False), "FAIL", "the sums differ")
        self.assertResult(run(warnings="warn: 12 reports about programs that started or ended were lost, so some may have no names (shown once)\n"), "FAIL", "12 reports about programs")

    def test_slept(self):
        def run(after=99, seconds=24, gap="", said="warn: interval skipped: rapl: implausible energy reading: the computer slept for 10s\n", joules=20.0, ok=True):
            self.f.put("v37-top.txt", raw("cycles", [(99, 0, 3, 0)] * (seconds - 6)) + gap + raw("cycles", [(after, 0, 3, 0)] * 6))
            ivs = [{"interval_ms": 1000, "package_j": 20.0, "invariant_ok": ok}] * 20 + [{"interval_ms": 1000, "package_j": joules, "invariant_ok": ok}]
            self.f.put("v37-energy.txt", said + "\n".join(json.dumps(iv) for iv in ivs))
            self.f.put("v37-sleep.txt", "[s2idle] deep\nrtcwake: no alarm\n")
            return vc.cmd_slept(self.f.dir)
        self.assertResult(run(), "PASS", "slept for 10s; 4 CPUs, their counters went on by themselves; 20.0 W in the middle, 20.0 W at most")
        self.assertResult(run(gap="warn: the counters of some CPUs had stopped, because the computer slept\n"), "PASS", "had stopped and were opened again")
        self.assertResult(run(after=0), "FAIL", "hardly any samples after the sleep: [0, 1, 2, 3]")
        self.assertResult(run(said=""), "CHECK", "did it sleep at all? [s2idle] deep rtcwake: no alarm")
        self.assertResult(run(joules=90.0), "FAIL", "the energy of the sleep")
        self.assertResult(run(seconds=12), "FAIL", "only 12 intervals")
        self.assertResult(run(ok=False), "FAIL", "the sums differ")

    def test_limits(self):
        def run(watts=10.8, mhz=1400, heat=58, limit="45.00", enabled=1, throttled=3, highest=4400000, no_turbo=0, busy=99.6, seconds=75, early=11):
            head = "Busy%\tBzy_MHz\tPkgTmp\tPkgWatt\n0.50\t900\t45\t3.70\n"
            self.f.put("v38-turbostat.txt", head + "99.50\t2900\t60\t%.2f\n" % early * 6 + "%.2f\t%d\t%d\t%.2f\n" % (busy, mhz, heat, watts) * (seconds - 7))
            for name, times in (("before", 3), ("load", throttled)):
                self.f.put("v38-%s.txt" % name, "== clock speeds and power limits\n" + "".join(
                    "cpu%d: 1400000 400000 %d 4400000 intel_pstate powersave balance_power\n" % (c, highest) for c in range(2)) +
                    "no_turbo: %d\nmax_perf_pct: 100\n" % no_turbo +
                    "power limit intel-rapl-mmio:0 (package-0) long_term: %s W over 27.98 s, rated 45.00 W, enabled %d\n" % (limit, enabled) +
                    "power limit intel-rapl:0 (package-0) long_term: 45.00 W over 27.98 s, rated - W, enabled 1\n"
                    "throttled (core): 0 times, 0 ms\nthrottled (package): %d times, 12 ms\ntemperature x86_pkg_temp: 58 °C\n" % times)
            return vc.cmd_limits(self.f.dir)
        self.assertResult(run(limit="11.00"), "CHECK", "likely cause: the power limit long_term of intel-rapl-mmio:0 is 11.0 W")
        self.assertResult(run(), "CHECK", "stays far below the 4400 MHz that the CPU can do, and no limit that Linux shows says why")
        self.assertResult(run(early=35), "CHECK", "10.8 W and 1400 MHz at 58 °C after a minute, 35.0 W and 2900 MHz in the first seconds; the CPU is rated for 45 W")
        self.assertResult(run(early=60, watts=33, mhz=3300), "CHECK", "the watts fall under load, and no limit that Linux shows says why")
        self.assertResult(run(limit="11.00", enabled=0), "CHECK", "no limit that Linux shows")
        self.assertResult(run(throttled=20, heat=97), "CHECK", "it was too hot and slowed down 17 times (package)")
        self.assertResult(run(highest=1400000, no_turbo=1), "CHECK", "the settings hold the clock down: no_turbo is 1, scaling_max_freq is 1400 MHz")
        self.assertResult(run(watts=33, mhz=3300), "PASS", "nothing holds it down")
        self.assertResult(run(watts=44.8, mhz=3300), "CHECK", "the power limit long_term of intel-rapl:0 is 45.0 W")
        self.assertResult(run(busy=40), "FAIL", "the CPUs were only 40% busy")
        self.assertResult(run(seconds=20), "FAIL", "turbostat has no numbers")

    def test_demo(self):
        def run(*lines):
            self.f.put("v39-demo.txt", "\n".join(lines) + "\n")
            return vc.cmd_demo(self.f.dir)
        once = ["  PASS  install                2.9 s  works, event cycles on 12 CPUs", "  PASS  the slow function     11.0 s  search.rankNaive uses 60% of its program and 41% of all",
                "  PASS  race                  95.2 s  Optimized wins", "  PASS  fix it, live          33.1 s  the processor used 9.1 W and uses 6.0 W"]
        good = ["Time 1"] + once + ["Time 2"] + once + ["PASS: the demo ran twice in a row"]
        self.assertResult(run(*good), "PASS", "search.rankNaive uses 60% of its program and 41% of all; Optimized wins; the processor used 9.1 W and uses 6.0 W")
        self.assertResult(run(*good[:5], "Time 2", once[0], "  FAIL  the slow function     11.0 s  another function", "FAIL: 1 steps went wrong"), "FAIL", "the slow function 11.0 s another function")
        self.assertResult(run("demo.py: the idle watts are not known yet"), "FAIL", "the idle watts are not known yet")

    def test_todo(self):
        def run(missing=(), kernel_part_is_older=True, **runs):
            for name, rows in runs.items():
                os.makedirs(os.path.join(self.f.dir, name.replace("_", "-")), exist_ok=True)
                self.f.put(name.replace("_", "-") + "/summary.md", rows)
            real = vc.there, vc.git
            vc.there = lambda need, done: need not in missing
            vc.git = lambda *argv: "abc" if argv[0] == "log" or kernel_part_is_older else None
            try:
                with contextlib.redirect_stderr(io.StringIO()) as said:
                    return vc.cmd_todo(self.f.dir), said.getvalue()
            finally:
                vc.there, vc.git = real
        every = [t[0] for t in vc.TASKS]
        tasks, said = run()
        self.assertEqual(tasks.split(), every)
        self.assertIn("V37  not run yet", said)
        self.assertNotIn("Something is missing", said)
        done = "".join("| %s | %s | text |\n" % (t, r) for t, r in (("V1", "PASS"), ("V4", "PASS"), ("V22", "CHECK"), ("V31", "FAIL")))
        tasks, said = run(missing=("caddy", "redis-server", "postgres"), r20270101T100000Z_aaaaaaa=done,
                          r20270102T100000Z_bbbbbbb="NOT EVIDENCE\n| V2 | PASS | mock |\n", r20270103T100000Z_ccccccc="| V31 | PASS | later |\n")
        self.assertEqual(tasks.split(), [t for t in every if t not in ("V1", "V4", "V22", "V17", "V32", "V39", "V23", "V31")])
        for want in ("V17  needs caddy", "V23  needs redis-server, postgres", "look at them once: V22 (", "By hand"):
            self.assertIn(want, said)
        tasks, said = run(kernel_part_is_older=False)
        self.assertIn("V4", tasks.split())
        self.assertIn("V4   the kernel part has changed since", said)
        rows = "".join("| %s | PASS | text |\n" % t for t in every)
        self.assertEqual(run(r20270104T100000Z_ddddddd=rows)[0], "")
        self.assertEqual(run(r20270105T100000Z_eeeeeee="| V3 | FAIL | text |\n")[0], "V2 V3")
        self.assertTrue(vc.there("sh", {}) and not vc.there("no-such-program", {}) and not vc.there("bin/no-such-file", {}))
        done = {"V3": ("PASS", ""), "V5": ("CHECK", ""), "V6": ("FAIL", "")}
        self.assertTrue(vc.there("V3 V5 first", done) and not vc.there("V3 V6 first", done) and not vc.there("V3 V9 first", done))

    def paper(self, runs=2, hot=70, event="cycles", watts=20.0, redundant=0.4, ok=True, other=2.0, stress=990, agent=1.0, at_most=False, warmer=0, without=()):
        """A results folder for V16 as a good run leaves it, or with something odd in it."""
        with tempfile.TemporaryDirectory() as d:
            def put(name, text):
                if not any(w in name for w in without):
                    os.makedirs(os.path.dirname(os.path.join(d, name)), exist_ok=True)
                    with open(os.path.join(d, name), "w", encoding="utf-8") as f:
                        f.write(text)
            put("v16-p0-platform.txt", "CPU(s):                 12\nModel name:             12th Gen Intel(R) Core(TM) i5-12450H\nThread(s) per core:     2\nCore(s) per socket:     8\nkernel 6.8.0-45-generic\ngovernor powersave\n")
            put("v16-p0-doctor.txt", GOOD_DOCTOR)
            put("v16-p0-calibration.json", json.dumps({"version": 1, "watts": 3.6, "samples": 30, "source": "package-0"}))
            for i in range(1, runs + 1):
                line = json.loads(energy_line(hot / 10 + i / 100, 10 - hot / 10 - i / 100))
                put("v16-p1-%d.json" % i, json.dumps(dict(line, event=event)) + "\n")
                put("v16-p1-%d-perf-report.txt" % i, "    70.10%  busyloop  busyloop  [.] main.hot\n    29.90%  busyloop  busyloop  [.] main.warm\n")
                put("v16-p5-endpoints.jsonl", "\n".join([json.dumps({"window": {"shown_j": 10.0}, "endpoints": [
                    {"endpoint": "web.(*Server).search", "energy_j": 5.0}, {"endpoint": "web.(*Server).login", "energy_j": 3.0}], "other_j": other})] * runs))
            for cpus in ("half", "all"):
                iv = {"interval_ms": 1000, "package_j": watts, "active_j": 15.0, "invariant_ok": ok, "invariant_err_uj": 3e-9}
                put("v16-p2-%s.json" % cpus, "\n".join([json.dumps(iv)] * 60))
                put("v16-p2-%s-err.txt" % cpus, "")
                put("v16-p2-%s-turbostat.txt" % cpus, "Busy%\tBzy_MHz\tPkgTmp\tPkgWatt\n" + "50.1\t3400\t71\t20.10\n" * 60)
            def race(swapped, slot, a, b, kind, j_a, j_b):
                phase = lambda name, k, j, ms: {"variant": {"name": name, "kind": k}, "have_energy": True, "j_per_request": j, "ms_per_request": ms, "at_most": at_most and k == "efficient"}
                phases = [phase(a, "baseline", j_a, 4.0), phase(b, kind, j_b, 5.0)]
                for p in phases[:1] if swapped else phases[1:]:  # the one that runs second
                    p["j_per_request"] *= 1 + warmer
                return json.dumps({"compare": {"last": {"slot": slot, "phases": phases[::-1] if swapped else phases}}})
            put("v16-p3-races.jsonl", "\n".join(race(i % 2, *pair) for i in range(runs) for pair in (
                ("login", "standard", "everycore", "redundant", 0.2, redundant), ("search", "naive", "optimized", "efficient", 0.3, 0.003))))
            for hz in (0, 49, 99, 199, 499):
                for i in range(1, runs + 1):
                    put("v16-p4/stress-%d-%d.txt" % (hz, i), "stress-ng: info:  [7] cpu    30000   30.00   359.00   0.10   %.2f   83.5\n" % (stress if hz else 1000))
                    put("v16-p4/web-%d-%d.txt" % (hz, i), "9900 requests in 30.0s (%.1f req/s), 0 errors\n" % (328 if hz else 330))
                    if hz:
                        cpu = int(hz / 99 * agent * 1e7)  # ns in each second
                        put("v16-p4/cpu-%d-%d.txt" % (hz, i), "".join("%d %d\n" % (cpu * 30 * n, 30 * n * 10**9) for n in range(3)))
            return vc.cmd_paper(d), vc.cmd_paper_table(d)

    def test_paper(self):
        verdict, table = self.paper()
        for want in ("P1 main.hot 70.1%, perf 70.1%", "P2 with all CPUs busy: 20.0 W, turbostat 20.1 W", "an energy-redundant version won 0 of 2 races",
                     "at 99 Hz: stress-ng 99.0%, On Campus 99.4%, the agent 1.0% of one CPU", "the sums hold in 2 windows"):
            self.assertResult(verdict, "PASS", want)
        for want in ("12th Gen Intel(R) Core(TM) i5-12450H", "governor powersave; idle 3.6 W", "main.hot 70.15 ± 0.07 %   main.warm 29.85 ± 0.07 %   off by 0.15 points",
                     "half CPUs busy: 60 intervals, 0 left out, largest relative error of the sums 2.0e-16, package 20.00 ± 0.00 W", "-0.10 W (-0.5%) away; Busy% 50, Bzy_MHz 3400, PkgTmp 71",
                     "standard    / everycore   200.00 ± 0.00 / 400.00 ± 0.00 mJ   4.000 ± 0.000 / 5.000 ± 0.000 ms   50.0 ± 0.0 %   (2 races)", "need 50 to 50% less than the energy-redundant ones, which change the time per request by +25 to +25%",
                     "search 50% > login 30%", "499 Hz   stress-ng 99.0 ± 0.0 %   On Campus 99.4 ± 0.0 %   agent 5.04 ± 0.00 % and 5.04 ± 0.00 %"):
            self.assertIn(want, table)
        # A broken run fails. A number that does not fit the paper is a finding.
        for change, result, why in (
            ({"event": "cpu-clock"}, "FAIL", "P1: event is not cycles"), ({"hot": 50}, "CHECK", "far from 70%"),
            ({"without": ("perf-report",)}, "FAIL", "perf did not see main.hot"), ({"without": ("turbostat",)}, "FAIL", "turbostat has no numbers"),
            ({"ok": False}, "FAIL", "the sums are off in 60 intervals"), ({"watts": 25.0}, "CHECK", "differ by 24.4%"),
            ({"redundant": 0.1}, "CHECK", "energy-redundant versions won 2 races"), ({"other": 1.0}, "FAIL", "P5: endpoints and the rest"),
            ({"stress": 900}, "CHECK", "more than 3% of the work is lost"), ({"without": ("stress-99-2",)}, "FAIL", "P4: some runs have no numbers"),
            ({"without": ("cpu-99-1",)}, "FAIL", "CPU time is not known at 99 Hz in round 1"), ({"without": ("calibration",)}, "FAIL", "no idle watts"),
        ):
            self.assertResult(self.paper(**change)[0], result, why)
        verdict, table = self.paper(warmer=0.1)
        self.assertResult(verdict, "PASS")
        self.assertIn("Running second instead of first changed what a version needs by +10% (the middle one of 4 versions)", table)
        verdict, table = self.paper(at_most=True)
        self.assertResult(verdict, "PASS", "won 0 of 2 races")
        self.assertIn("naive       / optimized   300.00 ± 0.00 / 0.00 ± 0.00 mJ   4.000 ± 0.000 / 5.000 ± 0.000 ms   100.0 ± 0.0 %   (2 races, 2 times too cheap to be seen)", table)
        verdict, table = self.paper(without=("p2", "p3", "p5", "v16-p4"))
        self.assertResult(verdict, "PASS", "P1 main.hot")
        self.assertIn("P4 has not run here", table)

    def installed(self, **change):
        """A results folder for V18 as a good run leaves it, with some files changed."""
        files = {
            "install.txt": "service:  running\nexit 0\n", "uninstall.txt": "removed /usr/local/bin/ecobpf\nexit 0\n",
            "health.json": json.dumps({"status": "ok", "source": "package-0", "idle_watts": 3.7, "idle_source": "/etc/ecobpf/calibration.json", "event": "cycles",
                                       "history": {"limit_bytes": 524288000, "used_bytes": 0, "last_error": ""}}),
            "functions.json": json.dumps({"functions": [{"function": "main.hot", "self_pct": 69.6}]}),
            "state.txt": "enabled\nactive\n", "dashboard.txt": "200\n", "crash.txt": "812 990 active\n",
            "listen.txt": 'LISTEN 0 4096 127.0.0.1:7070 0.0.0.0:* users:(("ecobpf",pid=812,fd=9))\n',
            "before.txt": "/root/x-ecobpf\n", "after.txt": "/root/x-ecobpf\n", "gone.txt": "000\ninactive\n",
        }
        files.update({k.replace("_", "."): x for k, x in change.items()})
        for name, data in files.items():
            self.f.put("v18-" + name, data)
        return self.f.dir

    def test_install(self):
        self.assertResult(vc.cmd_install(self.installed()), "PASS", "main.hot 70% of busyloop")
        for change, why in (
            ({"install_txt": "ecobpf install: no RAPL\nexit 1\n"}, "install failed: ecobpf install: no RAPL"),
            ({"state_txt": "disabled\nactive\n"}, "want enabled and active"),
            ({"listen_txt": "LISTEN 0 4096 *:7070 *:*\n"}, "loopback only"),
            ({"functions_json": json.dumps({"functions": [{"function": "[unknown] busyloop+0x1"}]})}, "want main.hot"),
            ({"crash_txt": "812 0 failed\n"}, "want a new pid"),
            ({"health_json": json.dumps({"status": "ok", "source": "mock", "history": None})}, "saves no history: None"),
            ({"after_txt": "/etc/ecobpf\n/root/x-ecobpf\n"}, "left behind: ['/etc/ecobpf']"),
            ({"gone_txt": "200\nactive\n"}, "still there"),
        ):
            self.assertResult(vc.cmd_install(self.installed(**change)), "FAIL", why)

    def lab(self, **change):
        lap = lambda j, ms: {"requests": 800, "errors": 0, "seconds": 20, "energy_j": 800 * j, "j_per_request": j, "ms_mean": ms}
        files = {"v24-exits.txt": "good 0\nendless 1\nnetwork 1\n", "v24-left.txt": "", "v24-good.txt": "# building\n",
                 "v24-good.json": json.dumps({"changed": ["x.go"], "same_answers": True, "differs": "", "original": lap(0.05, 25.1),
                                              "patched": lap(0.004, 1.2), "source": "package-0"}),
                 "v24-endless.txt": "ecobpf-lab: the patched copy: it gave no answer for /search?q=quiz within 10s\n",
                 "v24-network.txt": "ecobpf-lab: the patched copy: it tried to open a network connection\n"}
        files.update(change)
        for name, text in files.items():
            self.f.put(name, text)
        return vc.cmd_lab(self.f.dir)

    def test_lab(self):
        self.assertResult(self.lab(), "PASS", "good.patch: 50.0 > 4.0 mJ and 25.1 > 1.2 ms per request; endless.patch stopped; network.patch stopped")
        good = json.loads(vc.read(self.f.dir + "/v24-good.json"))
        for change, why in (
            ({"v24-exits.txt": "good 1\nendless 1\nnetwork 1\n", "v24-good.txt": "it does not build"}, "good.patch: exit 1: it does not build"),
            ({"v24-good.json": json.dumps(dict(good, same_answers=False, differs="/reports"))}, "answers /reports differently"),
            ({"v24-good.json": json.dumps(dict(good, patched=good["original"]))}, "good.patch saves nothing"),
            ({"v24-exits.txt": "good 0\nendless 0\nnetwork 1\n"}, "endless.patch was not stopped as planned: exit 0"),
            ({"v24-network.txt": "something else"}, "network.patch was not stopped as planned: exit 1: something else"),
            ({"v24-left.txt": "/tmp/ecobpf-lab-1\n"}, "left behind: ['/tmp/ecobpf-lab-1', '']"),
        ):
            self.setUp()
            self.assertResult(self.lab(**change), "FAIL", why)

    def test_blame(self):
        def answer(wasteful, joules=0.02, function="auth.(*Sessions).Get", said=vc.PLANTED, first=0):
            """Ten commits, one of which costs more in a function. They all have the same length of history."""
            subjects = ["start", "docs"] + ["change %d" % i for i in range(9)]
            subjects[6] = vc.PLANTED
            listed = [{"commit": "c%d" % i, "subject": s, "version": "v%d" % max(i, 1)} for i, s in enumerate(subjects)]
            row = lambda f, b, a: {"program": "app", "function": "github.com/a/b/" + f, "before": b, "after": a}
            diffs = {}
            for i in range(2, 11):
                b, a = (joules if subjects[i - 1] == wasteful else 0), (joules if subjects[i] == wasteful else 0)
                rows = [row("web.serve", 0.05, 0.0501), row(function, 0, a)] if a else [row("web.serve", 0.05, 0.0499)]
                diffs["v%d v%d" % (i - 1, i)] = [{"before": 0.05, "after": sum(r["after"] for r in rows), "rows": rows}] * 5
            with gzip.open(self.f.dir + "/v29-blame.json.gz", "wt") as f:
                json.dump({"agent": {"source": "package-0"}, "commits": listed[first:], "diffs": diffs}, f)
            self.f.put("v29-blame.txt", "1 of 10 commits uses more energy:\n  c6 %s\n" % said)
            return vc.cmd_blame(self.f.dir)
        self.assertResult(answer(vc.PLANTED), "PASS", "50.00 > 70.10 mJ per request (+40%), +20.00 mJ of it in auth.(*Sessions).Get; the other 8: -0% to -0%")
        self.assertResult(answer(vc.PLANTED, function="auth.sessionKey"), "PASS", "in auth.sessionKey")  # not inlined
        self.assertResult(answer(vc.PLANTED, first=4), "CHECK", "only 6 commits")
        self.assertResult(answer("change 8"), "FAIL", "it blames ['change 8'], and only")
        self.assertResult(answer("nobody"), "FAIL", "it blames nobody, and only")
        self.assertResult(answer(vc.PLANTED, function="web.render"), "FAIL", "the biggest change is in web.render")
        self.assertResult(answer(vc.PLANTED, said="another one"), "FAIL", "does not name the commit")
        self.setUp()
        self.f.put("v29-progress.txt", "blame.py: no agent answers")
        self.assertResult(vc.cmd_blame(self.f.dir), "FAIL", "no log: blame.py: no agent answers")

    def test_services(self):
        row = lambda name, kind, j: {"service": name, "service_kind": kind, "energy_j": j, "pct": 100 * j / 20}
        rows = [row("ecobpf-v25.service", "systemd", 9), row("ecobpf-v25-box", "container", 8), row("cron.service", "systemd", 3)]
        window = {"shown_j": 20, "active_j": 21, "unattributed_j": 1}
        hot = [{"function": "main.hot", "self_j": 7}, {"function": "main.warm", "self_j": 3}]
        def answer(rows, functions=hot, idle=2.5):
            self.f.put("v25-services.json", json.dumps({"window": window, "services": rows}))
            self.f.put("v25-box.json", json.dumps({"functions": functions}))
            self.f.put("v25-health.json", json.dumps({"source": "package-0", "idle_watts": idle, "idle_source": "/etc/ecobpf/calibration.json"}))
            return vc.cmd_services(self.f.dir, "v25")
        self.assertResult(answer(rows), "PASS", "ecobpf-v25-box: 8.00 J (40.0%)")
        self.assertResult(answer(rows[:1] + rows[2:]), "FAIL", "no container called ecobpf-v25-box")
        self.assertResult(answer(rows[:2]), "FAIL", "add up to 17.000000 J, active energy is 21")
        self.assertResult(answer([]), "FAIL", "no services")
        self.assertResult(answer(rows[:2] + [row("[unknown]", "", 3)]), "CHECK", "15.0% of the energy is in no service")
        self.assertResult(answer(rows, []), "FAIL", "main.hot has no share")
        self.assertResult(answer(rows, idle=0), "FAIL", "found no calibration")

    def test_metrics(self):
        def page(name, seen, web, other, active=None, node="n1"):
            rows = [("package_joules", "", 10 * seen), ("active_joules", "", active or 8 * seen), ("unattributed_joules", "", 0)]
            for t in ("service_joules", "program_joules", "function_self_joules", "endpoint_joules"):
                rows += [(t, ',service="web",service_kind="container"' if t == "service_joules" else ',x="a\\"}b"', web), (t, ',service="[other]"', other)]
            self.f.put(name, "# TYPE x counter\n" + "".join('ecobpf_%s_total{node="%s",source="mock"%s} %r\n' % (m, node, labels, v) for m, labels, v in rows))
        ivs = [{"seq": i + 1, "source": "mock", "interval_ms": 1000, "package_j": 10, "active_j": 8, "processes": [
            {"service": "web", "service_kind": "container", "energy_j": 6}, {"service": "/", "service_kind": "cgroup", "energy_j": 2}]} for i in range(8)]
        self.f.put("v26-intervals.json", json.dumps({"node": "n1", "intervals": ivs}))
        page("v26-before.txt", 3, 12, 12)  # its first interval went to [other]
        page("v26-after.txt", 7, 36, 20)
        self.assertResult(vc.cmd_metrics(self.f.dir), "PASS", "11 rows from mock; web 6.00 W")
        page("v26-after.txt", 7, 35, 21)
        self.assertResult(vc.cmd_metrics(self.f.dir), "FAIL", "web: 23.000000 J, the API says 24")
        page("v26-after.txt", 7, 36, 19)
        self.assertResult(vc.cmd_metrics(self.f.dir), "FAIL", "add up to 55")
        page("v26-after.txt", 7, 36, 20, node="n2")
        self.assertResult(vc.cmd_metrics(self.f.dir), "FAIL", "rows are marked")
        page("v26-after.txt", 7.5, 36, 24)
        self.assertResult(vc.cmd_metrics(self.f.dir), "FAIL", "fits no interval")
        self.f.put("v26-after.txt", "")
        self.assertResult(vc.cmd_metrics(self.f.dir), "FAIL", "no metrics")

    def test_dashboard(self):
        def answer(energy=8, name="x/demo/app/web.(*Server).search", took="0.010", pages="#now\nbusy\npages_test.js: 105 pages ok", code="200", lane=0.7):
            step = {"name": name, "kind": "request", "energy_j": 5, "steps": []}
            self.f.put("v30-1.json", json.dumps({"window": {"shown_j": 10, "seconds": 10}, "programs": [{"comm": "oncampus", "energy_j": energy, "steps": [step]}, {"comm": "bash", "energy_j": 2, "steps": []}]}))
            self.f.put("v30-answers.txt", "".join("%s %s 20000 q%d?window=10s\n" % (code, took, i) for i in range(6)))
            self.f.put("v30-pages.txt", pages + "\n")
            self.f.put("v30-lanes.json", json.dumps({"times": ["a", "b"], "slots": {"search": [0, lane]}}))
            return vc.cmd_dashboard(self.f.dir)
        self.assertResult(answer(), "CHECK", "look at it in a browser")
        self.assertResult(answer(), "CHECK", "web.(*Server).search 0.50 W")
        self.assertResult(answer(pages="no node"), "CHECK", "browser")
        self.assertResult(answer(took="1.2"), "CHECK", "/q0?window=10s took 1.20 s")
        self.assertResult(answer(energy=7), "FAIL", "add up to 9.0000 J")
        self.assertResult(answer(energy=4), "FAIL", "it has only 4.0000 J")
        self.assertResult(answer(name="web.(*Server).login"), "FAIL", "no search requests")
        self.assertResult(answer(pages="AssertionError: #now has NaN"), "FAIL", "has NaN")
        self.assertResult(answer(lane=0), "FAIL", "no watts for the search")
        self.assertResult(answer(code="404"), "FAIL", "an answer is missing")

    def test_chance(self):
        def looks(off=0.0, every=2, parts=6, table="   +1.20  0.90    3.00   4.20  web.render\n   -0.10  0.80   10.00   9.90  41 other functions\n   +1.10  1.00   13.00  14.10  total\n"):
            for i in range(30):
                fs = [{"comm": "busyloop", "function": "main.part%d" % n, "self_j": n + (off if i % every == 0 else 0), "self_margin_j": 0.1} for n in range(1, parts + 1)]
                self.f.put("v31-%02d.json" % i, json.dumps({"window": {"samples": 900, "active_j": 101, "unattributed_j": 1}, "functions": fs}))
            self.f.put("v31-compare.txt", "all of it\n\n   CHANGE     ±  BEFORE  AFTER  mJ per request, ESTIMATED\n" + table)
            return vc.cmd_chance(self.f.dir)
        self.assertResult(looks(), "PASS", "part6 6.0% ± 0.1%, 0 outside")
        self.assertResult(looks(), "PASS", "0 of 180 values outside their ±")
        self.assertResult(looks(), "PASS", "1 of 42 functions differ by more than their ±")
        self.assertResult(looks(off=0.12, every=15), "PASS", "12 of 180 values outside")
        self.assertResult(looks(off=0.5), "FAIL", "180 of 180 values are outside")
        self.assertResult(looks(parts=5), "FAIL", "main.part6 is in 0 of 30 looks")
        self.assertResult(looks(table=""), "FAIL", "no comparison")
        self.f.put("v31-07.json", json.dumps({"window": {"samples": 900, "active_j": 0, "unattributed_j": 0}, "functions": []}))
        self.assertResult(vc.cmd_chance(self.f.dir), "FAIL", "is the idle baseline too high")
        self.f.put("v31-07.json", "{}")
        self.assertResult(vc.cmd_chance(self.f.dir), "FAIL", "without samples")

    def test_names(self):
        def answers(redis, postgres):
            for comm, rows in (("redis-server", redis), ("postgres", postgres)):
                fs = [{"function": f, "module": m, "self_j": j} for f, m, j in rows]
                self.f.put("v23-%s.json" % comm, json.dumps({"functions": fs, "window": {"shown_j": sum(r[2] for r in rows)}}))
            self.f.put("v23-versions.txt", "Redis server v=7.0.15 sha=00000000:0\npostgres (PostgreSQL) 16.11 (Ubuntu 16.11-0ubuntu0.24.04.1)\n")
            self.f.put("v23-intervals.json", json.dumps({"intervals": [{"seq": 1, "invariant_ok": True}]}))
            return vc.cmd_names(self.f.dir)
        redis = [("[kernel]", "[kernel]", 50), ("dictFind", "/usr/bin/redis-check-rdb", 48), ("[unknown] [vdso]+0x9", "[vdso]", 2)]
        postgres = [("heap_getnext", "/usr/lib/postgresql/16/bin/postgres", 97), ("[unknown] libc.so.6+0x1", "/usr/lib/libc.so.6", 3)]
        self.assertResult(answers(redis, postgres), "PASS", "redis-server: 2.0% on unnamed code ([vdso] 2.0%), most on dictFind 48.0%")
        self.assertResult(answers(redis, postgres), "PASS", "Redis 7.0.15, Postgres 16.11")
        self.assertResult(answers(redis, [("[unknown] postgres+0x1", "/usr/lib/postgresql/16/bin/postgres", 6), ("x", "", 94)]), "CHECK", "sudo scripts/debugfiles.sh /usr/lib/postgresql/16/bin/postgres")
        self.assertResult(answers([], postgres), "FAIL", "no energy for redis-server")

    def recorded(self, **change):
        """V19's folder: Naive used 80 J in 20 s at 40 requests/s = 100 mJ each, Optimized 8 J = 10 mJ."""
        def run(rank, rank_j, render_j):
            stacks = [{"comm": "oncampus", "frames": ["runtime.goexit", "x/web.(*Server).search", rank, "strings.ToLower"], "energy_j": rank_j},
                      {"comm": "oncampus", "frames": ["runtime.goexit", "x/web.(*Server).render"], "energy_j": render_j},
                      {"comm": "loadgen", "frames": ["main.main"], "energy_j": 50}]
            window = {"from": "2026-12-23T10:00:00.123456789Z", "to": "2026-12-23T10:00:20.123456789Z"}
            return json.dumps({"version": 1, "flame": {"window": window, "stacks": stacks}})

        def phase(name, j):
            return {"variant": {"name": name}, "have_energy": True, "j_per_request": j}
        files = {
            "naive_json": run("x/search.rankNaive", 72, 8), "optimized_json": run("x/search.rankOptimized", 1.6, 6.4),
            "compare_txt": "oncampus: 100.00 mJ per request before, 10.00 mJ per request after. That is 90% less.\n\n"
                           "  CHANGE  BEFORE  AFTER  mJ per request, ESTIMATED\n"
                           "  -90.00   90.00      -  search.rankNaive, called by web.(*Server).search\n"
                           "   +2.00       -   2.00  search.rankOptimized, called by web.(*Server).search\n"
                           "   -2.00   10.00   8.00  web.(*Server).render\n"
                           "  -90.00  100.00  10.00  total\n\nA function's energy includes ...\n",
            "svg": "<svg><title>x/search.rankNaive</title></svg>\n",
            "race_json": json.dumps({"compare": {"last": {"slot": "search", "phases": [phase("naive", 0.085), phase("optimized", 0.0021)]}}}),
        }
        files.update(change)
        for name, text in files.items():
            self.f.put("v19.svg" if name == "svg" else "v19-" + name.replace("_", "."), text)
        return self.f.dir

    def test_compare(self):
        self.assertResult(vc.cmd_compare(self.recorded()), "PASS", "naive 90 mJ here, 85 in the race")
        table = vc.read(os.path.join(self.f.dir, "v19-compare.txt"))
        slower = {"race_json": vc.read(os.path.join(self.f.dir, "v19-race.json")).replace("0.0021", "0.0045")}
        counted = vc.read(os.path.join(self.f.dir, "v19-optimized.json")).replace('"energy_j": 1.6', '"energy_j": 1.6, "samples": %d, "variance_j2": %g')
        for change, want, why in (
            ({"naive_json": "{"}, "FAIL", "a recording is missing"),
            ({"compare_txt": "ecobpf compare: no such file\n"}, "FAIL", "printed no table"),
            ({"compare_txt": table.replace("100.00  10.00  total", "120.00  10.00  total")}, "FAIL", "the file says 100.00"),
            ({"compare_txt": table.replace("  -90.00   90.00 ", "  -80.00   80.00 ")}, "FAIL", "the rows add up to 10.00 more"),
            ({"compare_txt": table.replace("search.rankOptimized, called by web.(*Server).search", "1 other function")}, "PASS", "naive 90 mJ here"),
            ({"compare_txt": table.replace("search.rankNaive", "search.other")}, "FAIL", "that rankNaive is gone"),
            ({"optimized_json": vc.read(os.path.join(self.f.dir, "v19-optimized.json")).replace("rankOptimized", "other")}, "FAIL", "no rankOptimized in the second"),
            ({"compare_txt": re.sub(r"(?m)^( *[+-]?\d+\.\d\d) ", r"\1  2.50 ", table)}, "PASS", "naive 90 mJ here"),  # as it is with a ±
            ({"svg": "<svg>"}, "FAIL", "no flamegraphs"),
            ({"race_json": "{}"}, "FAIL", "no finished race"),
            (dict(slower, optimized_json=counted % (2, 1.28)), "PASS", "optimized 2 mJ here, 4.5 in the race"),  # two samples: that is chance
            (dict(slower, optimized_json=counted % (200, 0.0128)), "CHECK", "optimized differs from the race"),
            ({"race_json": json.dumps({"compare": {"last": {"phases": [
                {"variant": {"name": "naive"}, "have_energy": True, "j_per_request": 0.2},
                {"variant": {"name": "optimized"}, "have_energy": True, "j_per_request": 0.002}]}}})}, "CHECK", "naive differs from the race"),
        ):
            self.assertResult(vc.cmd_compare(self.recorded(**change)), want, why)

    def ghosts(self, normal=(), wasteful=None, **change):
        """V20's folder. Each program: 100 J, 10 J of Go's own, and candidates (function, started by, J)."""
        if wasteful is None:
            wasteful = [(h, by, 8) for h, by in vc.HELPERS.items()]
        for mode, rows in (("normal", normal), ("wasteful", wasteful)):
            own = sum(r[2] for r in rows)
            outside = [{"kind": "its own background work", "energy_j": own}, {"kind": "Go's garbage collector", "energy_j": 10}]
            program = {"comm": "oncampus", "energy_j": 100, "requests_j": 90 - own, "outside": outside, "candidates": [
                {"function": "x/" + f, "started_by": "x/" + by, "energy_j": j, "status": "estimate; candidate, not proven"} for f, by, j in rows]}
            program.update(change)
            self.f.put("v20-%s.json" % mode, json.dumps({"programs": [program]}))
            self.f.put("v20-%s-endpoints.json" % mode, json.dumps({"window": {"shown_j": 200}, "other_j": 2 * (10 + own)}))
        return self.f.dir

    def test_ghosts(self):
        self.assertResult(vc.cmd_ghosts(self.ghosts()), "PASS", "wasteful: 50% outside requests, 40.0% its own background work")
        helpers = [(h, by, 8) for h, by in vc.HELPERS.items()]
        for change, why in (
            (dict(wasteful=helpers[1:]), "auth.checkOnCore, started by auth.checkEveryCore, is not listed"),
            (dict(wasteful=helpers + [("runtime.gcBgMarkWorker", "", 5)]), "Go's own work is listed: runtime.gcBgMarkWorker"),
            (dict(normal=[("web.refresh", "", 3)]), "the normal versions have 3.0% background work: web.refresh"),
            (dict(requests_j=10), "the parts add up to"),
            (dict(comm="other"), "no answer for On Campus"),
        ):
            self.assertResult(vc.cmd_ghosts(self.ghosts(**change)), "FAIL", why)
        self.ghosts()
        self.f.put("v20-normal-endpoints.json", json.dumps({"window": {"shown_j": 100}, "other_j": 50}))
        self.assertResult(vc.cmd_ghosts(self.f.dir), "FAIL", "/endpoints says something else")

    def whatif(self, rate="1000 10 3100 24", race=((20, 14, 14, 20), (18, 15, 15.2, 18.2)), source="package-0", **change):
        """V21's and V22's folder: search Naive > Optimized, and login every core > standard.
        10 s, 150 requests/s, 2e9 cycles a second in Naive and 1e7 in Optimized; the login's
        two functions use 3e9 together, the standard one 2e9."""
        window = {"from": "2026-12-23T10:00:00.5Z", "to": "2026-12-23T10:00:10.5Z"}
        slots = [{"name": "search", "variants": [{"name": "naive", "func": "x/rankNaive", "helpers": []}, {"name": "optimized", "func": "x/rankOptimized", "helpers": []}]},
                 {"name": "login", "variants": [{"name": "standard", "func": "x/check", "helpers": []}, {"name": "everycore", "func": "x/checkEveryCore", "helpers": ["x/checkOnCore"]}]}]
        weights = {"search-naive-optimized-naive": {"x/rankNaive": 2e10, "x/other": 9e9}, "search-naive-optimized-optimized": {"x/rankOptimized": 1e8},
                   "login-everycore-standard-everycore": {"x/checkEveryCore": 2e10, "x/checkOnCore": 1e10}, "login-everycore-standard-standard": {"x/check": 2e10}}
        joules = {"x/rankNaive": 60, "x/checkEveryCore": 40, "x/checkOnCore": 20}

        def answer(function, percent):
            one = {"function": function, "percent": percent}
            return json.dumps(dict({"note": "prediction, not a result", "seconds": 10.0, "saved_j": joules[function] * percent / 100},
                                   **one if function == "x/rankNaive" else {"functions": [one]}))  # as before 2026-12-30, and as now
        files = {"v21-status.json": json.dumps({"slots": slots}), "v22-health.json": json.dumps({"source": source}),
                 "whatif-served.txt": "".join("%s %s\n" % (name, rate) for name in ["v21-" + w for w in weights] +
                                              ["v22-%s-%d" % (p, i) for p in ("search-naive-optimized", "login-everycore-standard") for i in range(1, 5)]),
                 "v21-search-naive-optimized-whatif.json": answer("x/rankNaive", 99.5) + "\n",
                 "v21-login-everycore-standard-whatif.json": answer("x/checkEveryCore", 33.333) + "\n" + answer("x/checkOnCore", 33.333) + "\n"}
        for name, w in weights.items():
            files["v21-%s-functions.json" % name] = json.dumps({"window": window, "functions": [{"function": f, "total_weight": n} for f, n in w.items()]})
            stacks = [{"comm": "oncampus", "frames": ["go", f, "leaf"], "energy_j": joules.get(f, 1)} for f in w] + [{"comm": "loadgen", "frames": list(w), "energy_j": 5}]
            files["v21-%s.json" % name] = json.dumps({"flame": {"window": window, "stacks": stacks}})
        for p, watts in zip(("search-naive-optimized", "login-everycore-standard"), race):
            for i, w in enumerate(watts):
                files["v22-%s-%d.json" % (p, i + 1)] = json.dumps({"window": dict(window, package_j=10 * w)})
        files.update(change)
        for name, text in files.items():
            self.f.put(name, text)
        return self.f.dir

    def test_whatif(self):
        out = self.whatif()
        self.assertEqual(vc.cmd_cheaper(out, "search-naive-optimized"), "x/rankNaive 99.500")
        self.assertEqual(vc.cmd_cheaper(out, "login-everycore-standard"), "x/checkEveryCore 33.333\nx/checkOnCore 33.333")
        self.assertResult(vc.cmd_predicted(out), "PASS", "search naive > optimized: 99.5% cheaper, 5.97 W less")
        self.assertIn("| login everycore > standard | `checkEveryCore`, `checkOnCore` | 33.3% | 2.00 W |", vc.cmd_predictions(out))
        self.assertResult(vc.cmd_whatif(out, out), "CHECK", "the worst one is off: login everycore > standard, by -1.00 W")
        table = vc.cmd_whatif_table(out, out).splitlines()
        self.assertIn("| login everycore > standard | 33.3% | 2.00 W | 3.00 W | 0.20 W | -1.00 W (-33%) |", table)
        self.assertIn("| search naive > optimized | 99.5% | 5.97 W | 6.00 W | 0.00 W | -0.03 W (-0%) |", table)
        for predicted, saved, spread, want in ((2, 1.9, 0.2, "+0.10 W, within that"), (2, 0.1, 0.2, "+1.90 W; the race shows no clear saving"),
                                               (17.12, 0.000001, 0, "+17.12 W; the race shows no clear saving"), (2, -4, 0.2, "+6.00 W (+150%)")):
            self.assertEqual(vc.race_error(predicted, saved, spread), want)

    def test_whatif_finds_what_is_wrong(self):
        wrong = json.dumps({"note": "a result", "function": "x/rankNaive", "percent": 50, "seconds": 10, "saved_j": 31}) + "\n"
        for change, check, result, why in (
            ({"v21-search-naive-optimized-whatif.json": wrong}, "predicted", "FAIL", "whatif says 31.000 J for x/rankNaive, the stacks say 30.000"),
            ({"v21-search-naive-optimized-whatif.json": wrong}, "predicted", "FAIL", "not called a prediction"),
            ({"v21-search-naive-optimized-whatif.json": ""}, "predicted", "FAIL", "search naive > optimized: no recording or no prediction"),
            ({"v22-search-naive-optimized-3.json": ""}, "race", "FAIL", "search naive > optimized: a race run is missing"),
            ({"v22-report-rowbyrow-batched-1.json": "{}"}, "race", "FAIL", "report-rowbyrow-batched: raced, but V21 has no prediction"),
            ({"source": "mock"}, "race", "CHECK", "mock watts are the same at any load"),
        ):
            self.setUp()
            out = self.whatif(**change)
            self.assertResult(vc.cmd_predicted(out) if check == "predicted" else vc.cmd_whatif(out, out), result, why)
        self.setUp()
        out = self.whatif()  # one version could not keep up
        served = vc.read(out + "/whatif-served.txt").replace("v22-search-naive-optimized-1 1000 10 3100 24", "v22-search-naive-optimized-1 1000 10 2000 24")
        self.f.put("whatif-served.txt", served)
        self.assertResult(vc.cmd_whatif(out, out), "FAIL", "not the same load (lower the rate with PAIRS)")

    def test_whatif_without_a_saving(self):
        """The other version uses more: nothing to predict, and that is an answer too."""
        out = self.whatif()
        weights = json.loads(vc.read(out + "/v21-search-naive-optimized-optimized-functions.json"))
        weights["functions"][0]["total_weight"] = 3e10
        self.f.put("v21-search-naive-optimized-optimized-functions.json", json.dumps(weights))
        self.f.put("v21-search-naive-optimized-whatif.json", "")
        self.assertEqual(vc.cmd_cheaper(out, "search-naive-optimized"), "")
        self.assertResult(vc.cmd_predicted(out), "PASS", "search naive > optimized: 0.0% cheaper, 0.00 W less")

    def test_span_reads_short_fractions(self):
        for a, b, want in (("2026-12-23T10:00:00Z", "2026-12-23T10:00:01.5Z", 1.5), ("2026-12-23T10:00:00.123456789Z", "2026-12-23T10:00:00.223456789+00:00", 0.1)):
            self.assertAlmostEqual(vc.span({"from": a, "to": b}), want)

    def test_main_never_raises(self):
        # A checker bug becomes a CHECK line, so the other tasks' results survive.
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(vc.main(["x", "calibrate"]), 0)
        self.assertTrue(out.getvalue().startswith("CHECK\tchecker error: TypeError"), out.getvalue())


if __name__ == "__main__":
    unittest.main()
