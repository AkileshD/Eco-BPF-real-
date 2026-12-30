#!/usr/bin/env sh
# Hardware/permission report for EcoBPF.
# The checks live in Go (`ecobpf doctor`); this script builds the binary if needed,
# runs it, and adds raw machine context worth pasting with every Victus run.
# Usage: scripts/doctor.sh            (as your user)
#        sudo scripts/doctor.sh       (as root, to see RAPL readable)
#        sudo scripts/doctor.sh limits   (only what can hold the CPU's watts down)
set -u
cd "$(dirname "$0")/.." || exit 1

SYS=${SYS:-/sys} # the test has its own

value() { cat "$1" 2>/dev/null || echo -; }
millionths() { awk '{ printf "%.2f", $1 / 1000000 }' "$1" 2>/dev/null || echo -; } # uW to W, us to s
total() { cat "$@" 2>/dev/null | awk '{ n += $1 } END { print NR ? n : "-" }'; }

# limits prints what can hold the watts of the CPU down: clock speeds, power limits and heat.
# Under load it says why the package draws less than the CPU is rated for (PLAN.md, S15 notes).
limits() {
	cpu=$SYS/devices/system/cpu
	echo "== clock speeds and power limits"
	echo "each CPU: kHz now, lowest and highest allowed, highest it can; driver, governor, preference"
	for p in $(ls -dv "$cpu"/cpufreq/policy* 2>/dev/null); do
		line="cpu${p##*policy}:"
		for name in scaling_cur_freq scaling_min_freq scaling_max_freq cpuinfo_max_freq scaling_driver scaling_governor energy_performance_preference; do
			line="$line $(value "$p/$name")"
		done
		echo "$line"
	done
	for f in "$cpu"/intel_pstate/status "$cpu"/intel_pstate/no_turbo "$cpu"/intel_pstate/max_perf_pct "$cpu"/cpufreq/boost "$SYS"/firmware/acpi/platform_profile; do
		[ -r "$f" ] && echo "${f##*/}: $(value "$f")"
	done
	# One package has its limits twice, in the CPU's registers (intel-rapl) and in the chipset's
	# memory (intel-rapl-mmio). The lower one counts.
	for f in "$SYS"/class/powercap/*/constraint_*_power_limit_uw; do
		[ -r "$f" ] || continue
		zone=${f%/*} c=${f%_power_limit_uw}
		echo "power limit ${zone##*/} ($(value "$zone/name")) $(value "${c}_name"): $(millionths "$f") W over $(millionths "${c}_time_window_us") s, rated $(millionths "${c}_max_power_uw") W, enabled $(value "$zone/enabled")"
	done
	for name in core package; do
		echo "throttled ($name): $(total "$cpu"/cpu[0-9]*/thermal_throttle/${name}_throttle_count) times, $(total "$cpu"/cpu[0-9]*/thermal_throttle/${name}_throttle_total_time_ms) ms"
	done
	for z in "$SYS"/class/thermal/thermal_zone*; do
		[ -r "$z/temp" ] && echo "temperature $(value "$z/type"): $(awk '{ printf "%.0f", $1 / 1000 }' "$z/temp" 2>/dev/null) °C"
	done
	for c in "$SYS"/class/thermal/cooling_device*; do
		[ "$(total "$c/cur_state")" != 0 ] && [ -r "$c/type" ] && echo "cooling $(value "$c/type"): step $(value "$c/cur_state") of $(value "$c/max_state")"
	done
	for s in "$SYS"/class/power_supply/*; do
		line=""
		for name in type online status voltage_max current_max power_now; do
			[ -r "$s/$name" ] && line="$line $name=$(value "$s/$name")"
		done
		[ -n "$line" ] && echo "power supply ${s##*/}:$line"
	done
	for s in thermald power-profiles-daemon tuned tlp auto-cpufreq; do
		[ "$(systemctl is-active $s 2>/dev/null)" = active ] && echo "service that sets limits: $s"
	done
	dmesg 2>/dev/null | grep -iE 'throttl|thermal|power limit|prochot' | grep -v 'Registered thermal governor' | tail -n 10
	return 0
}
if [ "${1:-}" = limits ]; then
	limits
	exit
fi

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
	echo
	limits
fi
exit 0
