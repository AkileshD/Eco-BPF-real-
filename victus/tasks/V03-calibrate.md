# V3 — S3 calibrate

_Created by the Mac for S3. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Close apps, wait about a minute:

```sh
sudo bin/ecobpf calibrate
sudo cat /root/.config/ecobpf/calibration.json
```
Pass when: `watts` is close to V2's idle numbers and `rejected` is 0.
