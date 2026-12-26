# V32 — Energy per site and page

_Created by the Mac for S34. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration) and V17 (it says how to get Caddy). With `serve -requests` the agent tells the requests of Go web servers apart, so Caddy's joules split into sites and pages without a change to Caddy. The cloud ran all of this with **mock watts**. The Victus adds real joules, real cycles, and what a probe costs on a real processor.

## 1. The numbers

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V32            # about 2 minutes
```

Caddy serves three sites for 24 s: files on `docs.localhost`, and On Campus under two names, `127.0.0.1:8081` and `shop.localhost:8081`. These two run through the same part of Caddy, so function names alone can't tell them apart. The agent looks at 10 s of that.

Pass when (the script checks this):
- All three sites have energy, and On Campus has its pages. The pages, the ones that are not listed and the energy for no page add up to the server's energy; the sites too.
- Every request is counted once: exactly 500 over HTTP/1.1 and 500 over HTTP/2.
- No number is left in a path: `/timetable/101` is `/timetable/{id}`.
- A page of On Campus has 0.97 to 1.35 times the energy of its handler in `/endpoints`. That is the same number by another way: the page also has what is around the handler, such as reading the request.

The last number is what a probe costs per request: Caddy's CPU time for the same 20,000 requests, without and with `-requests`. It ends in CHECK above 10 µs. The paper needs this number, with the kernel version next to it.

## 2. The kernel part changed, so check it again

Without `-requests`, the kernel program does what it did before, but its key has a new field.

```sh
sudo scripts/victus.sh V4 V5          # it still samples cycles, and 70/30 still comes out
```

If V31 has not run yet, V4 and V5 are needed only once for both.

## 3. For the demo

```sh
sudo bin/ecobpf serve -requests &
bin/ecobpf requests                   # each page of each server
bin/ecobpf requests -comm caddy -sites
```

Record in `state/victus.md`: Caddy's top pages with their share, the share for no page, the ratios page : handler, and what a probe costs.
