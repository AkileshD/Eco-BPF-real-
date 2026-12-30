# V36 — Programs that end within a moment

_Created by the Mac after S35 (2026-12-30). After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

A compiler or a shell command is often gone when the agent names the functions of an interval, and `/proc/<pid>` with it. So the kernel now reports every program that starts, loads code or ends (`internal/proclog`, the same records that `perf` uses). The cloud ran all of this with **mock watts**. The Victus adds real joules, and shows what it costs on a real processor.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V36            # under a minute
```

The load starts `sha256sum` for one file after the other, four at a time. Each of them runs for a few milliseconds.

Pass when (the script checks this):
- Less than 1% of the energy is of programs without a name. Before, it was up to 97% with such a load.
- The sums still add up in every interval, and the kernel lost no report.

It ends in CHECK if fewer than 200 of the programs had a sample.

## What the agent itself costs

V5 and P4 of V16 say what the agent costs. This part is new in both, so run V5 again and note the agent's share there. If V31, V32 or V35 has not run yet, V4 and V5 are needed only once for all of them.

Record in `state/victus.md`: how many programs had a name, the share of energy in functions with a name, and the agent's own share.
