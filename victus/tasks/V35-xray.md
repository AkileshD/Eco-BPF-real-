# V35 — The X-ray of a request

_Created by the Mac for S35. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration) and V32 (energy per page). With `serve -xray` the agent also knows when an answer is out, so the energy of a page splits into before its answer and after it. The cloud ran all of this with **mock watts**. The Victus adds real joules, real cycles, and what the second probe costs on a real processor.

## 1. The numbers

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V35            # about 2 minutes
```

On Campus gets 100 searches a second, first with its version Prefetch, then with Optimized. Prefetch also works on eight guesses at the next search, on other goroutines: they start while the page is still being written, and go on after it is out. Optimized does nothing like that.

Pass when (the script checks this):
- **Prefetch uses energy after its answer, and Optimized does not:** `search.prefetchGuess` is in what ran after the answer, and all its guesses together are at least 20% of what a search uses. With Optimized, less than 1% is late work of On Campus's own.
- The steps of time add up to the energy before and after the answer, and so do the kinds of work.
- What ran on the goroutine that answers is exactly the energy of `GET /search` in `/requests`, with the same number of requests.

Some energy after the answer is normal with Optimized too: Go's garbage collector, Go looking for the next work, and the goroutine that closes up and later reads the next request.

It ends in CHECK if the late part of Prefetch is below 3%. With 12 CPU threads, the eight guesses may be done before the page is written. That is a finding, no fault: note it.

The last number is what the second probe costs per request: On Campus's CPU time for the same 20,000 requests, with `-requests` and with `-xray`. It ends in CHECK above 10 µs. The paper needs this number next to V32's.

## 2. The kernel part changed, so check it again

Without `-xray`, the second probe isn't loaded and every sample's new field is 0.

```sh
sudo scripts/victus.sh V4 V5          # it still samples cycles, and 70/30 still comes out
```

If V31 or V32 has not run yet, V4 and V5 are needed only once for all of them.

## 3. For the demo

```sh
sudo bin/ecobpf serve -xray &
bin/ecobpf xray /search               # then switch the version in the Staff Room, and again
```

Record in `state/victus.md`: for both versions the millijoules of one search before and after its answer with their ±, how many searches and samples that is, and what the second probe costs.
