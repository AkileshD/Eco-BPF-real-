#!/usr/bin/env python3
"""Energy git blame (S37): which commit made a server use more energy?

  make build loadgen
  sudo bin/ecobpf serve                  # in another terminal, or the installed service
  scripts/blame.py HEAD~10..HEAD         # about 15 minutes for 10 commits; writes blame.json
  scripts/blame.py -again blame.json     # the same answer again, from that file
  scripts/blame.py -again blame.json -function search.rankNaive     # and for one function

It builds On Campus at every commit, gives every version the same requests five times, and
compares it with the version before (`ecobpf compare`). A commit is blamed if functions
clearly use more with it: more in each of its runs than in any run of the version before,
and together at least 5% of what a request costs. All energy is an ESTIMATE.

For another server, say how to build it, how to start it, and what sends it requests:

  scripts/blame.py -repo ~/shop -rate 40 -build 'go build -o "$PROGRAM" ./cmd/shop' \
    -start '"$PROGRAM" -listen 127.0.0.1:$PORT' -load 'hey -z 1h -c 4 -q 10 http://127.0.0.1:$PORT/' v1.4..v1.5

Nothing here needs root. The agent does, and it runs on its own.
"""
import argparse
import gzip
import hashlib
import json
import os
import re
import shutil
import signal
import socket
import statistics
import subprocess
import sys
import tempfile
import time
import urllib.request

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ECOBPF, LOADGEN = REPO + "/bin/ecobpf", REPO + "/bin/loadgen"
# What the shell runs for each version. $PROGRAM is the file that BUILD makes, $PORT where the
# server has to listen, $DATA an empty folder for it, and $RATE and $MIX are the options.
# -trimpath: the same code gives the same program, wherever it was built.
BUILD = 'go build -trimpath -buildvcs=false -o "$PROGRAM" ./demo/app'
START = '"$PROGRAM" -addr 127.0.0.1:$PORT -db "$DATA/oncampus.db"'
LOAD = '"$REPO/bin/loadgen" -url http://127.0.0.1:$PORT -mix "$MIX" -rate $RATE -users 8 -seed 1 -duration 0 -every 0'
NAME = "blame-server"  # its name while it runs, so that the one you have running doesn't count
SETTLE = 3  # seconds of load before a recording starts
NOISE = 0.01  # a function that changed by less than this share of the total is left out
ENOUGH = 4  # runs of each version. With 5, "all above all others" happens by chance once in 252 times, with 3 once in 20


class Stop(Exception):
    """A reason to stop that the user should read."""


# ---- the versions ----

