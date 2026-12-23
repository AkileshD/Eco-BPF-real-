#!/usr/bin/env python3
"""Tests for victus_check.py on outputs shaped like the real commands'. Run by
`go test ./scripts` (skipped without python3), or directly: python3 victus_check_test.py"""
import contextlib
import io
import json
import os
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


def raw(event, intervals, cpus=4):
    """top -raw output: intervals = [(samples_per_cpu, idle_per_cpu, weight_per_sample, dropped)]"""
    out = "# event %s @ 99 Hz on %d CPUs, interval 1s\n" % (event, cpus)
    for s, i, w, d in intervals:
        out += "\n12:00:00  samples %d  idle %d  dropped %d  stack-errors 0  missing-stacks 0  keys 50\n" % (s * cpus, i * cpus, d)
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

    def test_top(self):
        def line(hot, warm):
            return json.dumps({"event": "cycles", "rows": [{"function": "main.hot", "self_pct": hot, "comm": "busyloop"},
                                                            {"function": "main.warm", "self_pct": warm, "comm": "busyloop"}]})
        top = self.f.put("top.json", "\n".join(line(70, 30) for _ in range(5)))
        perf = self.f.put("perf.txt", "# comment\n    69.86%  busyloop  busyloop  [.] main.hot\n    29.90%  busyloop  busyloop  [.] main.warm\n")
        system = self.f.put("sys.json", line(70, 30))
        self.assertResult(vc.cmd_top(top, perf, system), "PASS", "perf hot share 70.0%")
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
        def status(winner, j_a=2.0, j_b=0.5, energy=True, kind_b="efficient"):
            ph = [{"variant": {"name": "naive", "label": "Naive", "kind": "baseline"}, "requests": 900, "have_energy": energy,
                   "j_per_request": j_a, "ms_per_request": 3.6, "note": ""},
                  {"variant": {"name": "optimized", "label": "Optimized", "kind": kind_b}, "requests": 1500,
                   "have_energy": energy, "j_per_request": j_b, "ms_per_request": 0.1, "note": ""}]
            return self.f.put("s.json", json.dumps({"compare": {"running": False, "last": {
                "slot": "search", "phases": ph, "winner": winner, "saving_pct": 75}}}))
        self.assertResult(vc.cmd_race(status("Optimized"), "search", "-", "optimized"), "PASS", "winner Optimized by 75%")
        self.assertResult(vc.cmd_race(status("Naive"), "search", "-", "optimized"), "FAIL", "winner Naive")
        self.assertResult(vc.cmd_race(status("", energy=False), "search", "-", "optimized"), "FAIL", "has no energy")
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
        junk = self.f.put("j.json", json.dumps({"window": {"shown_j": 11.0}, "endpoints": eps + [
            {"endpoint": "web.(*Server).requireLogin.func1", "energy_j": 1.0}], "other_j": 1.0}))
        self.assertResult(vc.cmd_endpoints(junk, r, u), "FAIL", "middleware")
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

    def installed(self, **change):
        """A results folder for V18 as a good run leaves it, with some files changed."""
        files = {
            "install.txt": "service:  running\nexit 0\n", "uninstall.txt": "removed /usr/local/bin/ecobpf\nexit 0\n",
            "health.json": json.dumps({"status": "ok", "source": "package-0", "idle_watts": 3.7, "idle_source": "/etc/ecobpf/calibration.json", "event": "cycles"}),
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
            ({"after_txt": "/etc/ecobpf\n/root/x-ecobpf\n"}, "left behind: ['/etc/ecobpf']"),
            ({"gone_txt": "200\nactive\n"}, "still there"),
        ):
            self.assertResult(vc.cmd_install(self.installed(**change)), "FAIL", why)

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
        for change, want, why in (
            ({"naive_json": "{"}, "FAIL", "a recording is missing"),
            ({"compare_txt": "ecobpf compare: no such file\n"}, "FAIL", "printed no table"),
            ({"compare_txt": table.replace("100.00  10.00  total", "120.00  10.00  total")}, "FAIL", "the file says 100.00"),
            ({"compare_txt": table.replace("  -90.00   90.00 ", "  -80.00   80.00 ")}, "FAIL", "the rows add up to 10.00 more"),
            ({"compare_txt": table.replace("search.rankOptimized", "search.other")}, "FAIL", "rankOptimized new"),
            ({"svg": "<svg>"}, "FAIL", "no flamegraphs"),
            ({"race_json": "{}"}, "FAIL", "no finished race"),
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

    def test_main_never_raises(self):
        # A checker bug becomes a CHECK line, so the other tasks' results survive.
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(vc.main(["x", "calibrate"]), 0)
        self.assertTrue(out.getvalue().startswith("CHECK\tchecker error: TypeError"), out.getvalue())


if __name__ == "__main__":
    unittest.main()
