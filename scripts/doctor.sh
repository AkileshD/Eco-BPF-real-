#!/usr/bin/env sh
# Hardware/permission report for EcoBPF.
# The checks live in Go (`ecobpf doctor`); this script builds the binary if needed,
# runs it, and adds raw machine context worth pasting with every Victus run.
# Usage: scripts/doctor.sh            (as your user)
#        sudo scripts/doctor.sh       (as root, to see RAPL readable)
set -u
cd "$(dirname "$0")/.."

BIN=bin/ecobpf
if [ ! -x "$BIN" ]; then
	go build -o "$BIN" ./cmd/ecobpf || exit 1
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
