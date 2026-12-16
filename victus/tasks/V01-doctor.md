# V1 — S2 doctor

_Created by the Mac for S2. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

```sh
make doctor                       # as your user: expect rapl WARN "not readable", root WARN
sudo scripts/doctor.sh            # as root: expect every line OK (cpu vendor WARN if AMD)
```
Pass when: root sees every line OK. Record the `lscpu` vendor: it answers the Intel/AMD open item.
