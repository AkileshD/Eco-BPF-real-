#!/usr/bin/env python3
"""Tests of demo.py's judgement and of how it starts and stops programs: go test ./scripts runs them."""
import json
import os
import signal
import sys
import tempfile
import time
import unittest
from unittest import mock

import demo

APP = "github.com/AkileshD/Eco-BPF-real-/demo/app/"


def flow(package, **functions):
    """What /flow says if On Campus's requests use so many joules in these functions, and Caddy uses 5."""
    steps = [{"name": APP + "web.(*Server)." + page.split("_")[0], "kind": "request", "energy_j": j,
              "steps": [{"name": APP + page.replace("_", "."), "kind": "function", "energy_j": j}]} for page, j in functions.items()]
    steps.append({"name": "Outside requests", "kind": "outside", "energy_j": 90, "steps": [{"name": "runtime.gcBgMarkWorker", "kind": "function", "energy_j": 90}]})
    return {"window": {"package_j": package, "covered_s": 10, "shown_j": 100 + sum(functions.values())},
            "programs": [{"comm": "oncampus", "energy_j": 95 + sum(functions.values()), "steps": steps}, {"comm": "caddy", "energy_j": 5, "steps": []}]}


def race(winner="Optimized", at_most=False, note="", saving=96.6):
    return {"winner": winner, "saving_pct": saving, "note": note, "phases": [
        {"variant": {"label": "Naive"}, "j_per_request": 0.0961, "at_most": False, "note": ""},
        {"variant": {"label": "Optimized"}, "j_per_request": 0.0033, "at_most": at_most, "note": ""}]}


class Judge(unittest.TestCase):
    def test_headline(self):
        name, joules, program, everything = demo.headline(flow(200, search_rankNaive=40, auth_checkPassword=8))
        self.assertEqual((name, joules, program, everything), (APP + "search.rankNaive", 40, 143, 148))

    def test_headline_without_programs(self):
        for f in flow(200), dict(flow(200), programs=[]):
            with self.assertRaises(demo.Wrong):
                demo.headline(f)

    def test_race(self):
        self.assertEqual(demo.race_result(race(), "Optimized"), "Optimized wins with 97% less energy per request: Naive 96.1 mJ, Optimized 3.3 mJ")
        self.assertIn("Optimized at most 3.3 mJ", demo.race_result(race(at_most=True), "Optimized"))
        self.assertIn(" 99.6% less ", demo.race_result(race(saving=99.62), "Optimized"))
        with self.assertRaisesRegex(demo.Wrong, "the runs overlap"):
            demo.race_result(race(winner="", note="the runs overlap"), "Optimized")

    def test_fixed(self):
        slow, fast = flow(200, search_rankNaive=40, auth_checkPassword=8), flow(160, search_rankOptimized=1, auth_checkPassword=8)
        self.assertEqual(demo.fixed(slow, fast), "the processor used 20.0 W and uses 16.0 W, and the first page names auth.checkPassword")
        with self.assertRaisesRegex(demo.Wrong, "still the biggest"):
            demo.fixed(slow, flow(160, search_rankNaive=20))
        fast["window"]["package_j"] = 210
        with self.assertRaisesRegex(demo.Wrong, "saves nothing"):
            demo.fixed(slow, fast)


class Install(unittest.TestCase):
    def test_the_idle_watts_of_the_last_calibration(self):
        with tempfile.TemporaryDirectory() as folder, mock.patch.dict(os.environ, XDG_CONFIG_HOME=folder), mock.patch.object(demo, "MOCK", None):
            with self.assertRaisesRegex(demo.Wrong, "calibrate"):
                demo.install_command()
            os.mkdir(folder + "/ecobpf")
            with open(folder + "/ecobpf/calibration.json", "w") as f:
                json.dump({"version": 1, "watts": 3.6172}, f)
            self.assertEqual(demo.install_command(), ["bin/ecobpf", "install", "-requests", "-idle-watts", "3.62"])

    def test_made_up_watts(self):
        with mock.patch.object(demo, "MOCK", "25"):
            self.assertEqual(demo.install_command()[3:], ["-mock-watts", "25", "-idle-watts", "5"])


class Programs(unittest.TestCase):
    def test_one_that_ends_is_noticed_and_nothing_is_left(self):
        server = demo.Server()
        try:
            server.start("steady", sys.executable, "-c", "import time; print('ready', flush=True); time.sleep(60)")
            server.check()
            server.start("short", sys.executable, "-c", "print('no database'); raise SystemExit(1)")
            with self.assertRaisesRegex(demo.Wrong, "short has ended: no database"):
                for _ in range(200):
                    server.check()
                    time.sleep(0.05)
        finally:
            start, handlers = time.monotonic(), [(s, signal.getsignal(s)) for s in (signal.SIGINT, signal.SIGTERM)]
            server.stop()
            for s, handler in handlers:
                signal.signal(s, handler)
        self.assertLess(time.monotonic() - start, 5)
        self.assertFalse(os.path.exists(server.folder))
        self.assertIsNotNone(server.children[0][1].poll())


if __name__ == "__main__":
    unittest.main()
