#!/usr/bin/env python3
"""Tests of prcheck.py, on made-up runs and a made-up repository: go test ./scripts runs them."""
import contextlib
import io
import os
import subprocess
import tempfile
import unittest
from unittest import mock

import blame
import prcheck
from blame_test import STEADY, rounds


class Verdict(unittest.TestCase):
    def test_more(self):
        ms = lambda values: [v / 1000 for v in values]
        text, fine = prcheck.verdict(rounds(**{"auth.(*Sessions).Get": (ms(STEADY), ms([15] * 5)), "web.serve": (ms(STEADY), ms(STEADY))}))
        self.assertFalse(fine)
        self.assertIn("needs **more** processor time with this change: 25.00 ms per request, before 20.00 ms (+25%).", text)
        self.assertIn("| +5.00 | `auth.(*Sessions).Get` |\n", text)
        self.assertIn("Before: 19.60 to 20.40 ms, with the change: 24.80 to 25.20 ms.", text)
        self.assertIn("not joules", text)

    def test_fine(self):
        for after, said in ((STEADY[::-1], "about the same"), ([5] * 5, "less"), ([12, 12, 12, 12, 10.1], "about the same")):
            text, fine = prcheck.verdict(rounds(f=(STEADY, after)))
            self.assertTrue(fine)
            self.assertIn("needs %s processor time" % said, text)


class Time(unittest.TestCase):
    def test_a_sample_is_a_piece_of_time(self):
        run = {"agent": {"event": "cpu-clock"}, "flame": {"window": {"shown_j": 7}, "stacks": [{"samples": 99, "energy_j": 5}, {"samples": 198, "energy_j": 2}]}}
        prcheck.to_time(run, 99)
        self.assertEqual([s["energy_j"] for s in run["flame"]["stacks"]], [1, 2])
        self.assertEqual(run["flame"]["window"]["shown_j"], 3)
        with self.assertRaisesRegex(blame.Stop, "cpu-clock"):
            prcheck.to_time({"agent": {"event": "cycles"}}, 99)


class Check(unittest.TestCase):
    """A repository where commit a is the start, b changes only a text, c the program, and d doesn't build."""

    def setUp(self):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        self.repo = d.name
        git = lambda *a: subprocess.run(["git", "-C", self.repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid"] + list(a), check=True, stdout=subprocess.DEVNULL)
        git("init", "-q")
        for name, file, text in (("a", "x", "1"), ("b", "README", "hello"), ("c", "x", "2"), ("d", "x", "broken")):
            with open(os.path.join(self.repo, file), "w") as f:
                f.write(text)
            git("add", file)
            git("commit", "-q", "-m", name)
            git("tag", name)

    def check(self, base, head, measured=None):
        def build(repo, commit, folder):
            text = blame.git(repo, "show", commit + ":x").decode()
            if text == "broken":
                return None
            path = os.path.join(folder, commit)
            with open(path, "w") as f:
                f.write(text)
            return path
        summary = os.path.join(self.repo, "summary")
        out = io.StringIO()
        with mock.patch.object(blame, "build", build), mock.patch.object(prcheck, "measure", return_value=measured) as measure, \
                mock.patch.dict(os.environ, GITHUB_STEP_SUMMARY=summary), contextlib.redirect_stdout(out), contextlib.redirect_stderr(io.StringIO()):
            status = prcheck.main([base, head, "-repo", self.repo])
        with open(summary) as f:
            self.assertIn(out.getvalue(), f.read())
        self.assertEqual(measure.called, measured is not None)
        return status, out.getvalue()

    def test_text_only(self):
        self.assertEqual(self.check("a", "b"), (0, "On Campus is the same program as before, so it needs the same processor time.\n"))

    def test_program(self):
        self.assertEqual(self.check("b", "c", rounds(f=(STEADY, STEADY)))[0], 0)
        self.assertEqual(self.check("b", "c", rounds(f=(STEADY, [20] * 5)))[0], 1)

    def test_broken(self):
        self.assertEqual(self.check("c", "d")[0], 1)
        self.assertEqual(self.check("d", "c")[0], 0)

    def test_no_such_commit(self):
        with self.assertRaisesRegex(blame.Stop, "rev-parse"):
            prcheck.main(["nothing", "a", "-repo", self.repo])


if __name__ == "__main__":
    unittest.main()
