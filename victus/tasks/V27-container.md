# V27 — The agent in a container

_Created by the Mac for S32. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V3 (calibration) and V25. On Kubernetes the agent runs in a container. This checks on real hardware that it can still read the energy counter from there, and still names programs and functions. The cloud checked the same with **mock watts**, on a cluster of one node. No Kubernetes is needed here.

It needs Docker or Podman (see V25).
```sh
make build busyloop demo loadgen
make image DOCKER="sudo podman"            # or "sudo docker"
sudo scripts/victus.sh V27                 # under a minute
```

Pass when (the script checks all of this):
- The agent in the container reads `package-0` and finds this machine's calibration.
- The same criteria as in V25: a systemd service and another container are there by name, the sums fit, and the functions inside the container are named.

Record in `state/victus.md`: the energy of both busyloops, next to V25's numbers. The agent runs in a container here and on the machine itself there, and the two should agree.
