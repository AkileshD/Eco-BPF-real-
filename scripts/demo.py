#!/usr/bin/env python3
"""The server for the demo (docs/demo.md), and a rehearsal of the whole demo without hands.

  make build demo loadgen      # first, as your user
  sudo scripts/demo.py         # starts a server under load and says what to type; Ctrl+C stops it
  sudo scripts/demo.py check   # does the demo twice by itself, with PASS or FAIL for each step (6 minutes)
  scripts/demo.py mock         # without RAPL, as on a Mac (make dev): a made-up server with made-up watts

The server is On Campus with students who click, behind Caddy if there is one. The agent is not
part of it, because installing it is the first step of the demo.
"""
import glob
import http.cookiejar
import json
import math
import os
import platform
import pwd
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = REPO + "/bin"
AGENT, CAMPUS, FRONT = "http://127.0.0.1:7070", "http://127.0.0.1:8080", "http://127.0.0.1:8081"
RATE = "100"  # requests a second
# Most students read and search, and a few log in or pull a report. So the slow search uses the
# most, although one report costs six times as much as one search.
MIX = "notices=30,login=1,search=60,attendance=8,report=1"
UNIT = "/etc/systemd/system/ecobpf.service"
CADDYFILE = """{
	admin off
	auto_https off
}
%s {
	encode gzip
	reverse_proxy %s
}
""" % (FRONT, CAMPUS.replace("http://", ""))
# Only to try this script out on a machine without RAPL: the demo itself never has made-up watts.
MOCK = os.environ.get("DEMO_MOCK_WATTS")


class Wrong(Exception):
    """Something that the person at the laptop should read."""


def get(path, base=AGENT):
    with urllib.request.urlopen(base + path, timeout=10) as r:
        return json.load(r)


def answers(url):
    try:
        urllib.request.urlopen(url, timeout=2).close()
    except urllib.error.HTTPError:
        pass  # an answer too
    except OSError:
        return False
    return True


def ignore_signals(*_):
    for s in signal.SIGINT, signal.SIGTERM:
        signal.signal(s, lambda *_: None)


def quit(*_):
    """What Ctrl+C and `kill` do. Only the first one counts, or the second would leave half of the server running."""
    ignore_signals()
    raise KeyboardInterrupt


# ---- the server ----

class Server:
    """The programs that run for the demo. They belong to the user who called sudo, not to root."""

    def __init__(self):
        self.children = []
        self.folder = tempfile.mkdtemp(prefix="ecobpf-demo-")
        self.user = {}
        if os.getuid() == 0 and os.environ.get("SUDO_UID"):
            uid, gid = int(os.environ["SUDO_UID"]), int(os.environ["SUDO_GID"])
            self.user = {"user": uid, "group": gid, "extra_groups": []}
            os.chown(self.folder, uid, gid)

    def start(self, name, *command, ready=None):
        env = dict(os.environ, HOME=self.folder, TMPDIR=self.folder, XDG_DATA_HOME=self.folder, XDG_CONFIG_HOME=self.folder)
        with open(os.path.join(self.folder, name + ".log"), "w") as log:
            child = subprocess.Popen(command, cwd=self.folder, env=env, stdin=subprocess.DEVNULL, stdout=log, stderr=log, start_new_session=True, **self.user)
        self.children.append((name, child))
        end = time.monotonic() + 60
        while ready and not answers(ready):
            self.check()
            if time.monotonic() > end:
                raise Wrong("%s does not answer at %s" % (name, ready))
            time.sleep(0.2)

    def check(self):
        """Complains if one of them has ended."""
        for name, child in self.children:
            if child.poll() is not None:
                with open(os.path.join(self.folder, name + ".log")) as log:
                    raise Wrong("%s has ended: %s" % (name, " / ".join(log.read().split("\n")[-6:-1])))

    def stop(self):
        ignore_signals()
        for _, child in self.children:
            child.terminate()
        for _, child in self.children:
            try:
                child.wait(10)
            except subprocess.TimeoutExpired:
                child.kill()
        shutil.rmtree(self.folder, ignore_errors=True)


