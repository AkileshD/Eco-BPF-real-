# EcoBPF

EcoBPF is a privileged Linux agent that **estimates** the energy (joules) used by each native function, system-wide.
It samples stacks with eBPF on the hardware CPU-cycles event and splits RAPL package energy across those stacks by cycle share.

Every per-function number is an estimate, not a measurement.

> Status: early scaffolding. Only `ecobpf doctor` runs so far. See `PLAN.md` for the build plan and `STATE.md` for progress.

## Build

Needs Go (see `go.mod` for the version).

```sh
make build   # bin/ecobpf for this machine
make test    # unit tests
make check   # fmt, vet, tests, cross-builds for linux/amd64 and darwin
```

Running the agent will need Linux 5.15+ with RAPL and a hardware PMU, as root. Development works on macOS with mocks.

## Config file

Every command reads `$XDG_CONFIG_HOME/ecobpf/config.json` (default `~/.config/ecobpf/config.json`) if it exists, or the file given with `-config`.
It holds one object per command, with flag names as keys. Flags given on the command line win; an unknown command or flag is an error.

```json
{
  "serve":  {"interval": "1s", "max-watts": 120, "addr": "127.0.0.1:7070", "keep": 600, "calibration": "/etc/ecobpf/calibration.json"},
  "energy": {"interval": "500ms", "n": 20}
}
```

Under `sudo`, `~` is usually root's home.

## Layout

| Path | Purpose |
|---|---|
| `cmd/ecobpf/` | CLI: `power`, `calibrate`, `top`, `energy`, `serve`, `doctor` |
| `internal/rapl/` | Energy sources (sysfs RAPL, mock) and wraparound |
| `internal/bpf/` | eBPF sampler program and generated bindings |
| `internal/sampler/` | Linux loader plus a stub for other OSes |
| `internal/symbol/` | Address to function name (ELF, Go pclntab) |
| `internal/doctor/` | Hardware and permission checks behind `ecobpf doctor` |
| `internal/attrib/` | Pure attribution engine |
| `internal/export/` | Ring buffer of intervals, window sums, `/api/v1` HTTP handler (`ecobpf serve`) |
| `internal/config/` | Config file: one JSON section per command, keys are flag names |
| `internal/api/` | `/api/v1` wire types and a read-only Go client (standard library only) |
| `demo/` | Demo web service and load generator |
| `web/` | Dashboard |
| `scripts/` | `doctor.sh`: runs `ecobpf doctor` plus raw machine context (`make doctor`) |
