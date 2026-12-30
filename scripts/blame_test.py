#!/usr/bin/env python3
"""Tests of blame.py's judgement, on made-up runs: go test ./scripts runs them."""
import contextlib
import io
import json
import os
import subprocess
import tempfile
import unittest
from unittest import mock

import blame


def rounds(**functions):
    """Five comparisons out of name=(five before, five after), in J per request."""
    out = []
    for i in range(5):
        rows = [{"program": "app", "function": "github.com/a/b/" + n, "before": b[i], "after": a[i]} for n, (b, a) in functions.items()]
        out.append({"before": sum(r["before"] for r in rows), "after": sum(r["after"] for r in rows), "rows": rows})
    return out


STEADY = [10.0, 10.2, 9.9, 10.1, 9.8]


def log(*steps):
    """A log in which every commit is a new version; steps are what rounds() returns."""
    listed = [{"commit": "c%d" % i, "subject": "change %d" % i, "version": "v%d" % i} for i in range(len(steps) + 1)]
    return {"agent": {"source": "mock"}, "commits": listed, "diffs": {"v%d v%d" % (i, i + 1): s for i, s in enumerate(steps)}}


def judged(*steps):
    return [c["what"] for c in blame.judge(log(*steps))][1:]


class Judge(unittest.TestCase):
    def test_new_function(self):
        r = rounds(**{"web.serve": (STEADY, STEADY[::-1]), "auth.hash": ([0] * 5, [1, 1.1, 0.9, 1, 1.2])})
        self.assertEqual(judged(r), ["MORE"])
        self.assertEqual(blame.changed(r), [(("github.com/a/b/auth.hash", "", ""), 1)])

    def test_less(self):
        self.assertEqual(judged(rounds(f=(STEADY, [x / 2 for x in STEADY]))), ["less"])

    def test_moved_code_is_not_blamed(self):
        r = rounds(rank=([5, 5.1, 5.2, 5, 5], [1, 1.1, 1, 1, 1]), countWords=([0] * 5, [4, 4.1, 4.2, 3.9, 4]))
        self.assertEqual(judged(r), ["about the same"])
        self.assertEqual(len(blame.changed(r)), 2)

    def test_small_change_is_not_blamed(self):
        self.assertEqual(judged(rounds(f=(STEADY, STEADY), g=([0] * 5, [0.3] * 5))), ["about the same"])

    def test_one_run_like_before_is_enough_to_doubt(self):
        self.assertEqual(judged(rounds(f=(STEADY, [12, 12, 12, 12, 10.1]))), ["about the same"])

    def test_a_function_missing_in_one_run_counts_as_zero(self):
        r = rounds(f=(STEADY, STEADY), g=([0] * 5, [2] * 5))
        r[3]["rows"].pop()
        self.assertEqual(judged(r), ["about the same"])

    def test_answer_for_the_dashboard(self):
        a = blame.answer(blame.judge(log(rounds(f=(STEADY, STEADY), g=([0] * 5, [2] * 5)))))
        self.assertEqual([c["what"] for c in a], ["start", "MORE"])
        self.assertIsNone(a[0]["before"])
        self.assertEqual((len(a[1]["before"]), len(a[1]["after"])), (5, 5))
        self.assertEqual(a[1]["functions"], [{"function": "github.com/a/b/g", "caller": "", "kind": "", "j": 2}])
        self.assertEqual(json.loads(json.dumps(a)), a)

    def test_commits_without_a_new_program(self):
        l = log(rounds(f=(STEADY, [20] * 5)))
        l["commits"][1:1] = [{"commit": "d1", "subject": "docs", "version": "v0"}, {"commit": "d2", "subject": "broken", "version": None}]
        self.assertEqual([c["what"] for c in blame.judge(l)], ["start", "same program", "does not build", "MORE"])
        self.assertEqual(blame.pairs(l["commits"]), [("v0", "v1")])


class Report(unittest.TestCase):
    def said(self, l):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            blame.report(l)
        return out.getvalue()

    def test_names_the_commit_and_the_function(self):
        out = self.said(log(rounds(f=(STEADY, STEADY)), rounds(**{"auth.(*Sessions).Get[go.shape.a/b]": (STEADY, [15] * 5)})))
        self.assertIn("1 of 2 commits uses more energy:\n  c2 change 2\n", out)
        self.assertIn("+5000.00 mJ  auth.(*Sessions).Get[go.shape.a/b]\n", out)
        self.assertIn("These are not real joules.", out)
        self.assertRegex(out, r"c0 +10000.00 \(9800.00 to 10200.00\) +start +change 0\n")

    def test_one_function(self):
        l = log(rounds(rank=(STEADY, STEADY)), rounds(rank=(STEADY, STEADY), hash=([0] * 5, [0.1] * 5)), rounds(rank=(STEADY, STEADY), hash=([0.1] * 5, [0.1] * 5)))
        self.assertIn("0 of 3 commits use more energy.\n", self.said(l))
        out = self.said(blame.only(l, "hash"))
        self.assertIn("1 of 3 commits uses more energy:\n  c2 change 2\n", out)
        self.assertRegex(out, r"c2 +100.00 \(100.00 to 100.00\) +new +MORE +change 2\n")
        self.assertRegex(out, r"c1 +0.00 \(0.00 to 0.00\) +about the same +change 1\n")
        with self.assertRaisesRegex(blame.Stop, "no function is called hush"):
            blame.only(l, "hush")

    def test_too_few_runs(self):
        with self.assertRaisesRegex(blame.Stop, "only 3 runs"):
            self.said(log(rounds(f=(STEADY, STEADY)), rounds(f=(STEADY, STEADY))[:3]))

    def test_nothing_to_blame(self):
        self.assertIn("0 of 1 commits use more energy.\n", self.said(log(rounds(f=(STEADY, STEADY)))))


