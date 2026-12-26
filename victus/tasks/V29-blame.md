# V29 — Which commit wastes the energy?

_Created by the Mac for S37. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration) and V19. `scripts/blame.py` builds On Campus at each commit of a range, gives every version the same requests five times, and compares each one with the version before. It was checked in the cloud with **mock watts**, where joules only follow CPU time. This is S37 itself, so its result belongs in the paper.

Plug in, close everything else, and leave the laptop alone: it takes about 17 minutes.

```sh
make build busyloop demo loadgen
sudo env "PATH=$PATH" scripts/victus.sh V29
```

It makes a copy of the repository in `/tmp` with ten more commits (`scripts/testdata/planted/`) and removes it afterwards. Nine of them are harmless: a header, a function split in two, a new page. One hashes the session cookie 10,000 times on every request. Its message sounds like good advice: "auth: keep only a hash of each session token".

Pass when (the script checks all of this):
- That commit is blamed, and no other one.
- The biggest change in it is in `auth.(*Sessions).Get`. The commit's own function, `auth.sessionKey`, is so small that Go inlines it there, and inlined code counts for the function it is in.

If it fails, look at `v29-blame.txt`: the numbers in brackets are the lowest and highest of the five runs. If they are far apart, something else used the CPU.

**Then a real range**, from this repository's own history. Pick one that changed On Campus:

```sh
git log --oneline -- demo/app | head
sudo bin/ecobpf serve &                                      # or the installed service
scripts/blame.py -out victus/results/v29-real.json.gz FIRST..LAST
```

Record in `state/victus.md`: joules per request before and after the planted commit, how far the other nine moved (that is the noise of the method), how long it took, and what the real range showed. Commit both logs. `scripts/blame.py -again FILE` gives the same answer from a log.