def git(repo, *args):
    p = subprocess.run(["git", "-C", repo] + list(args), stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if p.returncode:
        raise Stop("git %s: %s" % (args[0], p.stderr.decode().strip()))
    return p.stdout


def commits(repo, span):
    """(commit, subject) of every commit in the range, the oldest first, after the one before them."""
    listed = git(repo, "rev-list", "--reverse", "--first-parent", span, "--").decode().split()
    if not listed:
        raise Stop("there are no commits in %s" % span)
    if len(listed) > 100:
        raise Stop("%d commits are too many; use a range such as HEAD~10..HEAD" % len(listed))
    say = lambda c: git(repo, "log", "-1", "--format=%h%x00%s", c, "--").decode().rstrip("\n").split("\0")
    return [say(c) for c in [listed[0] + "^"] + listed]


def shell(command, out, cwd=None, **names):
    """Starts a command with these variables. It gets a group of its own, so that stop() ends all that it started."""
    return subprocess.Popen(["sh", "-c", command], cwd=cwd, env=dict(os.environ, REPO=REPO, **names),
                            stdin=subprocess.DEVNULL, stdout=out, stderr=out, start_new_session=True)


def stop(p, how=signal.SIGKILL):
    """Ends a command and everything that it started."""
    for sig in (how, signal.SIGKILL):
        try:
            os.killpg(p.pid, sig)
        except OSError:
            pass  # all of it has ended
        try:
            p.wait(timeout=10)
        except subprocess.TimeoutExpired:
            pass


def end_of(out):
    """The last words of a command, for a message."""
    out.seek(0)
    return out.read().strip()[-300:] or "it said nothing"


def build(repo, commit, folder, command=BUILD):
    """Builds the server as it was at a commit. Returns the program, or None if it doesn't build."""
    program, src = os.path.join(folder, commit, NAME), os.path.join(folder, "source")
    os.makedirs(os.path.dirname(program), exist_ok=True)
    os.mkdir(src)  # the same path for every commit, because many programs have it in them
    subprocess.run(["tar", "-x", "-C", src], input=git(repo, "archive", commit), check=True)
    with tempfile.TemporaryFile("w+", errors="replace") as out:
        p = shell(command, out, cwd=src, PROGRAM=program)
        try:
            p.wait()
        finally:
            stop(p)
        shutil.rmtree(src)
        if p.returncode or not os.access(program, os.X_OK):
            print("  %s does not build: %s" % (commit, end_of(out)), file=sys.stderr)
            return None
    return program


# ---- one run ----

def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def run(program, load, agent, file):
    """Starts a version, gives it load and records it to a file. Returns its requests per second."""
    port = free_port()
    with tempfile.TemporaryDirectory() as data, tempfile.TemporaryFile("w+", errors="replace") as log, tempfile.TemporaryFile("w+", errors="replace") as said:
        names = dict(PROGRAM=program, PORT=str(port), DATA=data, RATE="%g" % load["rate"], MIX=load["mix"])
        server = shell(load.get("start", START), log, **names)
        try:
            for _ in range(600):  # On Campus fills its database first
                try:
                    socket.create_connection(("127.0.0.1", port), timeout=1).close()
                    break
                except OSError:
                    time.sleep(0.1)
                if server.poll() is not None:
                    raise Stop("the server did not start: " + end_of(log))
            else:
                raise Stop("nothing listens on port %d ($PORT) after a minute: %s" % (port, end_of(log)))
            # The same seed and rate: every version gets the same requests in the same order.
            users = shell(load.get("load", LOAD), said, **names)
            try:
                time.sleep(SETTLE)
                p = subprocess.run([ECOBPF, "record", "-agent", agent, "-for", "%ds" % load["seconds"], file],
                                   stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
                for name, x, out in ("server", server, log), ("load", users, said):
                    if x.poll() is not None:
                        raise Stop("the %s ended before the recording did: %s" % (name, end_of(out)))
            finally:
                stop(users, signal.SIGINT)
            if p.returncode:
                raise Stop(p.stderr.decode().strip())
        finally:
            stop(server)
        said.seek(0)
        return rate_of(said.read(), load["rate"])


def rate_of(said, wanted):
    """The requests per second that a load had, as loadgen, hey, wrk and ab say it at their end. wanted if it says nothing."""
    errors = re.findall(r", (\d+) errors", said)
    if errors and errors[-1] != "0":
        raise Stop("the load had errors: " + said.strip()[-300:])
    rates = re.findall(r"([\d.]+) req/s|Requests(?:/sec| per second):\s*([\d.]+)", said)
    if not rates:
        return wanted
    rate = float("".join(rates[-1]))
    if rate < 0.9 * wanted:
        raise Stop("the server answered %g of %g requests per second. Use a lower -rate" % (rate, wanted))
    return rate


def compare(before, after, rates):
    p = subprocess.run([ECOBPF, "compare", "-json", "-comm", NAME, "-rps", "%g,%g" % rates, before, after],
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if p.returncode:
        raise Stop(p.stderr.decode().strip())
    return json.loads(p.stdout)


def record(o):
    """Builds and runs every version. Returns the log, which holds all that the answer needs."""
    try:
        with urllib.request.urlopen(o.agent + "/api/v1/health", timeout=10) as r:
            health = json.load(r)
    except (OSError, ValueError) as e:
        raise Stop("no agent answers at %s (sudo bin/ecobpf serve): %s" % (o.agent, e))
    load = {"mix": o.mix, "rate": o.rate, "seconds": o.seconds, "build": o.build, "start": o.start, "load": o.load}
    log = {"version": 1, "agent": {k: health.get(k) for k in ("source", "event", "idle_watts")}, "load": load, "commits": [], "diffs": {}}
    with tempfile.TemporaryDirectory(prefix="ecobpf-blame-") as tmp:
        versions = {}  # what is in the program: where it is
        for commit, subject in commits(o.repo, o.range):
            print("building %s %s" % (commit, subject), file=sys.stderr)
            program, version = build(o.repo, commit, tmp, o.build), None
            if program:
                with open(program, "rb") as f:
                    version = hashlib.sha256(f.read()).hexdigest()[:12]
                versions.setdefault(version, program)
            log["commits"].append({"commit": commit, "subject": subject, "version": version})
        steps = pairs(log["commits"])
        if not steps:
            raise Stop("no commit in %s changes the program" % o.range)
        for n in range(o.runs):
            # Every version once, then all of them again: a laptop that slowly gets warmer
            # changes all versions, and not only the last ones.
            files, rates = {}, {}
            for i, (version, program) in enumerate(versions.items()):
                print("round %d of %d, version %d of %d" % (n + 1, o.runs, i + 1, len(versions)), file=sys.stderr)
                files[version] = os.path.join(tmp, version + ".json")
                rates[version] = run(program, load, o.agent, files[version])
            for a, b in steps:
                log["diffs"].setdefault(a + " " + b, []).append(compare(files[a], files[b], (rates[a], rates[b])))
            if n + 1 >= ENOUGH:
                log["answer"] = answer(judge(log, o.least))
            with opened(o.out, "wt") as f:  # after every round, so that Ctrl+C doesn't lose the others
                json.dump(log, f)
    return log


def pairs(listed):
    """The versions to compare: each with the one before it, if they differ."""
    built = [c["version"] for c in listed if c["version"]]
    return sorted({(a, b) for a, b in zip(built, built[1:]) if a != b})


# ---- the answer ----

def changed(rounds):
    """The functions that clearly use more or less: ((function, caller, kind), J per request), the biggest first."""
    total = statistics.median(r["before"] for r in rounds)
    used = {}
    for i, r in enumerate(rounds):
        for f in r["rows"]:
            before, after = used.setdefault((f["function"], f.get("caller", ""), f.get("kind", "")), ([0.0] * len(rounds), [0.0] * len(rounds)))
            before[i], after[i] = f["before"], f["after"]
    out = []
    for name, (before, after) in used.items():
        change = statistics.median(after) - statistics.median(before)
        if abs(change) >= NOISE * total and (min(after) > max(before) or max(after) < min(before)):
            out.append((name, change))
    return sorted(out, key=lambda x: -abs(x[1]))


def judge(log, least=5.0):
    """What each commit did: "start", "same program", "does not build", "about the same", "MORE" or "less"."""
    out, last = [], None
    for c in log["commits"]:
        v = dict(c, functions=[], what="start")
        if not c["version"]:
            v["what"] = "does not build"
        elif last == c["version"]:
            v["what"] = "same program"
        elif last:
            rounds = log["diffs"][last + " " + c["version"]]
            v["before"], v["after"] = ([r[k] for r in rounds] for k in ("before", "after"))
            v["functions"] = changed(rounds)
            # Code that moved to another function is less in one and more in the other.
            net, enough = sum(change for _, change in v["functions"]), least / 100 * statistics.median(v["before"])
            v["what"] = "MORE" if net > 0 and net >= enough else "less" if net < 0 and -net >= enough else "about the same"
        last = c["version"] or last
        out.append(v)
    return out


def answer(judged):
    """What judge() found, for the dashboard: its page Compare opens the log and shows it. Joules per request."""
    out = []
    for c in judged:
        functions = [{"function": f, "caller": caller, "kind": kind, "j": change} for (f, caller, kind), change in c["functions"]]
        out.append({"commit": c["commit"], "subject": c["subject"], "what": c["what"], "before": c.get("before"), "after": c.get("after"), "functions": functions})
    return out


def only(log, function):
    """The same log with one function in it and nothing else."""
    found = False
    diffs = {}
    for pair, rounds in log["diffs"].items():
        diffs[pair] = []
        for r in rounds:
            rows = [f for f in r["rows"] if function in (f["function"], short(f["function"]))]
            found = found or bool(rows)
            diffs[pair].append({"rows": rows, "before": sum(f["before"] for f in rows), "after": sum(f["after"] for f in rows)})
    if not found:
        raise Stop("no function is called %s in this log" % function)
    return dict(log, diffs=diffs)


def short(function):
    """github.com/a/b/web.(*Server).search is web.(*Server).search."""
    return re.sub(r"^[^(\[]*/", "", function)


def report(log, least=5.0):
    mj = lambda values: "%.2f (%.2f to %.2f)" % tuple(1000 * f(values) for f in (statistics.median, min, max))
    judged = judge(log, least)
    rounds = min(len(d) for d in log["diffs"].values())
    if rounds < ENOUGH:
        raise Stop("only %d runs of each version are in the log, and that is too few to tell a change from chance" % rounds)
    print("%-9s %-24s %-7s %-15s %s" % ("COMMIT", "mJ/REQUEST, ESTIMATED", "CHANGE", "", "SUBJECT"))
    for i, c in enumerate(judged):
        if "after" in c:
            before, after = statistics.median(c["before"]), statistics.median(c["after"])
            energy, change = mj(c["after"]), "%+.0f%%" % (100 * (after / before - 1)) if before else "new" if after else ""
        else:
            following = [x["before"] for x in judged[i:] if "before" in x]
            energy, change = mj(following[0]) if c["what"] == "start" and following else "", ""
        print("%-9s %-24s %-7s %-15s %s" % (c["commit"], energy, change, c["what"], c["subject"]))
        if c["what"] in ("MORE", "less"):
            for (function, caller, kind), change in c["functions"][:5]:
                print("%-9s %+.2f mJ  %s%s%s" % ("", 1000 * change, short(function), " (%s)" % kind if kind else "", ", called by " + short(caller) if caller else ""))
    more = [c for c in judged if c["what"] == "MORE"]
    print("\nThe middle one of %d runs, and in brackets the lowest and the highest." % rounds)
    print("%d of %d commits use%s more energy%s" % (len(more), len(judged) - 1, "s" if len(more) == 1 else "", ":" if more else "."))
    for c in more:
        print("  %s %s" % (c["commit"], c["subject"]))
    if log["agent"]["source"] == "mock":
        print("Note: the energy source is mock (-mock-watts). These are not real joules.")


def opened(name, mode):
    return (gzip.open if name.endswith(".gz") else open)(name, mode)


def main(args):
    p = argparse.ArgumentParser(description="Which commit made a server use more energy? All energy is estimated.", allow_abbrev=False)
    p.add_argument("range", nargs="?", help="the commits to check, such as HEAD~10..HEAD")
    p.add_argument("-again", metavar="FILE", help="answer from the log of an earlier run")
    p.add_argument("-out", metavar="FILE", default="blame.json", help="where the log goes (default: blame.json; .gz makes it smaller)")
    p.add_argument("-runs", type=int, default=5, help="how often each version runs (default: 5)")
    p.add_argument("-seconds", type=int, default=10, help="how long each run is recorded (default: 10)")
    p.add_argument("-rate", type=float, default=40, help="requests per second (default: 40)")
    p.add_argument("-mix", default="notices=2,login=1,search=5,attendance=3,report=1", help="what the requests ask On Campus for (default: %(default)s)")
    p.add_argument("-build", metavar="COMMAND", default=BUILD, help="how to build another server than On Campus, in the folder of a commit; the program goes to $PROGRAM")
    p.add_argument("-start", metavar="COMMAND", default=START, help="how to start it: it must stay in the foreground and listen on 127.0.0.1:$PORT; $DATA is an empty folder for it")
    p.add_argument("-load", metavar="COMMAND", default=LOAD, help="what sends it -rate requests per second until it gets Ctrl+C. If it prints its own rate then, as hey, wrk and ab do, that one counts")
    p.add_argument("-least", type=float, default=5, help="blame a commit from this change on, in %% (default: 5)")
    p.add_argument("-function", metavar="NAME", help="answer for this function alone, such as search.rankNaive")
    p.add_argument("-agent", default="http://127.0.0.1:7070", help="the running agent's address")
    p.add_argument("-repo", default=REPO, help="the repository with the commits (default: this one)")
    o = p.parse_args(args)
    if (o.range is None) == (o.again is None):
        p.error("want a range of commits, or -again FILE")
    if o.runs < ENOUGH or o.seconds < 1 or o.rate <= 0:
        p.error("-runs must be at least %d (with fewer, chance looks like a change), and -seconds and -rate above 0" % ENOUGH)
    if o.again:
        with opened(o.again, "rt") as f:
            log = json.load(f)
    else:
        if sys.platform != "linux":
            raise Stop("it needs Linux: on a Mac the agent shows a made-up workload. Reading a log with -again works everywhere")
        for program in [ECOBPF, LOADGEN] if o.load == LOAD else [ECOBPF]:
            if not os.path.exists(program):
                raise Stop("%s is missing: make build loadgen" % program)
        log = record(o)
    report(only(log, o.function) if o.function else log, o.least)


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except Stop as e:
        sys.exit("blame.py: %s" % e)
    except KeyboardInterrupt:
        sys.exit("blame.py: stopped")