def start_server(server, caddy):
    """On Campus, Caddy in front of it, and the students. Returns the address of the site."""
    for url in (CAMPUS, FRONT):
        if answers(url):
            raise Wrong("something runs on %s already: stop it first" % url)
    server.start("oncampus", BIN + "/oncampus", ready=CAMPUS)
    site = CAMPUS
    if caddy:
        with open(os.path.join(server.folder, "Caddyfile"), "w") as f:
            f.write(CADDYFILE)
        server.start("caddy", caddy, "run", "--config", os.path.join(server.folder, "Caddyfile"), "--adapter", "caddyfile", ready=FRONT)
        site = FRONT
    server.start("loadgen", BIN + "/loadgen", "-url", site, "-rate", RATE, "-mix", MIX, "-users", "8", "-duration", "0", "-every", "0")
    return site


# ---- the agent ----

def install_command():
    """What to type to install the agent, with the idle watts from the last `ecobpf calibrate`."""
    if MOCK:
        return ["bin/ecobpf", "install", "-requests", "-mock-watts", MOCK, "-idle-watts", "%.4g" % (float(MOCK) / 5)]
    file = os.path.join(os.environ.get("XDG_CONFIG_HOME") or os.path.expanduser("~/.config"), "ecobpf/calibration.json")
    try:
        with open(file) as f:
            return ["bin/ecobpf", "install", "-requests", "-idle-watts", "%.2f" % json.load(f)["watts"]]
    except FileNotFoundError:
        raise Wrong("the idle watts are not known yet. Close everything, run `sudo bin/ecobpf calibrate`, wait 30 s, and start again")


def on_battery():
    kinds = {}
    for folder in glob.glob("/sys/class/power_supply/*"):
        try:
            with open(folder + "/type") as t, open(folder + "/online") as o:
                kinds.setdefault(t.read().strip(), []).append(o.read().strip())
        except OSError:
            pass  # a battery has no "online"
    return "Mains" in kinds and "1" not in kinds["Mains"]


# ---- the rehearsal ----

def headline(flow):
    """(function, joules, joules of its program, joules of all) of the biggest function in the requests
    of the biggest program, as the dashboard's first page names it."""
    if not flow["programs"]:
        raise Wrong("the agent has seen no program")
    program = flow["programs"][0]
    found = [(f["energy_j"], f["name"]) for s in program["steps"] if s["kind"] == "request" for f in s["steps"] if f["kind"] == "function"]
    if not found:
        raise Wrong("%s uses the most, but none of its requests has a function" % program["comm"])
    joules, name = max(found)
    return name, joules, program["energy_j"], flow["window"]["shown_j"]


def race_result(last, want):
    """One sentence about a finished race that the version `want` won."""
    runs = {p["variant"]["label"]: p for p in last["phases"]}
    if last["winner"] != want:
        raise Wrong("no win for %s: %s %s" % (want, last["note"], [r["note"] for r in runs.values()]))
    say = ["%s %s%.3g mJ" % (label, "at most " if p["at_most"] else "", 1000 * p["j_per_request"]) for label, p in runs.items()]
    pct = last["saving_pct"]  # 99.7 is not "100% less", because that would be nothing
    return "%s wins with %.10g%% less energy per request: %s" % (want, round(pct) if pct < 99.5 else math.floor(10 * pct) / 10, ", ".join(say))


def fixed(before, after):
    """One sentence about the watts of the whole processor, before and after the better version."""
    watts = [f["window"]["package_j"] / f["window"]["covered_s"] for f in (before, after)]
    said = "the processor used %.1f W and uses %.1f W" % tuple(watts)
    if headline(after)[0] == headline(before)[0]:
        raise Wrong("the same function is still the biggest one; " + said)
    if watts[1] >= watts[0] and not MOCK:
        raise Wrong("that saves nothing: " + said)
    return said + ", and the first page names " + headline(after)[0].split("/")[-1]


