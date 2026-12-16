# V11 — M1 doctor RAPL discovery and config file

_Created by the Mac for M1. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

(after V1). M1 switched `doctor` from the fixed path `intel-rapl:0` to `rapl.NewSysfs`, the discovery `power` uses, and added a config file; both were tested only on fake trees and the Mac:

```sh
make build
for z in /sys/class/powercap/*/; do echo "$z $(cat $z/name)"; done   # the real zones
sudo bin/ecobpf doctor | grep rapl                                  # e.g. OK  rapl  package-0 readable (/sys/class/powercap/intel-rapl:0), max range ... uJ
sudo bin/ecobpf power -count 2 | head -3                            # the source name power uses
sudo mkdir -p /root/.config/ecobpf
echo '{"power": {"interval": "500ms"}}' | sudo tee /root/.config/ecobpf/config.json
sudo bin/ecobpf power -count 4                                      # 4 readings at 0.5 s from the config
sudo bin/ecobpf power -count 2 -interval 1s                          # the flag wins: 1 s
sudo rm /root/.config/ecobpf/config.json
```
Pass when: the doctor `rapl` line names the same package zone(s) as `power` (and as the `package-N` zones in the listing, never `psys` or an `mmio` zone), and the config interval applies under `sudo` while the flag overrides it. If `sudo` keeps your own HOME, the file goes in `~/.config/ecobpf/` instead: record which.
