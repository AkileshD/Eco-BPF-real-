# V17 — Caddy, a server we did not write

_Created by the Mac for S16. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration) and V14. S16 names the Caddy module at work in each sampled stack (`internal/endpoint`, `Caddy`), so Caddy's energy splits into `file_server`, `reverse_proxy`, `templates`, … instead of one row for every request. It was checked in the cloud on two Caddy versions with **mock watts**; the joules need the Victus. S18 repeats this with the agent installed as a service.

Get Caddy, either way (both were tried in the cloud):
```sh
sudo apt install caddy && sudo systemctl disable --now caddy     # Ubuntu's own package, linked by the system's linker
go install github.com/caddyserver/caddy/v2/cmd/caddy@v2.11.9     # or the current release; then CADDY=~/go/bin/caddy
```

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V17                                        # or: sudo CADDY=$HOME/go/bin/caddy scripts/victus.sh V17
```
It serves a 200 KB file, a template page, a fixed answer and On Campus behind a reverse proxy on `127.0.0.1:8081`, loads all four for 20 s and reads the last 10 s from the API.

Pass when (the script checks all of this):
- `/endpoints` for Caddy has a row for `file_server`, `templates`, `static_response` and `reverse_proxy`, and Σ rows + `other_j` = shown energy.
- At least 90% of Caddy's energy is on named functions (about 98% in the cloud, mock watts), and at least 90% sits under a Go root frame such as `runtime.goexit`. If it does not, the function names are shifted to a neighbour (the bug S16 found in Ubuntu's package) or stacks are cut: fix `goCodeStart` in `internal/symbol/elf.go`.
- On Campus behind the proxy still has its own rows (`web.(*Server).search`, …).
- Every interval's sum equals the active energy.

Record in `state/victus.md`: the Caddy version, its rows with their shares, the share on named functions and the share outside requests. These replace the mock-watts numbers in the paper and on the slides.

If a module shows under a long function name instead of its Caddy name, add it to `caddyNames` in `internal/endpoint/caddy.go`. A row called `caddy (routing, access log)` is Caddy's own work between modules.
