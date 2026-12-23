# V18 — The agent as a service

_Created by the Mac for S17. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3. `ecobpf install` sets the agent up as a systemd service and `ecobpf uninstall` removes it (`internal/install`, `cmd/ecobpf/install.go`). On clean cloud machines both work, also after a real reboot, but only with **mock watts** and the cpu-clock event. The Victus shows what the cloud can't: real RAPL, the hardware PMU and the 30 s idle baseline.

```sh
make build busyloop demo loadgen
sudo scripts/victus.sh V18            # leave the machine idle: it measures the idle baseline first (30 s)
```
It installs the service, checks it under a small load, kills it with `kill -9`, removes it and looks for leftovers. It refuses to run where the agent is already installed, because it would remove it.

Then keep it installed, and reboot once by hand (S18 needs it installed anyway):
```sh
sudo bin/ecobpf install -calibration ~root/.config/ecobpf/calibration.json     # V3's idle baseline, no new 30 s
sudo reboot
systemctl is-active ecobpf; curl -s http://127.0.0.1:7070/api/v1/health         # after the reboot
```

Pass when:
- The script says PASS: one command to a healthy service, on loopback only, idle baseline from `/etc/ecobpf/calibration.json`, `main.hot` named in `busyloop`, a new process after the kill, nothing left after the removal.
- The idle baseline is close to V3's (within 0.5 W). If it is higher, the machine was not idle.
- After the reboot, `is-active` says `active` and `/health` says `"status": "ok"`, with event `cycles` and source `package-0`, without anybody logging in to start it.

If the service starts before the RAPL driver is loaded, the first start fails and systemd tries again 5 s later (`journalctl -u ecobpf -b`). Write down how many tries it took.

Settings are in `/etc/ecobpf/config.json` (`sudo systemctl restart ecobpf` applies them). A newer build: `sudo bin/ecobpf install` again; it keeps the settings.
