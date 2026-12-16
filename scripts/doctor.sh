#!/usr/bin/env sh
# Hardware/permission report for EcoBPF.
# The checks live in Go (`ecobpf doctor`); this script builds the binary if needed,
# runs it, and adds raw machine context worth pasting with every Victus run.
# Usage: scripts/doctor.sh            (as your user)
#        sudo scripts/doctor.sh       (as root, to see RAPL readable)
set -u
cd "$(dirname "$0")/.."

BIN=bin/ecobpf
# Rebuild a missing or stale binary, but never as root: a root-owned bin/ecobpf (or
# bin/) would make the next `make build` as your user fail with "permission denied".
stale=""
if [ -x "$BIN" ] && [ -n "$(find cmd internal web -name '*.go' -newer "$BIN" 2>/dev/null | head -n 1)" ]; then
	stale=1
fi
if [ ! -x "$BIN" ] || [ -n "$stale" ]; then
	if [ "$(id -u)" -ne 0 ] && command -v go >/dev/null 2>&1; then
		go build -o "$BIN" ./cmd/ecobpf || exit 1
	elif [ ! -x "$BIN" ]; then
		echo "doctor.sh: $BIN is missing; run 'make build' as your user first" >&2
		exit 1
	else
		echo "warn: $BIN is older than the sources; run 'make build' as your user first (this report is from the old binary)"
	fi
fi

echo "== ecobpf doctor ($(git rev-parse --short HEAD 2>/dev/null || echo no-git), $(date -u +%Y-%m-%dT%H:%M:%SZ))"
"$BIN" doctor

echo
echo "== context"
uname -a
if [ "$(uname -s)" = "Linux" ]; then
	command -v lscpu >/dev/null && lscpu | head -20
	gov=/sys/devices/system/cpu/cpu0/cpufreq/scaling_governor
	[ -r "$gov" ] && echo "governor: $(cat "$gov")"
	for ps in /sys/class/power_supply/A*/online; do
		[ -r "$ps" ] && echo "charger online ($ps): $(cat "$ps")"
	done
	command -v sensors >/dev/null && sensors 2>/dev/null | grep -E 'Package|Tctl' | head -2
fi
exit 0