class Rehearsal:
    def __init__(self, server, caddy):
        self.server, self.caddy, self.failed = server, caddy, 0
        self.staff = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def step(self, name, do):
        start = time.monotonic()
        try:
            self.server.check()
            result, said = "PASS", do()
        except (Wrong, OSError, LookupError, ValueError) as e:
            result, said = "FAIL", "%s: %s" % (type(e).__name__, e) if not isinstance(e, Wrong) else e
            self.failed += 1
        print("  %s  %-20s %5.1f s  %s" % (result, name, time.monotonic() - start, said))

    def run(self, *command):
        p = subprocess.run(command, cwd=REPO, stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True)
        if p.returncode:
            raise Wrong("%s: %s" % (" ".join(command), p.stderr.strip() or p.stdout.strip()))
        return p.stdout

    def tell(self, path, **body):
        """Presses a button of the Staff Room."""
        request = urllib.request.Request(CAMPUS + "/staff-room/api/" + path, json.dumps(body).encode(), {"Content-Type": "application/json"})
        try:
            self.staff.open(request, timeout=10).close()
        except urllib.error.HTTPError as e:
            raise Wrong("the Staff Room says: %s" % e.read().decode())

    def round(self):
        self.step("install", self.install)
        if self.failed:
            return
        self.step("the slow function", self.slow_function)
        self.step("energy per page", self.pages)
        if self.caddy:
            self.step("inside Caddy", self.inside_caddy)
        self.step("race", self.race)
        self.step("fix it, live", self.fix)
        self.step("ghost joules", self.ghosts)
        self.step("uninstall", self.uninstall)

    def install(self):
        return re.search(r"^sampler: +(.*)$", self.run(*install_command()), re.M).group(1)

    def slow_function(self):
        time.sleep(11)  # it shows the last ten seconds
        name, joules, program, everything = headline(get("/api/v1/flow?window=10s"))
        said = "%s uses %.0f%% of its program and %.0f%% of all" % (name.split("/")[-1], 100 * joules / program, 100 * joules / everything)
        if not name.endswith("search.rankNaive"):
            raise Wrong("the first page would talk about another function: " + said)
        return said

    def pages(self):
        pages = get("/api/v1/requests?window=10s&n=0&comm=" + ("caddy" if self.caddy else "oncampus"))["servers"][0]["pages"]
        if len(pages) < 3:
            raise Wrong("only %d pages" % len(pages))
        return "%d pages, most is for %s %s" % (len(pages), pages[0]["method"], pages[0]["path"])

    def inside_caddy(self):
        rows = [e["endpoint"] for e in get("/api/v1/endpoints?window=10s&n=0&comm=caddy")["endpoints"]]
        if "reverse_proxy" not in rows:
            raise Wrong("no reverse_proxy, only %s" % rows)
        return "its own modules have names: " + ", ".join(rows)

    def race(self):
        self.staff.open(CAMPUS + "/login", b"username=admin&password=admin", timeout=10).close()
        self.tell("race", slot="search", a="naive", b="optimized", rounds=2, settle=3, run=20)
        race = {"running": True}
        while race["running"]:
            time.sleep(1)
            race = get("/staff-room/status.json", CAMPUS)["compare"]
        if race["error"]:
            raise Wrong(race["error"])
        return race_result(race["last"], "Optimized")

    def fix(self):
        time.sleep(11)  # without the race's own requests
        before = get("/api/v1/flow?window=10s")
        self.tell("variant", slot="search", variant="optimized")
        time.sleep(11)
        after = get("/api/v1/flow?window=10s")
        self.tell("variant", slot="search", variant="naive")
        return fixed(before, after)

    def ghosts(self):
        self.tell("variant", slot="search", variant="prefetch")
        time.sleep(11)
        report = json.loads(self.run("bin/ecobpf", "ghosts", "-comm", "oncampus", "-json"))
        self.tell("variant", slot="search", variant="naive")
        found = [c["function"].split("/")[-1] for p in report["programs"] or [] for c in p["candidates"] or []]
        if not any(f.startswith("search.") for f in found):
            raise Wrong("the searches that nobody asked for are not in the list: %s" % found)
        return "Prefetch searches ahead for nobody: " + found[0]

    def uninstall(self):
        self.run("bin/ecobpf", "uninstall")
        if answers(AGENT):
            raise Wrong("something still answers at " + AGENT)
        return "the agent is gone"


