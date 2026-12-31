# How EcoBPF works

A guide through the code, for everybody who has to explain it. What each command does is in `README.md`. Why something was decided is in `state/decisions.md`.

## In five sentences

1. The processor counts the energy that it uses (RAPL), but only as one number for the whole chip.
2. The processor also counts CPU cycles, and 99 times a second on every CPU, EcoBPF writes down which program is running, in which function, and how many cycles have passed since the last look.
3. Once a second, it takes the energy of that second, removes what the chip needs when idle, and splits the rest by cycles: a function with 30% of the cycles gets 30% of the energy.
4. No program has to be changed, restarted or prepared for it.
5. So the sum is what the hardware counted, and each part of it is an **estimate**.

## The way of one second

```
CPU cycles, every CPU ── 99 looks a second ──▶ sampler.bpf.c ──▶ counts, stacks ──┐
                                               (in the kernel)   (two maps)       │ once a second
RAPL's energy counter ────────────────────────────────────────────────────────────┤
                                                                                  ▼
                       table, JSON, API, dashboard ◀── Report ◀── attrib ◀── pipeline.next
```

1. **A look.** After a certain number of cycles, the processor interrupts what it is doing. The kernel runs `on_sample` (`internal/bpf/sampler.bpf.c`), which adds two numbers to a map: the cycles since the last look, and 1. The key says who it was: thread, process, cgroup, and the two stacks (the program's own and the kernel's). Nothing is sent to the agent at that moment, so a look is cheap.
2. **Once a second,** `pipeline.next` (`cmd/ecobpf/pipeline.go`) reads the energy counter and right after it empties the map, so both cover the same second.
   - `internal/rapl/meter.go` turns two readings of the counter into joules. It knows that the counter starts again at 0 when it is full, and it refuses numbers that can't be right, such as after a sleep.
   - `internal/sampler/loader_linux.go` reads the map and swaps each stack's number for its addresses.
3. **Addresses become names** (`internal/symbol`). `/proc/<pid>/maps` says which file an address belongs to. The file's own table says which function is at that place: `gotable.go` for Go programs, `file.go` for all others. C++ and Rust compilers pack the types into a name (`_ZN4shop6BasketIiE3sumEi`); `readable.go` and `readable_rust.go` make `shop::Basket::sum` of it again. A file without names still has a list of where each function begins, which programs need for exceptions; with it, `unnamed.go` counts everything in one function together. `internal/proclog` remembers this for programs that have ended before anybody could look.
4. **The split** (`internal/attrib/attrib.go`, `Compute`). This is the core, about 140 lines without any input or output:
   ```
   active   = energy of the chip − idle watts × time      (never below 0)
   E(stack) = active × cycles of the stack / all cycles
   ```
   The function at the end of the stack gets the energy as its own (**self**). Every function on the stack gets it in its **total**, once.
5. **The ±** (`internal/chance`). A look is like a question in a poll: with 100 answers a share of 50% can be off by 10 points, with 10,000 answers by 1.
6. **The Report** goes to whoever wants it: the table and the JSON of `ecobpf energy`, or `internal/export`, which keeps the last 300 seconds in memory, adds up any part of them, and answers on `/api/v1`. The dashboard, the terminal view, `compare`, `ghosts`, `whatif` and all others only read that API.

After every second, the agent checks its own arithmetic: the energy of all functions together has to be the active energy again (`CheckInvariant` in `internal/energy`). If it isn't, it says so.

## Words in the output

| Word | What it means |
|---|---|
| package | The energy of the whole processor chip, from RAPL. Not in it: screen, disk, fans, and usually the memory. |
| idle | What the chip uses when nothing runs. `ecobpf calibrate` takes the median of 30 quiet seconds, or on a server that is never quiet the quietest minute of the last days. |
| active | package − idle. This is what gets split. |
| self, total | self: the function was running itself. total: it, or something that it called. |
| `[kernel]` | Linux worked for the program, for example to read a file. This counts in the total of the function that asked for it. |
| `[unknown] file+0x1a2b` | A function without a name. It begins at this place in the file. The energy is right, only the name is missing. |
| `memcmp@plt` | The few steps through which a program calls a function of another library, here `memcmp`. |
| unattributed | There was energy but not a single look at a running program. |
| ± | In 19 of 20 cases, chance moves the number by less than this. |

## Who is allowed to do what

| Part | Runs as | Why |
|---|---|---|
| `ecobpf serve`, `energy`, `top` | root | The energy counter, eBPF and other people's programs can only be read by root. It listens on this computer only, unless it is told otherwise. |
| Dashboard, `tui`, `compare`, `history`, … | anybody | They read the API and can't change anything. |
| `ecobpf-lab` | not root (it refuses) | It builds and runs patches that nobody has checked, in a sandbox without a network. |
| On Campus, `loadgen` | anybody | The demo. The agent does not know them: they are normal programs to it. |

