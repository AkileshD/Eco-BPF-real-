#!/usr/bin/env python3
"""The check of a pull request (S38): does On Campus need more processor time than before?

  make build loadgen
  sudo bin/ecobpf serve -event cpu-clock -mock-watts 1 -idle-watts 0     # in another terminal
  scripts/prcheck.py BASE HEAD                                           # about 3 minutes

It ends with status 1 if HEAD clearly needs more, and names the functions. "Clearly" is the
rule of blame.py: functions that need more in each of five runs than in any run of BASE, and
together at least 5% of what a request needs.

This is PROCESSOR TIME, NOT JOULES: GitHub's machines have no energy counter. More time
nearly always means more energy, but a function can also cost more energy in the same time.
.github/workflows/pull-request.yml runs this. Nothing here needs root; the agent does.
"""
import argparse
import hashlib
import json
import os
import statistics
import sys
import tempfile
import urllib.request

import blame
from blame import Stop, short


def to_time(run, hz):
    """Turns the joules of a recording into seconds. With cpu-clock, every sample stands for 1/hz s."""
    if run["agent"]["event"] != "cpu-clock":
        raise Stop("the agent must count time: ecobpf serve -event cpu-clock")
    flame = run["flame"]
    for s in flame["stacks"]:
        s["energy_j"], s["variance_j2"] = s["samples"] / hz, s["samples"] / hz ** 2
    flame["window"]["shown_j"] = sum(s["energy_j"] for s in flame["stacks"])
    return run


def measure(base, head, o, folder):
    """Runs both programs in turn. Returns what `ecobpf compare` says about each round, in seconds per request."""
    with urllib.request.urlopen(o.agent + "/api/v1/health", timeout=10) as r:
        hz = json.load(r)["freq_hz"]
    load, rounds = {"mix": o.mix, "rate": o.rate, "seconds": o.seconds}, []
    for n in range(o.runs):
        print("round %d of %d" % (n + 1, o.runs), file=sys.stderr, flush=True)
        files, rates = {}, {}
        # Every second round starts with the other one: a machine that slows down hits both.
        for name, program in sorted({"base": base, "head": head}.items(), reverse=n % 2 == 1):
            files[name] = os.path.join(folder, name + ".json")
            rates[name] = blame.run(program, load, o.agent, files[name])
            with open(files[name]) as f:
                run = to_time(json.load(f), hz)
            with open(files[name], "w") as f:
                json.dump(run, f)
        rounds.append(blame.compare(files["base"], files["head"], (rates["base"], rates["head"])))
    return rounds


def verdict(rounds, least=5.0):
    """The answer as Markdown, and whether the change is fine."""
    step = blame.judge({"commits": [{"version": "base"}, {"version": "head"}], "diffs": {"base head": rounds}}, least)[1]
    ms = lambda values: tuple(1000 * f(values) for f in (statistics.median, min, max))
    before, after = ms(step["before"]), ms(step["after"])
    said = {"MORE": "needs **more** processor time", "less": "needs less processor time"}.get(step["what"], "needs about the same processor time")
    out = ["On Campus %s with this change: %.2f ms per request, before %.2f ms (%+d%%)." % (said, after[0], before[0], round(100 * (after[0] / before[0] - 1))), ""]
    if step["what"] in ("MORE", "less"):
        out += ["| ms per request | function |", "|---:|---|"]
        for (function, caller, kind), change in step["functions"][:8]:
            by = ", called by `%s`" % short(caller) if caller else " (%s)" % kind if kind else ""
            out.append("| %+.2f | `%s`%s |" % (1000 * change, short(function), by))
        out.append("")
    out.append("The middle one of %d runs each. Before: %.2f to %.2f ms, with the change: %.2f to %.2f ms." % ((len(rounds),) + before[1:] + after[1:]))
    out.append("Estimated from samples. This is processor time and not joules, because GitHub's machines have no energy counter.")
    return "\n".join(out), step["what"] != "MORE"


def fingerprint(program):
    with open(program, "rb") as f:
        return hashlib.sha256(f.read()).digest()


def check(o):
    with tempfile.TemporaryDirectory(prefix="ecobpf-pr-") as folder:
        programs = []
        for commit in (o.base, o.head):
            commit = blame.git(o.repo, "rev-parse", "--short", "--verify", commit + "^{commit}").decode().strip()
            print("building On Campus at " + commit, file=sys.stderr, flush=True)
            programs.append(blame.build(o.repo, commit, folder))
        base, head = programs
        if not head:
            return "On Campus does not build with this change.", False
        if not base:
            return "On Campus did not build before this change, so there is nothing to compare with.", True
        if fingerprint(base) == fingerprint(head):
            return "On Campus is the same program as before, so it needs the same processor time.", True
        return verdict(measure(base, head, o, folder), o.least)


def main(args):
    p = argparse.ArgumentParser(description="Does On Campus need more processor time than before?", allow_abbrev=False)
    p.add_argument("base", help="the commit before the change")
    p.add_argument("head", help="the commit with the change")
    p.add_argument("-runs", type=int, default=5, help="how often each version runs (default: 5)")
    p.add_argument("-seconds", type=int, default=10, help="how long each run is recorded (default: 10)")
    p.add_argument("-rate", type=float, default=40, help="requests per second (default: 40)")
    p.add_argument("-mix", default="notices=2,login=1,search=5,attendance=3,report=1", help="what the requests ask for (default: %(default)s)")
    p.add_argument("-least", type=float, default=5, help="fail from this change on, in %% (default: 5)")
    p.add_argument("-agent", default="http://127.0.0.1:7070", help="the running agent's address")
    p.add_argument("-repo", default=blame.REPO, help="the repository with the commits (default: this one)")
    o = p.parse_args(args)
    if o.runs < blame.ENOUGH or o.seconds < 1 or o.rate <= 0:
        p.error("-runs must be at least %d, and -seconds and -rate above 0" % blame.ENOUGH)
    text, fine = check(o)
    print(text)
    if os.environ.get("GITHUB_STEP_SUMMARY"):  # the page of the check on GitHub
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as f:
            f.write("### Processor time of On Campus\n\n" + text + "\n")
    return 0 if fine else 1


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except (Stop, OSError) as e:
        sys.exit("prcheck.py: %s" % e)