def rehearse(server, caddy):
    if os.path.exists(UNIT):
        raise Wrong("the agent is installed already, and this would remove it with all that it has recorded. If that is fine: sudo ecobpf uninstall")
    install_command()  # complains now if it can't work, not in a minute
    start_server(server, caddy)
    r = Rehearsal(server, caddy)
    for n in 1, 2:
        print("Time %d" % n)
        r.round()
        if r.failed:
            if os.path.exists(UNIT):
                r.run("bin/ecobpf", "uninstall")
            break
    print("FAIL: %d steps went wrong" % r.failed if r.failed else "PASS: the demo ran twice in a row" + (", with MADE-UP watts" if MOCK else ""))
    return 1 if r.failed else 0


# ---- the two ways to show it ----

def show(server, caddy):
    command = "sudo " + " ".join(install_command())
    site = start_server(server, caddy)
    print("The server runs: On Campus with students who click %s times a second%s.\n" % (RATE, ", behind Caddy" if caddy else ""))
    if os.path.exists(UNIT):
        print("NOTE: the agent is installed already. `sudo ecobpf uninstall` removes it and what it has recorded.\n")
    print("  show     %s/" % site)
    print("  type     %s" % command)
    print("  open     %s/        (p starts the slides)" % AGENT)
    print("  race     %s/staff-room   (admin / admin)" % CAMPUS)
    print("  type     sudo bin/ecobpf uninstall\n")
    print("docs/demo.md says what to do and say. Ctrl+C stops the server, but not the agent.")
    while True:
        server.check()
        time.sleep(1)


def show_mock(server):
    print("MADE-UP watts and a made-up server, so say that.\n")
    server.start("ecobpf", BIN + "/ecobpf", "serve", "-mock-watts", "15.6", "-idle-watts", "3.6", "-mock-workload", "campus",
                 "-requests", "-history", os.path.join(server.folder, "history"), ready=AGENT)
    server.start("oncampus", BIN + "/oncampus", ready=CAMPUS)
    server.start("loadgen", BIN + "/loadgen", "-rate", "20", "-duration", "0", "-every", "0")
    print("  open     %s/        (p starts the slides)" % AGENT)
    print("  show     %s/staff-room   (admin / admin)\n" % CAMPUS)
    print("The made-up server runs the slow search in minutes 5 to 9 of every ten, so begin at 10:05 or 10:15.")
    print("It does not follow what you switch in the Staff Room, and a race there has times but no joules.")
    print("Ctrl+C stops everything.")
    while True:
        server.check()
        time.sleep(1)


def main(args):
    global BIN
    sys.stdout.reconfigure(line_buffering=True)
    mode = args[0] if args else "show"
    if mode not in ("show", "check", "mock") or len(args) > 1:
        print(__doc__.strip())
        return 2
    try:
        if platform.system() == "Darwin":
            if mode != "mock":
                raise Wrong("a Mac has no RAPL and no eBPF, so only `scripts/demo.py mock` works here")
            BIN = os.path.join(tempfile.gettempdir(), "ecobpf-dev")  # where `make dev` puts them
        elif mode != "mock" and os.getuid() != 0:
            raise Wrong("the agent needs root: sudo scripts/demo.py " + " ".join(args))
        for b in "ecobpf", "oncampus", "loadgen":
            if not os.access(BIN + "/" + b, os.X_OK):
                raise Wrong("%s/%s is missing: run `%s` as your user first" % (BIN, b, "make dev" if platform.system() == "Darwin" else "make build demo loadgen"))
        if mode != "mock" and on_battery():
            print("WARNING: the charger is not connected, so the watts will be too low\n")
    except Wrong as e:
        print("demo.py: %s" % e, file=sys.stderr)
        return 1
    for s in signal.SIGINT, signal.SIGTERM:
        signal.signal(s, quit)
    server, caddy = Server(), os.environ.get("CADDY") or shutil.which("caddy")
    try:
        if mode == "mock":
            return show_mock(server)
        if not caddy:
            print("NOTE: no caddy on the PATH (or in $CADDY), so the demo has no server that we did not write\n")
        return rehearse(server, caddy) if mode == "check" else show(server, caddy)
    except Wrong as e:
        print("demo.py: %s" % e, file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        return 0
    finally:
        server.stop()


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