## Questions that can come in a review

**How can you know the joules of a single function?**
We can't measure them, nobody can. We measure the chip and split its energy by cycles. That is why every number of a function is called an estimate and has a ±.

**Why cycles and not time?**
A CPU that runs at 4 GHz does more work in a second than one at 1 GHz, and it needs more energy. Time would treat both the same. Each sample carries the number of cycles that it stands for (`ctx->sample_period`), so it is not simply counted as "one".

**Is a cycle always worth the same energy?**
No, and this is the largest error of the method. A cycle on a fast core costs more than on a small core of the same chip, a cycle at a high clock speed more than one at a low speed, and a cycle that calculates more than one that waits for the memory. The ± does not contain this. `ecobpf doctor` warns if the CPU has two kinds of cores.

**Then how do you know that it is right at all?**
Four checks, each against something that we did not write. `busyloop` does 70% of its work in one function and 30% in another, and `perf` has to see the same split (V5). The sum of all functions has to be RAPL's energy (V6). `turbostat` has to read the same watts (V16). And if we say that version B needs less than version A, a race of both on the whole chip has to say the same (V9, V22).

**Could version B have won a race by chance?**
In a race with one run each, yes, or because the CPU got warmer in the meantime. So both can take turns, 4 runs each, in the order A B B A A B B A: what changes slowly then costs both the same. B wins only if each of its runs needed less than every run of A. If both needed the same, chance would do that for one of them in one of 35 races.

**Why 99 times a second and not 100?**
Many things in a computer happen every hundredth of a second. With 100 looks, the agent could always look at the same moment of them. 99 keeps it out of step.

**What does the agent cost?**
Its CPU time grows with the rate. In the cloud (4 CPUs, all busy) it took about 2% of one CPU at 99 looks a second, and 3.5% next to compilers. V16 finds the numbers for the laptop, also how much slower other programs get.

**Does it see everything?**
It sees every program and the kernel, also programs in containers. Function names need programs with frame pointers: Go has them, C and Rust need a compiler flag. Without them the energy of the program is still right, but the callers are missing.

**What if a program runs for only a tenth of a second?**
It gets looked at like all others. The kernel tells the agent when a program starts and ends (`internal/proclog`), so it has its name and its functions when the second is over.

**What is new about it?**
Tools that estimate joules exist for whole processes (Kepler, Scaphandre), for Java (JoularJX), or for one program that is started under a profiler. We know of none that does it for every native function of a running system, all the time and without touching the programs. ALEA (2015) does it for small blocks of code of one program, so it has to be cited.

**Can the agent be dangerous?**
The kernel checks every eBPF program before it runs, so that it can't crash the kernel or run forever. The agent opens the files of other programs only to read them, and checks every number in them, because one of them could be made to do harm. The probes of `serve -requests` are off by default, since they stop a server for a moment at every request (4 to 15 µs in the cloud).

**What happens after a sleep, or if the clock is set?**
The second with the sleep in it is left out, because its energy belongs to nobody. If CPUs were switched off meanwhile, their counters are opened again.

**What are "ghost joules", "what if" and the X-ray?**
Three ways to read the same samples. Ghost joules (`internal/ghost`): energy that no request asked for. What if (`internal/whatif`): how much less it would be if a function needed half, which is arithmetic and called a prediction. X-ray (`serve -xray`): how much of a request's energy comes before its answer, and how much after it.

## What it can't do

- Without RAPL there are no joules: not in most virtual machines, not on Apple computers. `-mock-watts` makes up a constant power, only to try things out, and every page says so.
- One chip has one counter. On a server with two chips their energy is added up.
- The energy of the memory, the network card or a graphics card is not in it.
- Work that a program asks another one to do counts for the other one: a slow database query costs energy in the database, not in the app.
- A few samples have no stack: if two stacks get the same place in the kernel's table, the second one is lost, and its sample counts as `[unknown]` or `[kernel]`. In our trials these were 1 to 3 of 100. The agent says how many there were, and warns if they are more than 5 of 100.

## Where to start reading

1. `internal/attrib/attrib.go`: the split. Everything else brings something to it or shows what comes out.
2. `internal/bpf/sampler.bpf.c`, up to "Requests": the look.
3. `cmd/ecobpf/pipeline.go`: one second from start to end.
4. `internal/rapl/meter.go`, `internal/symbol/symbol.go`: joules, names.
5. `internal/export/window.go`: how seconds become "the last five minutes".
6. `internal/api/api.go`: every answer of the API, with what each number means.

The tests next to these files show what each part does with small numbers that can be checked by hand. `internal/attrib/attrib_test.go` is a good first one.
