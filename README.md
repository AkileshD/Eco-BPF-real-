# EcoBPF

EcoBPF is a privileged Linux agent that **estimates** the energy (joules) used by each native function, system-wide.
It samples stacks with eBPF on the hardware CPU-cycles event and splits RAPL package energy across those stacks by cycle share.

Every per-function number is an estimate, not a measurement.
Each one has a ±, for example `4.2 ± 0.3 W`. The agent only takes samples, and the ± says how far chance can move the number. A longer time makes it smaller.

**How it works,** step by step through the code, with answers to common questions: [docs/how-it-works.md](docs/how-it-works.md).

> Status (2026-12-26): everything below works and is tested in CI on Linux, with made-up ("mock") watts. No result from real RAPL and PMU hardware (the Victus) is in this repository yet: `sudo scripts/victus.sh`. Plan: `PLAN.md`; shared state: `STATE.md`; each machine's log: `state/`.

## Quickstart

On Linux 5.10+ with RAPL and a hardware PMU (the agent runs as root):

```sh
make build demo loadgen
sudo bin/ecobpf doctor                     # one line per check, then a summary line
sudo bin/ecobpf calibrate                  # 30 s idle baseline -> root's ~/.config/ecobpf/calibration.json
sudo bin/ecobpf serve &                    # API + dashboard on http://127.0.0.1:7070/
bin/oncampus &                             # demo college portal on http://127.0.0.1:8080/
bin/loadgen -duration 5m &                 # fake students and a teacher
```

Open `http://127.0.0.1:7070/`. The first page follows the energy from the processor into programs, requests and functions, and says in one sentence which function uses the most:

![The first page: the power of the last five minutes runs on into On Campus, its Search requests and search.rankNaive](docs/screenshots/s47/now.png)

_A made-up server with mock watts. More pictures: `docs/screenshots/s47/`._