class AnyServer(unittest.TestCase):
    """build() and run() with a server that is not On Campus: a file of Python that is its own program."""

    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.repo, self.file = self.dir.name + "/repo", self.dir.name + "/run.json"
        os.mkdir(self.repo)
        git = lambda *a: subprocess.run(["git", "-C", self.repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid"] + list(a), check=True, stdout=subprocess.DEVNULL)
        git("init", "-q")
        with open(self.repo + "/serve", "w") as f:
            f.write("#!/usr/bin/env python3\nimport http.server, sys\n"
                    "http.server.HTTPServer(('127.0.0.1', int(sys.argv[1])), http.server.SimpleHTTPRequestHandler).serve_forever()\n")
        os.chmod(self.repo + "/serve", 0o755)
        git("add", ".")
        git("commit", "-q", "-m", "serve")
        agent = self.dir.name + "/ecobpf"
        with open(agent, "w") as f:  # what `ecobpf record -agent URL -for TIME FILE` leaves behind
            f.write('#!/bin/sh\nsleep 0.5\necho "$*" >"$6"\n')
        os.chmod(agent, 0o755)
        for name, value in (("ECOBPF", agent), ("SETTLE", 0.3)):
            patch = mock.patch.object(blame, name, value)
            patch.start()
            self.addCleanup(patch.stop)

    def run_with(self, start='"$PROGRAM" $PORT', load="sleep 60"):
        program = blame.build(self.repo, "HEAD", self.dir.name, 'cp serve "$PROGRAM"')
        self.assertEqual(os.path.basename(program), blame.NAME)
        return blame.run(program, {"mix": "", "rate": 40, "seconds": 7, "start": start, "load": load}, "http://agent", self.file)

    def test_runs(self):
        said = self.dir.name + "/said"
        rate = self.run_with(load="while curl -sf -o /dev/null http://127.0.0.1:$PORT/; do echo $RATE $MIX >>'%s'; sleep 0.1; done" % said)
        self.assertEqual(rate, 40)  # the load said nothing about it
        with open(said) as f:
            self.assertGreater(f.read().count("40"), 1)
        with open(self.file) as f:
            self.assertEqual(f.read().strip(), "record -agent http://agent -for 7s " + self.file)
        self.assertEqual(self.run_with(load="trap 'echo Requests/sec: 38.5' INT; sleep 60"), 38.5)

    def test_says_what_is_wrong(self):
        with contextlib.redirect_stderr(io.StringIO()) as said:
            self.assertIsNone(blame.build(self.repo, "HEAD", self.dir.name, "echo no compiler; exit 1"))
            self.assertIsNone(blame.build(self.repo, "HEAD", self.dir.name, "true"))
        self.assertEqual(said.getvalue(), "  HEAD does not build: no compiler\n  HEAD does not build: it said nothing\n")
        with self.assertRaisesRegex(blame.Stop, "the server did not start: no database"):
            self.run_with(start="echo no database")
        with self.assertRaisesRegex(blame.Stop, "the load ended before the recording did: not found"):
            self.run_with(load="echo not found")

    def test_rates(self):
        for said, want in (
                ("\n400 requests in 10.0s (39.9 req/s), 0 errors\naction  requests  errors  req/s\n", 39.9),
                ("Summary:\n  Total:\t3.0 secs\n  Requests/sec:\t38.7\n", 38.7),  # hey
                ("Requests/sec:   5120.11\nTransfer/sec:    611.79KB\n", 5120.11),  # wrk, as fast as it can
                ("Requests per second:    39.98 [#/sec] (mean)\nTime per request:       25.012 [ms] (mean)\n", 39.98),  # ab
                ("", 40)):
            self.assertEqual(blame.rate_of(said, 40), want)
        with self.assertRaisesRegex(blame.Stop, "answered 20 of 40 requests"):
            blame.rate_of("(20.0 req/s), 0 errors", 40)
        with self.assertRaisesRegex(blame.Stop, "the load had errors"):
            blame.rate_of("(40.0 req/s), 3 errors", 40)


class Commits(unittest.TestCase):
    def test_range(self):
        with tempfile.TemporaryDirectory() as d:
            git = lambda *a: subprocess.run(["git", "-C", d, "-c", "user.name=t", "-c", "user.email=t@example.invalid"] + list(a), check=True, stdout=subprocess.DEVNULL)
            git("init", "-q")
            for n in "abcd":
                with open(os.path.join(d, "f"), "w") as f:
                    f.write(n)
                git("add", "f")
                git("commit", "-q", "-m", n + ": x")
            self.assertEqual([s for _, s in blame.commits(d, "HEAD~2..HEAD")], ["b: x", "c: x", "d: x"])
            with self.assertRaisesRegex(blame.Stop, "no commits in"):
                blame.commits(d, "HEAD..HEAD")
            with self.assertRaisesRegex(blame.Stop, "rev-list"):
                blame.commits(d, "nothing..HEAD")


if __name__ == "__main__":
    unittest.main()
