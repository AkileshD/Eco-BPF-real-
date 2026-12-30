# V37 — After the laptop has slept

_Created by the Mac after S35 (2026-12-30). After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

When a computer goes to sleep, Linux can switch all CPUs but the first off, and takes their counters away for good. The agent was blind on these CPUs then, and gave all the energy to the programs on the first one, until somebody restarted it. Now it notices that and opens the counters again. The seconds that it cannot know are left out: the one with the sleep in it, and the one in which some CPUs had no counters.

The cloud showed the fault and the fix with CPUs that were switched off and on by hand. A real sleep needs the laptop.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V37            # about a minute
```

**The laptop sleeps for 10 seconds:** the screen goes dark, and the network is gone for a moment. Save your work first, plug the charger in, and leave the lid open. If it does not wake up by itself, press the power button.

Pass when (the script checks this):
- In the last five seconds, every CPU has its samples again.
- The interval with the sleep in it was left out, and no other one has far more energy than the rest.

It ends in CHECK if the laptop did not sleep. `v37-sleep.txt` says why.

Record in `state/victus.md`: which kind of sleep the laptop uses (the word in brackets in `v37-sleep.txt`), and if the counters had stopped. If it is `[s2idle]`, they probably go on by themselves, because the CPUs stay switched on. If the file also names `deep`, run it again that way, and then put the old word back:

```sh
echo deep | sudo tee /sys/power/mem_sleep
sudo scripts/victus.sh V37
echo s2idle | sudo tee /sys/power/mem_sleep
```
