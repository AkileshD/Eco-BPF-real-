# V39 — The demo of the review, twice in a row (for S26)

_Created by the Mac (2026-12-31). After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

`docs/demo.md` says what to click and what to say on 2027-02-19. `scripts/demo.py` starts the server for it, and with `check` it does the whole demo without hands: install the agent, find the slow function, look into Caddy, race the two versions, switch to the better one, remove the agent. The cloud ran it with **mock watts**. Only the laptop can show the moment that matters most: the watts of the processor fall when the better version runs.

Run it early, not only in February. What goes wrong here would go wrong in front of the jury.

```sh
make build busyloop demo loadgen
sudo bin/ecobpf calibrate             # 30 s, touch nothing (not needed if V3 has run)
sudo scripts/victus.sh V39            # about 7 minutes, charger plugged in; needs caddy (V17's file says how to get it)
```

It refuses if the agent is installed, because `uninstall` would delete what it has recorded. Wait until V28 is over.

Pass when (the script checks this), both times:
- One command installs the agent, and one removes it.
- The biggest function in the requests of the biggest program is `search.rankNaive`. The first page of the dashboard names the same one.
- Caddy's pages and its `reverse_proxy` have rows.
- Optimized wins the race with 2 runs each.
- After the switch to Optimized the whole processor uses less, by RAPL.
- `ecobpf ghosts` names the searches that Prefetch makes for nobody.

Then by hand, with the projector if there is one: the ten minutes of `docs/demo.md`, with a clock. Record the screen. That video is plan B.

Record in `state/victus.md`: the watts before and after the switch, the joules per search of both versions, and how long the talk took. Fill the `___` in `docs/demo.md` with numbers that have a log.

If the headline names another function, the load is too small for this processor or the search too fast: raise `RATE` in `scripts/demo.py`, and write down which value works.
