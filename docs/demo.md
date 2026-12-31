# The demo of 2027-02-19

> **Drop it on a server you didn't build, and it shows which function wastes energy.**

_A draft from the Mac (2026-12-31). S26 finishes it on the Victus. Every `___` is a number that needs a log in `victus/results/` first. A number without a log is not said._

It takes about 10 minutes. `sudo scripts/demo.py check` does all of it by itself, twice in a row, and says PASS or FAIL for each step (Victus task V39).

## The day before

1. On the Victus: charger in, everything else closed, then
   ```sh
   git pull && make build demo loadgen
   sudo bin/ecobpf calibrate          # 30 s: what the laptop uses when nothing runs. Touch nothing
   sudo scripts/demo.py check         # 6 minutes. It has to end with PASS
   ```
2. Do the demo once by hand and record the screen. That video is the plan B.
3. On the Mac: `make dev && scripts/demo.py mock`. That is plan C.

## Ten minutes before

1. Charger in. Terminal 1: `sudo scripts/demo.py`. It starts the server and prints the command for step 2. Leave it alone.
2. Terminal 2, in the same folder, with big letters: type that command, but don't press Enter.
3. Browser, on the projector: one tab with the site (`http://127.0.0.1:8081/`), one with the Staff Room, logged in (admin / admin), one empty. Zoom in (Ctrl and +) as far as the Staff Room still shows its table. Bright room: click **Light** at the top right.

## The ten minutes

### 1. The question (1 minute)
**Show** the site: the notice board of a college. Click a notice, search for something.
> This laptop is a server today. Students read notices and search, a teacher pulls reports: 100 requests a second. In front of the site runs Caddy, a web server that other people wrote. The processor uses about ___ watts for all that. Which line of code uses them?

### 2. One command (1 minute)
**Press Enter** in terminal 2.
> This is the whole installation, one file. We have not changed the server, not restarted it, and told the agent nothing about it.

It says `sampler: works`, `energy: package-0` and `service: running`.

### 3. Follow the energy (2 minutes)
**Open** `http://127.0.0.1:7070/` and **press `p`**. The arrow keys turn the slides.
1. > The processor uses this many watts. That number is read from a counter in the chip. The grey part is there even when nothing runs.
2. > Most of the rest goes into one program.
3. > And in that program, into one function: `search.rankNaive`. Nobody told the agent that it exists.
4. > If it needed half, we would save this much.
5. > And this is the honest slide: only the total is read. How it is split is an estimate, by who used the processor's cycles.

**Close** the slides (Esc). **Click** `caddy` in the picture.
> We have never seen the source code of this one. It still says what the energy is for: passing requests on, packing answers.

**Click Sites.** Each block is a page, as wide as it is asked for and as high as one request costs.
> One search costs as much as ___ visits to the start page.

### 4. What is wrong with it? (1 minute)
**Click Now,** then `search.rankNaive` in the picture.
> Most of it goes into `Tokenize`: it reads every notice word by word again, for every single search. An index would do that once.

**Point at** "There is a better version". Somebody has written it already: Optimized.

### 5. Is that true? A race (3 minutes)
**In the Staff Room,** row Race: click **once** and pick **twice**, then **Start the race**. It takes a bit more than 1.5 minutes.
> The same requests for both versions. They take turns, slow, fast, fast, slow, so that a laptop that gets warmer favours nobody.

While it runs, say how it works:
> 99 times a second, the kernel notes on every CPU which function is running. It also counts the cycles since the last look. Once a second we read the energy counter and split it by these cycles. We can't measure a function, nobody can. So every number has a ±.

**Read the result out loud:** joules per search, before and after (___ and ___ mJ).
**In the dashboard, click Compare,** then "Two versions", and point at "Is it chance?".

### 6. Fix it, live (1 minute)
**In the Staff Room,** Search ranking: click **Optimized**. **Go to Now** in the dashboard and wait 10 seconds.
> Same site, same students, same answers. And this curve is the counter in the chip, not our estimate.

The curve falls, and the headline names another function.

### 7. Can you trust it? (1 minute)
A slide of our own, with numbers from `victus/results/`:

| Question | Number | Log |
|---|---|---|
| Do we see the same functions as `perf`? | ___ | V5, V16 |
| Do our watts match `turbostat`? | ___ | V16 |
| Does a race on the whole chip agree with our prediction? | ___ | V22 |
| What does the agent itself use? | ___ | V16 |

> And what it can't do: a cycle on a big core costs more than one on a small core, and we count them the same. We need a processor with an energy counter. And we have tried it on one laptop.

### 8. And it is gone (10 seconds)
**Terminal 2:** `sudo bin/ecobpf uninstall`
> Nothing is left of it. Thank you.

## If there is time, or somebody asks

| | Do | Say |
|---|---|---|
| Ghost joules | Staff Room: Search ranking → **Prefetch**. After 10 s: `bin/ecobpf ghosts -comm oncampus` | It searches ahead for students who never ask. No page is slower, so nobody would notice. |
| In the terminal | `bin/ecobpf tui` (`q` ends it) | The same over SSH, on a server without a screen. |
| Last night | Dashboard: History (it needs a few hours of recording) | It remembers. It says what was unusual, and which function did it. |

## If something goes wrong

| What you see | What to do |
|---|---|
| `install` prints an error | `sudo bin/ecobpf doctor` says what is missing. If it isn't one command away: plan B, the video. |
| "the agent is installed already" | It is from an earlier try. Skip step 2, or `sudo ecobpf uninstall` first (this deletes what it has recorded). |
| No Caddy | `sudo apt install caddy && sudo systemctl disable --now caddy`. Without it, `demo.py` starts the site alone: leave out the sentences about Caddy. |
| The headline names another function | Say its name, that is the point of the tool. Then go on with `/` and `rankNaive`. |
| The race has no winner | "Then we don't claim one." Start it again with 4 runs each, or show the last one. |
| The Victus doesn't start | Plan C on the Mac: `scripts/demo.py mock`. **Say that server and watts are made up.** The slow search runs there in minutes 5 to 9 of every ten. |

Answers to likely questions: [how-it-works.md](how-it-works.md#questions-that-can-come-in-a-review).