The other pages: What if (drag a function's cost down and see the gap), History (what was unusual in the last day), Compare (two times, two versions or a range of commits), Programs, Sites (which page of which site uses the energy, see [Energy per site and page](#energy-per-site-and-page)), Stacks and Functions. `p` starts a presentation, `/` finds a function. On Campus's Staff Room (admin / admin, or click the crest 5 times) switches function versions and races them on joules per request. With 4 runs each, both versions take turns (A B B A), and one wins only if each of its runs needed less than every run of the other.

On a Mac (no eBPF, no RAPL), the same pages run on mock energy and a made-up workload:

```sh
make dev                                   # binaries in $TMPDIR/ecobpf-dev (outside ~/Desktop)
cd "$TMPDIR/ecobpf-dev"
./ecobpf serve -mock-watts 15.6 -idle-watts 3.6 -mock-workload campus -history history &   # a made-up college server, mock watts
./oncampus & ./loadgen -duration 5m &
```

## In the terminal

`ecobpf tui` shows the watts of a running agent and the functions behind them, new every second. It needs no root, and it works over SSH, on a server without a browser (`ssh -t HOST ecobpf tui`):

```
 EcoBPF  demo                                              MOCK watts, not real
 6.7 W above idle now   10.3 W in all, idle is 3.6 W

    8 W  ▃▃▃▃▂▂▁▁▁▁▂▂▃▃▃▂▂▂▂▂▃▃▃▄▄▄▃▃▃▂▃▃▃▃▃▃▃▂▂▁▁▁▂▂▂▂▂▂▂▁▁▂▂▃▃▃▄▃▃▃▃▃▃▃▄▄▄▄▃▃
         ██████████████████████████████████████████████████████████████████████
         ██████████████████████████████████████████████████████████████████████
    0 W  ██████████████████████████████████████████████████████████████████████
         70 s before                                                        now

 ESTIMATED watts per function, last 10 s                                  6.9 W
     W         share            program         function
  0.87 ± 0.06  12.7%  ████████  oncampus        lib._sqlite3VdbeExec
  0.79 ± 0.06  11.6%  ███████▍  oncampus        blowfish.encryptBlock
  0.56 ± 0.05   8.2%  █████▎    caddy           [kernel]
  4.68                                          84 more functions
 q quits   space pauses   s services   p pages                         21:54:30
```

`s` lists services and containers instead, `p` the pages of Go web servers (with `serve -requests`), and `f` functions again. A taller window shows more of them. `-comm caddy` shows only one program's, `-window 1m` averages over a longer time. When the agent stops, it says so and goes on when the agent is back. Without a UTF-8 locale it draws with plain letters, and `NO_COLOR=1` turns the color off.

Without a running agent, `sudo ecobpf energy` prints a table every second, as plain lines. `-endpoints` shows the request handlers of Go web servers and the methods of gRPC servers instead of functions. `-sort total` puts the functions first that use the most together with all that they call. `-by program` makes one row for all processes with the same name: a build runs hundreds of compilers, and nginx has a worker for each CPU. `-kernel-detail` names the kernel's functions too, which are one row `[kernel]` otherwise.

## Install as a service

On a server with systemd, one command installs the agent, starts it and starts it again at every boot. It is one file with nothing else to install, so it can be copied there from another machine (`make cross` writes `bin/ecobpf-linux-amd64`).

```sh
sudo ./ecobpf install                      # measures the idle baseline for 30 s first: keep the server quiet
sudo ./ecobpf install -idle-watts 4.2      # or give the baseline yourself
sudo ./ecobpf install -mock-watts 20       # no RAPL (most VMs): real functions, made-up watts
sudo ecobpf uninstall                      # stops it and removes everything it wrote
```

`install` takes the same flags as `ecobpf serve` and saves them in `/etc/ecobpf/config.json`. The dashboard listens on `127.0.0.1:7070` only; to open it from your own machine, use `ssh -L 7070:127.0.0.1:7070 <server>`. It answers only to `localhost` and to addresses then, so no web page can read it through a name of its own; a proxy in front of it has to send `Host: localhost`. Running `install` again updates the program and keeps the settings. On Red Hat and its relatives, `sudo` doesn't look in `/usr/local/bin`: there it is `sudo /usr/local/bin/ecobpf` instead of `sudo ecobpf`.

**On a server that is never quiet,** 30 seconds of any time are too high for an idle baseline, and then every function gets too little. Let the agent record for a day or a week, and take the quietest minute of that time:

```sh
sudo ecobpf calibrate -recorded 168h -out /etc/ecobpf/calibration.json
sudo systemctl restart ecobpf
```

The server may have worked in that minute too, so its real idle power can be a bit lower still.

On a laptop it goes on by itself after a sleep. The seconds around the sleep are left out, because nothing can say who used that energy. Watts are joules by the time that was recorded, and the curves in the dashboard have a gap there. If the computer's clock is set while the agent runs, the times of everything it has recorded since its start move along.

The agent is root and reads the file of every program that runs, also of those that nobody should trust. So it believes nothing in them. It reads only regular files, and never more than 256 MB of one. A file that asks for more gets no function names. What a program shows the agent as its file counts for that program alone, and names are cut and cleaned before a terminal sees them. What a function is called is still up to the program that has it.

## Energy per container, pod and service

```sh
ecobpf services                # what each one used in the last 10 s; -window 5m looks further back
```

It lists systemd services, Docker and Podman containers, and Kubernetes pods by name, each with all its processes. There is nothing to set up: the names come from files that are on the machine anyway. If a container ends within a second or so, its name can be missing, and its energy is in the row `[unknown]`.

In the API, `/services` has these rows, and `/functions`, `/processes` and `/endpoints` name the service of each of theirs. `service=NAME` shows only one. Every answer also names the machine (`node`): by its host name, or as `serve -node NAME` says.

## Energy per site and page

Caddy, or any other web server written in Go, can answer for several sites. This splits its energy among them, without a change to the server:

```sh
sudo ecobpf serve -requests    # or: sudo ecobpf install -requests
ecobpf requests                # each page of each server
ecobpf requests -comm caddy -sites
```

```
caddy (pid 3115, hosted-compute-agent.service) used 68.8 J in 10 s above idle, for 44283 requests. ESTIMATED per page:
      J     ±     %  requests  mJ each
  52.33  2.44  76.1     34755      1.5  GET docs.localhost:8081/timetable/{id}
   5.12  0.94   7.4      8778      0.6  GET shop.localhost:8081/
   0.18  0.20   0.3       154      1.2  GET 127.0.0.1:8081/attendance
   0.13  0.17   0.2       264      0.5  GET 127.0.0.1:8081/search
   0.18        0.3                     4 more pages (-n 8)
  10.87        15.8                     for no page in particular, such as garbage collection
```

This is a cloud machine with **mock watts**, so the shares mean something and the joules don't. `shop.localhost` and `127.0.0.1` run through the same functions of Caddy, so the list of functions can't tell them apart.

The dashboard draws the same on its page **Sites**. Every page is a block, as wide as it is asked for and as high as one request costs, so its area is what it uses. Click a block or a site to look closer, or take the list:

![The page Sites: the search of campus.example is asked for less often than the start page, but one request costs 16 times as much, so its block is the biggest](docs/screenshots/s49/sites.png)

_A made-up server with mock watts. More pictures: `docs/screenshots/s49/`._

A page is a method, a host and a path. Numbers in a path become `{id}`, so `/timetable/101` and `/timetable/102` are one page. So do parts with more than 32 characters, which are often keys. This happens before anything leaves the kernel; query strings, headers and bodies are never read.

Know this before you switch it on:
- **It puts a probe into every running program with Go's `net/http`**: the kernel stops the program for a moment at the start of each request. On two cloud machines that cost 4 and 15 µs per request, so 1,000 requests a second take 0.4 to 1.5% of one core. The probes are gone when the agent stops.
- Whoever can open the API can see which hosts and paths are asked for. The history on disk keeps them too.
- One request alone has no number. It works for a page that is asked for again and again.
- What belongs to no page is in a line of its own: garbage collection, and work that a handler starts in the background. `ecobpf ghosts` names that work.
- It works for Go 1.17 to 1.27, over HTTP/1.1 and HTTP/2. HTTP/3 is not covered. For another Go version, and for the few servers whose compiler merged the watched function into its caller (it can when it gets a profile, "PGO"), `serve` prints a warning and shows no pages for that program. Servers in other languages, such as nginx, are not split.

### Before or after the answer?

A page can use energy when its visitor already has the answer. The X-ray shows when the requests for a page use theirs:

```sh
sudo ecobpf serve -xray        # -requests, and a second probe where an answer ends
ecobpf xray /search            # or: ecobpf xray -window 1m "GET shop.example/search"
```

```
GET 127.0.0.1:8080/search on oncampus (pid 2872, hosted-compute-agent.service)
The average of 2000 requests in 20 s, ESTIMATED from 1192 samples:

  BEFORE THE ANSWER  130.42 ± 6.48 mJ
      0 to 0.1 ms  14.32  ████████░░░░
    0.1 to 0.2 ms  32.33  █████████░░░░░░░░░░░░░░░░░
    0.2 to 0.4 ms  48.99  █████████████░░░░░░░░░░░░░░░░░░░░░░░░░░░
    0.4 to 0.8 ms  29.81  █████░░░░░░░░░░░░░░░░░░░
    0.8 to 1.6 ms   4.96  █░░░
    ░ 58.39 ± 5.56  search.prefetchGuess, started by search.rankPrefetch
    █ 31.97 ± 4.51  web.(*Server).render
    ░ 18.38 ± 3.34  Go's garbage collector
    ░  4.76 ± 1.77  Go's scheduler and the rest of its runtime
    █  4.11 ± 1.73  web.init.func2
    ░  3.44 ± 1.62  code without names
    █  2.38 ± 1.31  HTTP handling
       6.99         14 more, under 1% each

  AFTER THE ANSWER  54.23 ± 5.36 mJ
        0 to 0.1 ms  17.86  █░░░░░░░░░░░░░░
      0.1 to 0.2 ms   9.12  ░░░░░░░
      0.2 to 0.4 ms  11.37  ░░░░░░░░░
      0.4 to 0.8 ms   8.47  ░░░░░░░
      0.8 to 1.6 ms   0.32  ░
      1.6 to 3.2 ms   0.00
      3.2 to 6.4 ms   0.34  ░
     6.4 to 12.8 ms   6.67  ████░
    12.8 to 25.6 ms   0.07  █
    ░ 25.07 ± 3.96  search.prefetchGuess, started by search.rankPrefetch
    ░ 15.46 ± 3.15  Go's garbage collector
    ░  5.99 ± 1.92  Go's scheduler and the rest of its runtime
    █  5.34 ± 1.87  HTTP handling
       2.37         5 more, under 1% each

  14% of all this is its own work after the answer: mostly search.prefetchGuess.

█ ran on the goroutine that answers the request, ░ on other goroutines of the server. ░ is for the
page that runs the function that started it. If the names don't show that, or several pages run it,
EcoBPF only knows which request was the last one: with many at once, it can be work for another one.
Note: the energy source is mock (-mock-watts). These are not real joules.
```

This is the demo app with its version Prefetch, on a cloud machine with **mock watts**: with every search, it also guesses the next eight and throws those answers away. Its version Optimized doesn't, and there the line at the end says "Hardly anything of its own runs after the answer."

If people ask for other pages too, there can be a third part, "BEFORE OR AFTER, WHILE OTHER REQUESTS RAN": this page started the work, but it isn't known whether the answer was out by then.

Every row is a step of time, as long as all the rows above it together. `█` is the energy that `ecobpf requests` shows for the page.

- **It is an average of many requests.** One alone gets hardly any samples.
- **`░` is lined up by time alone.** Nothing says for which request a pool of goroutines or the garbage collector works. EcoBPF only knows which request was the last one that began or was answered in that server. On a busy server that can be a different one, even for another page.
- The second probe cost 3 to 7 µs per request on the cloud's machines. Without `-xray` it isn't there.
- What `ecobpf requests` can't split, this can't either. A few more servers that were built with a profile (PGO) get no X-ray, and `serve` says so.

## Several servers: Prometheus

Every agent has a page for [Prometheus](https://prometheus.io) at `/metrics`: joules per service, program, function and request handler, as counters. One Prometheus that reads all your servers shows them side by side. Every row says which machine it is from (`node`) and whether the watts are real (`source` is `package-0`, or `mock`).

The agent only answers on its own machine. This lets a Prometheus on another machine read the metrics, and nothing else:

```sh
sudo ecobpf serve -metrics-addr :9464      # works with `ecobpf install` too
```
```yaml
# prometheus.yml
scrape_configs:
  - job_name: ecobpf
    static_configs:
      - targets: ["server1:9464", "server2:9464"]
```

Joules per second are watts, so these are good questions to start with:

```
sum by (node, source) (rate(ecobpf_active_joules_total[5m]))                # watts above idle, per machine
topk(10, sum by (node, service) (rate(ecobpf_service_joules_total[5m])))    # the services that use the most

# With `serve -requests`: joules per request, for each page of the Go web servers
sum by (comm, site, path) (rate(ecobpf_page_joules_total{site!~"\\[.*"}[5m]))
  / (sum by (comm, site, path) (rate(ecobpf_page_requests_total[5m])) > 0)
```

Prometheus keeps everything it ever saw a name for, so the page names only the 50 services, programs, functions, endpoints and pages that use the most (`-metrics-top`). It picks them once a minute. The rest is in the row `[other]`, so the sums are still complete.

### A page for Grafana

[deploy/grafana.json](deploy/grafana.json) is a ready page for [Grafana](https://grafana.com): the power of every machine, and the services, functions and request handlers that use the most energy.

![Two machines on one page: their power over time, and lists of the services, functions and request handlers that use the most energy](docs/screenshots/s31/grafana.png)

_Two made-up machines with mock watts._

In Grafana, choose Dashboards, New, Import, and give it the file. Then pick your Prometheus at the top left. Drag over a spike in the first graph, and the lists show who used the energy in that time. Behind each machine's name is RAPL for real watts or MOCK for made-up ones. It was tried with Grafana 13.4 and Prometheus 3.

## On Kubernetes

[deploy/kubernetes.yaml](deploy/kubernetes.yaml) runs the agent on every node. The image is not published yet, so build it and give it to your nodes:

```sh
make image                                              # ecobpf:dev, with Docker. With Podman: make image DOCKER="sudo podman"
docker save ecobpf:dev | sudo k3s ctr images import -   # on k3s. Otherwise push it to your registry and put its name in the file
kubectl apply -f deploy/kubernetes.yaml
kubectl -n ecobpf port-forward ds/ecobpf 7070:7070      # then `ecobpf services`, and the dashboard on http://127.0.0.1:7070
```

Pods show up as `namespace/name`, with all their containers. Prometheus finds `/metrics` on port 9464 of each agent. Everything else stays inside the agent's own pod. The history is on the node, so it survives a new version of the agent.

The container is privileged: it reads the energy counter and other programs' files, and it loads an eBPF program into the kernel. It asks Kubernetes for nothing.

Every machine has its own idle baseline. Measure it while a node is quiet, then restart that agent:

```sh
kubectl -n ecobpf exec POD -- /ecobpf calibrate -out /etc/ecobpf/calibration.json
kubectl -n ecobpf delete pod POD
```

Most rented virtual machines have no RAPL, and the agent stops there with an error. To try it anyway, with real functions and made-up watts, add `- -mock-watts=20` to `args` in the file.

## What changed?

Record a running agent before and after a change, then compare the two files. Neither command needs root.

```sh
ecobpf record before.json                  # the next 20 s; keep the load running
# ... deploy the change, start the same load again ...
ecobpf record after.json
ecobpf compare -comm oncampus -svg diff.svg before.json after.json
```

On Campus's search, Naive against Optimized (cloud, mock watts, `-rps 399,4074`, some smaller changes left out here):

```
oncampus: 59.13 mJ per request before, 4.92 mJ per request after. That is 92% less.

 CHANGE     ±  BEFORE  AFTER  mJ per request, ESTIMATED
 -23.97  1.29   23.97      -  search.Tokenize, called by search.rankNaive
 -20.82  0.75   20.82      -  search.rankNaive, called by web.(*Server).search
  -7.08  0.66    7.58   0.50  runtime.gcBgMarkWorker (Go's garbage collector)
   ...
  +0.29  0.04       -   0.29  search.rankOptimized, called by web.(*Server).search
  -0.21  0.49    4.02   3.80  25 other functions
 -54.21  2.17   59.13   4.92  total
```

- The ± has two reasons: the agent only takes samples, and a load changes all the time. For the second one, each recording is cut into ten parts. A change that is smaller than its ± is counted in "other functions".
- The lines add up to the total. A line is a function of your own code with the library code it calls, or work of the Go runtime.
- If the two runs did not serve the same load, add `-rps BEFORE,AFTER`, the requests per second your load generator printed.
- `diff.svg` holds both runs as flamegraphs with the same scale: green uses less, red uses more, grey is about the same.
- A load that comes and goes has a large ±. A longer recording (`-for 60s`) makes it smaller.
- No ± can know that there were other requests in the second recording. Record twice before you trust a small change.

## Which commit did it?

The app uses more energy than a month ago, and nobody knows since when. `scripts/blame.py` builds On Campus at every commit of a range, gives each version the same requests five times, and compares it with the version before:

```sh
make build loadgen
scripts/blame.py HEAD~10..HEAD                                   # with the agent running; about 15 minutes for 10 commits
scripts/blame.py -again blame.json                               # the same answer again, from the log
scripts/blame.py -again blame.json -function search.rankNaive    # for one function
```

Ten commits made for this test, one of which wastes energy (cloud, mock watts, some lines left out here):

```
COMMIT    mJ/REQUEST, ESTIMATED    CHANGE                  SUBJECT
45b0ea3   103.97 (101.52 to 111.67) -1%     about the same  search: count the words of a document in a function of its own
3cffeea   104.64 (102.18 to 109.05) +1%     about the same  attendance: a clearer message for students who are not in the course
1b00d70   140.92 (140.35 to 144.48) +35%    MORE            auth: keep only a hash of each session token
          +36.46 mJ  auth.(*Sessions).Get, called by web.(*Server).user
322cef6   144.66 (139.87 to 146.11) +3%     about the same  web: at most 200 letters in a search

1 of 10 commits uses more energy:
  1b00d70 auth: keep only a hash of each session token
```

A commit is blamed if functions clearly use more with it: more in each of its runs than in any run of the version before, and together at least 5% of what a request costs. Code that only moved to another function is not blamed. Go puts small functions into the ones that call them, so a new small function shows up as its caller, like here. The script can't see a change in something that the requests (`-mix`) hardly use.

For another server, say how to build it, how to start it, and what sends it requests. `$PROGRAM` is the file that the build makes, `$PORT` is where the server has to listen, and `$DATA` is an empty folder for it. Every version must get the same requests at the same rate:

```sh
scripts/blame.py -repo ~/shop -rate 40 -build 'go build -o "$PROGRAM" ./cmd/shop' \
  -start '"$PROGRAM" -listen 127.0.0.1:$PORT' -load 'hey -z 1h -c 4 -q 10 http://127.0.0.1:$PORT/products' v1.4..v1.5
```

### On every pull request

GitHub runs `scripts/prcheck.py` on each pull request of this repository. It builds On Campus before and after the change, gives both the same requests five times, and fails if functions clearly need more **processor time**. GitHub's machines have no energy counter, so it can't compare joules. The page of the check names the functions:

> On Campus needs **more** processor time with this change: 13.49 ms per request, before 10.07 ms (+34%).
>
> | ms per request | function |
> |---:|---|
> | +3.36 | `auth.(*Sessions).Get`, called by `web.(*Server).user` |
> | +0.13 | `auth.(*Sessions).Start`, called by `web.(*Server).login` |

_From a test: this change hashes the session token on every page view._

A change that only touches text gives the same program, so it passes at once. A pull request from a fork never runs, because the check starts the code it is given.

## Ghost joules

Energy a server uses, but no user ever gets something for it. `ecobpf ghosts` shows what a server spends outside its requests, and lists the part that is its own background work. It needs no root.

```sh
ecobpf ghosts                              # the last 10 s of a running agent
ecobpf ghosts -file before.json            # or a recorded run
```

On Campus with a wasteful version of every feature (cloud, mock watts):

```
oncampus: 297.1 J in 15 s, ESTIMATED. 31% in requests, 69% outside:
  62.1%  184.40 J  its own background work
   5.2%   15.30 J  Go's garbage collector
   ...
Ghost joules? Its own background work:
  40.6%  120.53 J  auth.checkOnCore, started by auth.checkEveryCore (estimate; candidate, not proven)
   7.8%   23.14 J  report.rebuildCourse, started by report.buildRebuildAll (estimate; candidate, not proven)
   ...
```

A candidate is a question, not a verdict: a stack can't show whether somebody needs the result. To find out, record the program with and without it and compare. It works for servers written in Go: `net/http`, the web frameworks Gin, Echo, chi, gorilla/mux, httprouter, Fiber and Connect, gRPC, and Caddy.

## What if?

Is a function worth the work? `ecobpf whatif` predicts what a cheaper version would save, before anybody writes it:

```sh
ecobpf whatif search.rankNaive 90                      # 90% cheaper, the last 10 s of a running agent
ecobpf whatif -file before.json search.rankNaive 90    # or a recorded run
ecobpf whatif search.rankNaive 50 web.render 20        # two functions, each with its own percentage
```

```
PREDICTION: if search.rankNaive and everything it calls got 90% cheaper, oncampus would use 160.47 J less in 12 s for the same work (13.37 W).

     NOW   THEN  CHANGE  joules in 12 s, PREDICTED
  178.30  17.83  -90.0%  search.rankNaive
  233.82  73.35  -68.6%  oncampus
  240.02  79.55  -66.9%  the whole CPU, idle included
```

It is arithmetic on a profile: that part of the function's joules goes away, and nothing else changes. In reality more changes, such as less garbage to collect or another clock speed, so only a run with the change proves it.

## What was that spike?

The service also saves every interval on disk, in `/var/lib/ecobpf`. `ecobpf serve` does it with `-history FOLDER`. So you can still ask hours later, and after a restart:

```sh
ecobpf history                                   # the last 24 h: the minutes far above the usual power, and the program and function behind each
ecobpf record -from 07:34 -for 1m spike.json     # any time in the past, for compare, whatif and ghosts
ecobpf requests -from 07:34 -window 1m           # the pages that were asked for, with `serve -requests`
```

The folder never grows above `-history-mb` (500 MB): the oldest minutes go first. It also stops growing if less than 1 GB is free on the disk (on a small disk, 5%), so that EcoBPF never fills up a server. A crash loses at most the last minute. In the API, `/functions`, `/processes`, `/flame`, `/endpoints`, `/requests` and `/intervals` take `from` and `to` (such as `2027-02-13T09:30:00Z`) in place of `window`.

## What doesn't belong here?

A hidden crypto miner has to use a lot of power for a long time, and that is hard to hide from a tool that splits up the power. `ecobpf odd` compares the programs of the last days with those from before (it needs the history above):

```sh
ecobpf odd                 # checks the newer half of what is saved, at most a week
ecobpf odd -window 24h     # or a time of your choice; everything saved before it shows what is normal
```

```
updaterd: 14.2 W for 5h12m, since 2027-01-20 03:10, still running
  file       /tmp/.cache/updaterd
  service    cron.service
  mostly in  main.hot
```

It lists a program that ran for at least 10 minutes and used at least 5% of the usual power, if it hardly ran before. More visitors for the same programs are not odd (`ecobpf history` shows those). A program is its name and its file, so a miner that calls itself `postgres` is still found. Numbers in the path may change, as they do with a new version.

Some limits: your own new software is listed too. A miner that ran from the start looks normal. One inside another program is not found: a bad library, or a script, because every Python script is just `python3` here. It is no virus scanner.

## Try a fix first

Lab mode answers "would this change save energy?" before you merge it. It works for On Campus, the demo app. It builds the app twice, with and without a patch, and gives both the same load:

```sh
make lab
git diff demo/app > fix.patch                      # or any patch file
bin/ecobpf-lab -mix search=1 -rate 40 fix.patch    # needs a running agent, and no root
```

First it looks at 14 pages of both copies. It asks for all of them at once, for each one four times, because people do that too. Then it looks again, once more after a student has checked in, and once more after a teacher has saved a roll call. It rejects a patch that:

- still shows the old data after the check-in or the roll call,
- gives different answers to people who ask at the same time, or shows one student the page of another,
- crashes, or needs more than 10 seconds for a page.

A page that is different from the start can be what you want, so that is only a warning.

Then it prints the estimated joules per request of both copies. For a small difference, add `-runs 5`: it runs each copy five times and says whether the difference can be chance.

Read a patch yourself before you merge it. Fourteen pages and two changes don't show every mistake, and a missing lock shows itself only now and then.

Nobody has checked the code in a patch, so both copies are built and run in a sandbox. They can't open network connections or other files, and they have limits on time and memory. A patch that never ends is stopped. The sandbox needs Linux 5.13 or newer on x86-64, with Landlock (Ubuntu 22.04 and 24.04 have it on). It is made for mistakes, not for an attacker: don't use it for a patch from someone you don't trust.

A patch may only change Go files in `demo/app`. On Campus runs its default versions here (for search, "Naive"). To change another version, say which one shall run, for example `-versions search=cached`.

### Let a model suggest the fix

A language model on your own computer can write the patch:

```sh
bin/ecobpf-lab -suggest search.rankNaive
```

It uses [Ollama](https://ollama.com) and a model that you have already: `qwen2.5:7b`, or another one with `-model`. It downloads none. First it loads On Campus and looks at where the energy goes. Then it shows you the question for the model, and sends it after your yes. Nothing leaves the computer. The model takes about 5 GB of memory, and only while it answers.

Lab mode then tries the patch out like any other, and here a page that is different from the start is a mistake too. If the patch doesn't build or lab mode rejects it, the model hears why and may try again (`-tries`). At the end you see the estimated joules per request before and after, also when the suggestion does not help. The patch is in `suggestion.patch`. Read it before you use it, because a small model makes mistakes. Its first patch for the college report kept the attendance in memory for good, so the report stayed old after the next check-in. Lab mode rejects that one now.

A Mac can ask the model but can't run lab mode. There it writes the patch, and you try it out on a Linux machine. Or let that machine ask the model on the Mac: log in with `ssh -R 11434:127.0.0.1:11434 …` and run the command above there.

## Names for Redis, Postgres and other packages

Go programs bring their function names along. Distributions strip them from most others, and then you see `[unknown] postgres+0x3582c0`: the file, and where the function begins in it. The names are in separate debug files. This gets them from the distribution's own server and puts them where the agent looks (`/usr/lib/debug`):

```sh
sudo scripts/debugfiles.sh /usr/bin/redis-server /usr/lib/postgresql/16/bin/postgres
sudo systemctl restart ecobpf
```

For the names in the C library, add `/usr/lib/x86_64-linux-gnu/libc.so.6`. Debug packages (`-dbgsym` on Debian and Ubuntu, `-debuginfo` on Fedora) work too, if they are of exactly the installed version. Callers need frame pointers, which Ubuntu's packages have since 24.04.

Programs that end within a moment, such as a compiler or `grep`, have names too: the kernel reports every program that starts, loads code or ends, so EcoBPF still knows them when it counts. Only one that ends in a container can miss its function names, if nothing else there uses the same files.

## Build

Needs Go (see `go.mod` for the version).

```sh
make build   # bin/ecobpf for this machine
make test    # unit tests
make check   # fmt, vet, tests, cross-builds for linux/amd64 and darwin
```

`bin/ecobpf` is one file that needs no other, so a copy also starts on a server with an older Linux than the one that built it.

Running the agent needs Linux with eBPF and BTF, RAPL and a hardware PMU, as root. Development works on macOS with mocks. `ecobpf doctor` tries all of it on a machine and says what is missing. In the cloud, with mock watts, everything ran on these systems, most of them as the server images that their makers offer:

| Linux | Kernel |
|---|---|
| RHEL 8 and 9 (here: Rocky Linux, with SELinux) | 4.18 and 5.14, with the eBPF of newer ones |
| Debian 11, 12 and 13 | 5.10, 6.1, 6.12 |
| Ubuntu 22.04 and 24.04 | 5.15, 6.8 and newer |
| openSUSE Leap 15.6, AlmaLinux 10 | 6.4, 6.12 |
| Amazon Linux 2 and 2023 | 5.10, 6.1 |
| Fedora 45 (with SELinux), Arch, Alpine (December 2026) | 7.2, 7.3 |

Ubuntu 20.04 (5.4) runs it without `-requests` and `-xray`. `install` and `uninstall` worked with systemd 219 to 263. The agent needs about 50 MB of memory, and the kernel 17 MB for its tables (more from 21 processors on: 67 MB for 64).

## Config file

Every command reads `$XDG_CONFIG_HOME/ecobpf/config.json` (default `~/.config/ecobpf/config.json`) if it exists, or the file given with `-config`.
It holds one object per command, with flag names as keys. Flags given on the command line win; an unknown command or flag is an error.

```json
{
  "serve":  {"interval": "1s", "max-watts": 120, "addr": "127.0.0.1:7070", "keep": 600, "calibration": "/etc/ecobpf/calibration.json"},
  "energy": {"interval": "500ms", "n": 20}
}
```

Under `sudo`, `~` is usually root's home.

## Layout

| Path | Purpose |
|---|---|
| `cmd/ecobpf/` | CLI: `power`, `calibrate`, `top`, `energy`, `serve`, `tui`, `services`, `requests`, `xray`, `history`, `odd`, `record`, `compare`, `ghosts`, `whatif`, `doctor`, `install`, `uninstall` |
| `internal/rapl/` | Energy sources (sysfs RAPL, mock) and wraparound |
| `internal/bpf/` | eBPF sampler program and generated bindings |
| `internal/sampler/` | Linux loader plus a stub for other OSes |
| `internal/gohttp/` | Go web servers: where their memory says which request is running, and where an answer is out |
| `internal/symbol/` | Address to function name (ELF, Go pclntab) |
| `internal/proclog/` | Which programs ran, with their names and files, also after they have ended |
| `internal/doctor/` | Hardware and permission checks behind `ecobpf doctor` |
| `internal/attrib/` | Pure attribution engine |
| `internal/chance/` | The ± of a number: how far chance can move it, from its samples |
| `internal/energy/` | One interval: RAPL delta + samples → joules per function (shared by `energy` and `serve`) |
| `internal/endpoint/` | Joules per endpoint: the request handler frame in each sampled stack (Go net/http and web frameworks; gRPC by method; Caddy by module) |
| `internal/owner/` | Which of the program's own functions a stack belongs to, by its function names |
| `internal/compare/` | What changed between two recorded runs: the pure comparison, the list, the SVG |
| `internal/service/` | The container, pod or systemd service a process belongs to |
| `internal/ghost/` | Energy outside requests: Go's own work, and the program's background work (candidates for waste) |
| `internal/whatif/` | Predicts what a cheaper function would save |
| `cmd/ecobpf-lab/`, `internal/lab/` | Lab mode: builds a patched copy of On Campus and races it against the original |
| `internal/sandbox/` | Runs a program without network, other files or endless time (Linux; no root needed) |
| `internal/spike/` | The saved minutes that used far more power than usual, and the function behind each |
| `internal/fingerprint/` | Which programs normally run here, and which one doesn't belong |
| `internal/top/`, `internal/calibrate/` | `top`'s aggregation; the idle baseline |
| `internal/export/` | Ring buffer of intervals, window sums, `/api/v1` HTTP handler (`ecobpf serve`) |
| `internal/install/` | The agent as a systemd service: the unit file, installing and removing |
| `internal/config/` | Config file: one JSON section per command, keys are flag names |
| `internal/tui/` | The live view in the terminal (`ecobpf tui`), written by hand |
| `internal/api/` | `/api/v1` wire types and a read-only Go client (standard library only) |
| `deploy/` | The container image, and the agent on Kubernetes |
| `demo/` | On Campus demo app (with the Staff Room), load generator, busyloop (a known 70/30 split, or `-spread`: work that never changes, to check the ±) |
| `web/` | Dashboard |
| `scripts/` | `doctor.sh` (doctor plus machine context), `debugfiles.sh` (function names of installed programs), `blame.py` (which commit made a server use more energy), `demo.py` (a busy server for the demo in `docs/demo.md`, and a rehearsal of the whole demo), `victus.sh` (one-shot hardware run of the Victus tasks) |
| `state/`, `victus/` | Two-machine handoff: each machine's log, decisions, backlog; Victus task files and raw results |
