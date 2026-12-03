# VICTUS.md — running hardware checks on the Victus

The Victus is the only machine with real power counters (RAPL) and CPU counters (PMU). Your job is to run the checks listed in `STATE.md` under **"Victus queue"** and send back exactly what the machine prints. You don't need to understand the code.

**The one rule: don't fix or edit any code.** If something fails, that failure is the result we need. Copy the full error text, every line, without changing anything.

---

## 1. One-time setup (Ubuntu)

Open a terminal (Ctrl+Alt+T) and run these blocks one at a time.

**Check the kernel.** The first number pair must be 5.15 or higher (for example `6.8.0-45-generic` is fine, `5.4.0-...` is not):
```sh
uname -r
```
If it is lower than 5.15, stop and tell Akilesh.

**Install the tools:**
```sh
sudo apt update
sudo apt install -y git make clang llvm stress-ng lm-sensors linux-tools-common linux-tools-$(uname -r)
```
(`linux-tools-*` provides `bpftool`. `lm-sensors` lets the report show CPU temperature.)

**Install Go.** Ubuntu's own Go is often too old, so use the official one. The version must be at least the one on the `go` line of `go.mod` (currently `1.25.0`):
```sh
cd ~
wget https://go.dev/dl/go1.25.0.linux-amd64.tar.gz
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf go1.25.0.linux-amd64.tar.gz
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
source ~/.bashrc
go version          # should print go1.25.0 linux/amd64
```

**Get the code:**
```sh
cd ~
git clone https://github.com/AkileshD/Eco-BPF-real-.git ecobpf
cd ecobpf
git config user.name  "Your Name"
git config user.email "you@example.com"
```

---

## 2. Each run

1. **Set up the machine:** charger plugged in, other apps closed, let it sit for about a minute.
2. **Get the latest code:**
   ```sh
   cd ~/ecobpf
   git pull
   git rev-parse --short HEAD      # note this commit hash for the report
   ```
3. **Log the machine conditions first.** This prints charger, CPU governor and temperature (needed with every run):
   ```sh
   sudo scripts/doctor.sh
   ```
4. **Run the Victus queue.** Open `STATE.md`, go to **"Victus queue"**, and run every numbered item **top to bottom, exactly as written**. Copy the commands as they are, without retyping or changing them. Read the notes in each item (for example "machine idle" or "charger plugged in") before running it.

**Tip:** to save everything a command prints into a file, so nothing gets lost from the screen, add `2>&1 | tee -a ~/victus-run.txt` to the end of it. For example:
```sh
sudo bin/ecobpf power -count 15 2>&1 | tee -a ~/victus-run.txt
```

---

## 3. Reporting

1. Open `STATE.md` in a text editor (for example `nano STATE.md` or the Text Editor app).
2. Under **"Victus log"**, add a new section **at the top** (newest first) like this:
   ````
   ### 2026-12-20 · commit 3c60ef0
   Conditions: charger plugged in, governor powersave, Package temp 45°C (from doctor.sh)

   **Item 1 (S2 doctor)**
   ```
   <paste the full output here>
   ```

   **Item 2 (S3 power)**
   ```
   <paste the full output here>
   ```
   ````
   Use today's date and the hash from `git rev-parse --short HEAD`. Paste everything, including warnings and errors.
3. Save, then commit and push:
   ```sh
   git add STATE.md
   git commit -m "victus: 2026-12-20"
   git push
   ```
   (Use today's date in the message.)

**If `git push` doesn't work** (no access, asks for a password you don't have, or "rejected"), don't try to fix it. Send the outputs, or the `~/victus-run.txt` file, to Akilesh directly.

---

## 4. Troubleshooting

Only do what's listed here. For anything else, copy the full error and report it.

| What you see | What to do |
|---|---|
| `permission denied`, `operation not permitted`, or `run as root` | Run the same command again with `sudo ` in front. |
| `sudo: go: command not found` | Run it as `sudo env "PATH=$PATH" go test ...`: put `sudo env "PATH=$PATH"` in front of the `go` part, rest unchanged. |
| `no RAPL`, or `/sys/class/powercap` is empty or missing | Run `sudo modprobe intel_rapl_msr` and try again. If it's still missing, check the BIOS for anything that disables power reporting or RAPL, and tell Akilesh what you found. |
| `go: command not found` (without sudo) | Run `source ~/.bashrc`, or open a new terminal. |
| `git pull` says your local changes would be overwritten | You edited a file by accident. Run `git stash`, then `git pull` again, and mention it in the report. |
| A command seems stuck | Wait 2 minutes, then press Ctrl+C and report it as stuck, with the output so far. |
