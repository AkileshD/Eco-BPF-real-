# V25 — Energy per service and container

_Created by the Mac for S30. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration). The busyloop runs twice at the same time: once as a systemd service and once in a container. Both must show up by name, and the energy per service must add up to everything that ran. It was checked in the cloud with **mock watts**.

It needs Docker or Podman. If the machine has neither, Podman is the smaller one:
```sh
sudo apt install podman
```
```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V25                 # under a minute
```
Nothing is downloaded: the container's image holds only `bin/busyloop`, and it is deleted afterwards.

Pass when (the script checks all of this):
- `ecobpf-v25.service` (systemd) and `ecobpf-v25-box` (container) are both in `ecobpf services`.
- The energy of all services adds up to the active energy of the window.
- Inside the container, `main.hot` and `main.warm` still split 70:30.

Record in `state/victus.md`: the energy of both. They run the same program on one CPU each, so on this machine they should be within a few percent. If not, say so. Also look through `v25-services.txt` for a name that says nothing to you, and note it.
