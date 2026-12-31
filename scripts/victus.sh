#!/usr/bin/env bash
# One-shot hardware run of the Victus tasks (victus/tasks/). Linux only, as root.
#
#   make build busyloop demo loadgen   # first, as your user (root often has no Go)
#   sudo env "PATH=$PATH" scripts/victus.sh todo   # every task that has no result yet, in one go; says first what is missing
#   sudo scripts/victus.sh             # V1-V9, V11, V14 (~12 min)
#   sudo scripts/victus.sh V12         # the six energy-redundant races (~6 min)
#   sudo scripts/victus.sh V16         # every number for the paper, five times each (~70 min; needs perf, turbostat, stress-ng)
#   sudo env PARTS=P1 TIMES=3 scripts/victus.sh V16   # one part of it, three times
#   sudo scripts/victus.sh V17         # Caddy, a server we did not write (~1 min; needs caddy)
#   sudo scripts/victus.sh V18         # install as a service, crash it, remove it (~1.5 min)
#   sudo scripts/victus.sh V19         # record search Naive and Optimized, compare them (~2 min)
#   sudo scripts/victus.sh V20         # ghost joules: the wasteful versions' background work (~1 min)
#   sudo scripts/victus.sh V21         # "what if": predict the saving for eight pairs of versions (~6 min)
#   sudo scripts/victus.sh V22         # race those pairs against RAPL and compare with V21 (~12 min)
#   sudo scripts/victus.sh V23         # Redis and Postgres: names from debug files (~1 min; needs both)
#   sudo env "PATH=$PATH" scripts/victus.sh V24   # lab mode: three patches in the sandbox (~3 min; needs your Go)
#   sudo scripts/victus.sh V25         # energy per service and container, by name (~1 min; needs Docker or Podman)
#   sudo scripts/victus.sh V26         # the Prometheus page against the API (under a minute)
#   sudo scripts/victus.sh V27         # the agent itself in a container (~1 min; needs `make image`)
#   sudo env "PATH=$PATH" scripts/victus.sh V29   # energy git blame: ten commits, one wastes energy (~17 min; needs your Go)
#   sudo scripts/victus.sh V30         # what the dashboard asks for, then look at it in a browser (~2 min)
#   sudo scripts/victus.sh V31         # the same work 30 times: are the values inside their ± (~2.5 min)
#   sudo scripts/victus.sh V32         # energy per site and page behind Caddy (~2 min; needs caddy)
#   sudo scripts/victus.sh V35         # the X-ray of a search: before and after its answer (~2 min)
#   sudo scripts/victus.sh V36         # programs that end within a moment: do they have names (under a minute)
#   sudo scripts/victus.sh V37         # the laptop sleeps for 10 s: does every CPU count again after it (~1 min; the screen goes dark)
#   sudo scripts/victus.sh V38         # why the CPU draws the watts it draws at full load (~1.5 min; needs turbostat)
#   sudo scripts/victus.sh V39         # the demo of the review, twice in a row without hands (~7 min; needs caddy)
#   sudo scripts/victus.sh V2 V4       # any subset, in the order given
#
# Every command's output goes to victus/results/<UTC time>-<commit>/, plus summary.md:
# one line per task, PASS (the automatic criteria hold), FAIL (the reason says which
# broke) or CHECK (nothing broke, but a person must look). The checks themselves are in
# scripts/victus_check.py. This script never uses -mock-watts (VICTUS_SELFTEST_MOCK_WATTS
# exists only to test the script in a VM without RAPL; such a run is marked NOT EVIDENCE).
# V10, V13 and V15 need a browser and are listed as CHECK with a pointer to their task file.
set -u

cd "$(dirname "$0")/.." || exit 1
REPO=$PWD
CHECK="python3 -B $REPO/scripts/victus_check.py"
U=http://127.0.0.1:8080
API=http://127.0.0.1:7070/api/v1
DEFAULT_TASKS="V1 V2 V3 V4 V5 V6 V7 V8 V9 V11 V14 V10 V13 V15"
TASKS=${*:-$DEFAULT_TASKS} # before any `set --` below

die() { echo "victus.sh: $*" >&2; exit 1; }
[ "$(uname -s)" = Linux ] || die "Linux only"
[ "$(id -u)" -eq 0 ] || die "run as root: sudo scripts/victus.sh"
command -v python3 >/dev/null || die "needs python3"
command -v curl >/dev/null || die "needs curl"
USER_NAME=${SUDO_USER:-}

# Binaries are built by the user beforehand. A stale binary would test old code.
# Embedded static files (dashboard, Staff Room, templates) count as sources too.
stale() {
	[ -n "$(find "${@:2}" -type f \( -name '*.go' -o -path '*/static/*' -o -path '*/templates/*' \) -newer "bin/$1" 2>/dev/null | head -n 1)" ]
}
for b in "ecobpf cmd internal web" "busyloop demo/busyloop" "oncampus demo/app" "loadgen demo/loadgen"; do
	set -- $b
	[ -x "bin/$1" ] || die "bin/$1 is missing: run 'make build busyloop demo loadgen' as your user first"
	if stale "$@"; then
		[ -n "${VICTUS_ALLOW_STALE:-}" ] || die "bin/$1 is older than its sources: run 'make build busyloop demo loadgen' as your user (or VICTUS_ALLOW_STALE=1)"
	fi
done

if [ "$TASKS" = todo ]; then
	TASKS=$($CHECK todo) # the plan for the person goes to the terminal
	[ -n "$TASKS" ] || exit 0
	echo "Plug the charger in, close other apps and leave the laptop alone. It starts in 10 s, Ctrl+C stops it."
	sleep 10
fi

MW=() IDLE_MW=()
if [ -n "${VICTUS_SELFTEST_MOCK_WATTS:-}" ]; then
	MW=(-mock-watts "$VICTUS_SELFTEST_MOCK_WATTS")
	IDLE_MW=(-mock-watts $((VICTUS_SELFTEST_MOCK_WATTS / 5))) # the same for idle would leave no energy for the work
	echo "SELF-TEST WITH MOCK WATTS: these results are NOT evidence" >&2
fi
ecobpf() { bin/ecobpf "$1" ${MW[@]+"${MW[@]}"} "${@:2}"; }

gitq() { git -c safe.directory="$REPO" "$@"; } # root in a user's repo: git refuses it otherwise
COMMIT=$(gitq rev-parse --short HEAD 2>/dev/null || echo nogit)
[ -z "$(gitq status --porcelain --untracked-files=no 2>/dev/null | head -n 1)" ] || COMMIT="$COMMIT-dirty"
OUT=victus/results/$(date -u +%Y%m%dT%H%M%SZ)-$COMMIT
mkdir -p "$OUT" || die "cannot create $OUT"
CFG_DIR=${XDG_CONFIG_HOME:-$HOME/.config}/ecobpf

# ---- background processes, config backup, cleanup ----
PIDS=()
start_bg() { # start_bg LOG CMD... : runs CMD in the background, output to $OUT/LOG
	local log=$1
	shift
	"$@" >"$OUT/$log" 2>&1 &
	PIDS+=("$!")
	LAST=$!
}
stop() { # stop PID...: SIGINT, then wait (SIGKILL after 10 s)
	local p n
	for p in "$@"; do kill -INT "$p" 2>/dev/null; done
	for p in "$@"; do
		n=0
		while kill -0 "$p" 2>/dev/null && [ $n -lt 20 ]; do sleep 0.5; n=$((n + 1)); done
		kill -KILL "$p" 2>/dev/null
		wait "$p" 2>/dev/null
	done
}
# An installed agent has the port that the agent under test needs, so it has a break.
INSTALLED=""
if systemctl is-active -q ecobpf 2>/dev/null; then
	echo "the installed agent is stopped until this is over"
	systemctl stop ecobpf
	INSTALLED=yes
fi
CFG_BACKUP=""
restore_config() {
	if [ -n "$CFG_BACKUP" ]; then
		if [ "$CFG_BACKUP" = none ]; then rm -f "$CFG_DIR/config.json"; else mv -f "$CFG_BACKUP" "$CFG_DIR/config.json"; fi
		CFG_BACKUP=""
	fi
}
cleanup() {
	local p
	for p in ${PIDS[@]+"${PIDS[@]}"}; do kill -KILL "$p" 2>/dev/null; done
	restore_config
	[ -n "$INSTALLED" ] && systemctl start ecobpf
	[ -n "$USER_NAME" ] && chown -R "$USER_NAME:" "$OUT" 2>/dev/null
}
trap cleanup EXIT
trap 'echo; echo "interrupted; partial results in $OUT"; exit 130' INT TERM

wait_http() { # wait_http URL: up to 30 s
	local n=0
	until curl -s -o /dev/null "$1"; do
		n=$((n + 1))
		[ $n -ge 60 ] && return 1
		sleep 0.5
	done
}
for url in "$API/health" "$U/"; do # another agent or On Campus would answer in place of the ones under test
	curl -s -o /dev/null --max-time 2 "$url" && die "something runs on $url already: stop it first"
done
load_cpus() { # load_cpus SECONDS LOG [CPUS]: every CPU (or so many) busy for SECONDS, in the background
	if command -v stress-ng >/dev/null; then
		# In a session of its own: when it is stopped, an old version (Ubuntu 22.04) stops everything
		# in its process group, and that would be this script too.
		start_bg "$2" setsid stress-ng --cpu "${3:-0}" --timeout "$1"s
	else
		start_bg "$2" bash -c 'for i in $(seq '"${3:-$(nproc)}"'); do timeout '"$1"' bin/busyloop & done; wait'
	fi
}

# ---- results ----
ORDER=()
declare -A RES NOTE
record() { # record TASK "RESULT<TAB>notes"
	local r=${2%%$'\t'*} n=${2#*$'\t'}
	[ "$n" = "$2" ] && n=""
	ORDER+=("$1")
	RES[$1]=$r
	NOTE[$1]=$n
	printf '%-4s %-5s %s\n' "$1" "$r" "$n"
}

# ---- tasks ----
V1() {
	if [ -n "$USER_NAME" ]; then sudo -u "$USER_NAME" bin/ecobpf doctor >"$OUT/v1-doctor-user.txt" 2>&1; fi
	bin/ecobpf doctor >"$OUT/v1-doctor-root.txt" 2>&1
	scripts/doctor.sh >"$OUT/v1-doctor-sh.txt" 2>&1
	record V1 "$($CHECK doctor "$OUT/v1-doctor-root.txt" "$OUT/v1-doctor-user.txt")"
}

V2() {
	for z in /sys/class/powercap/*/; do echo "$z $(cat "$z/name" 2>/dev/null)"; done >"$OUT/v2-zones.txt" 2>&1
	sleep 5
	bin/ecobpf power ${IDLE_MW[@]+"${IDLE_MW[@]}"} -count 10 >"$OUT/v2-power-idle.txt" 2>&1
	load_cpus 20 v2-stress.txt
	local l=$LAST
	sleep 4
	ecobpf power -count 10 >"$OUT/v2-power-load.txt" 2>&1
	stop "$l"
	record V2 "$($CHECK power "$OUT/v2-power-idle.txt" "$OUT/v2-power-load.txt")"
}

V3() {
	sleep 15 # let the machine settle after V2's load
	bin/ecobpf calibrate ${IDLE_MW[@]+"${IDLE_MW[@]}"} >"$OUT/v3-calibration.json" 2>"$OUT/v3-calibrate.txt"
	record V3 "$($CHECK calibrate "$OUT/v3-calibration.json" "$OUT/v2-power-idle.txt")"
}

V4() {
	uname -r >"$OUT/v4-kernel.txt"
	{ ls -l /sys/kernel/btf/vmlinux; cat /proc/sys/kernel/perf_event_paranoid; ls /sys/bus/event_source/devices; } >>"$OUT/v4-kernel.txt" 2>&1
	load_cpus 12 v4-stress.txt
	local l=$LAST
	sleep 2
	bin/ecobpf top -raw -count 5 -n 5 >"$OUT/v4-top-raw-load.txt" 2>&1
	stop "$l"
	sleep 2
	bin/ecobpf top -raw -count 3 -n 5 >"$OUT/v4-top-raw-idle.txt" 2>&1
	load_cpus 6 v4-stress2.txt
	l=$LAST
	bin/ecobpf top -raw -event cpu-clock -count 3 >"$OUT/v4-top-raw-cpuclock.txt" 2>&1
	stop "$l"
	bin/ecobpf top -raw -event cycles -count 1 >"$OUT/v4-top-raw-cycles.txt" 2>&1
	local rc=$?
	record V4 "$($CHECK sampler "$OUT/v4-top-raw-load.txt" "$OUT/v4-top-raw-idle.txt" "$OUT/v4-top-raw-cpuclock.txt" "$OUT/v4-top-raw-cycles.txt" "$rc")"
}

perf_sees() { # perf_sees PID SECONDS NAME: the functions of a process, in $OUT/NAME-report.txt
	command -v perf >/dev/null || return
	perf record -F 99 -p "$1" -o "$OUT/$3.data" -- sleep "$2" >"$OUT/$3-record.txt" 2>&1
	perf report -i "$OUT/$3.data" --stdio --no-children >"$OUT/$3-report.txt" 2>&1
	rm -f "$OUT/$3.data"
}

V5() {
	start_bg v5-busyloop.txt bin/busyloop
	local bl=$LAST
	sleep 2
	bin/ecobpf top -comm busyloop -count 5 -json >"$OUT/v5-top.json" 2>"$OUT/v5-top-err.txt"
	perf_sees "$bl" 5 v5-perf
	bin/ecobpf top -comm busyloop -count 1 -kernel-detail -n 15 >"$OUT/v5-top-kernel-detail.txt" 2>&1
	bin/ecobpf top -count 2 -n 15 -json >"$OUT/v5-top-system.json" 2>&1
	stop "$bl"
	record V5 "$($CHECK top "$OUT/v5-top.json" "$OUT/v5-perf-report.txt" "$OUT/v5-top-system.json")"
}

V6() {
	start_bg v6-busyloop.txt bin/busyloop
	local bl=$LAST
	sleep 2
	ecobpf energy -count 5 -n 30 -json >"$OUT/v6-energy.json" 2>"$OUT/v6-energy-err.txt"
	ecobpf energy -comm busyloop -count 2 >"$OUT/v6-energy-busyloop.txt" 2>&1
	stop "$bl"
	record V6 "$($CHECK energy "$OUT/v6-energy.json" "$OUT/v6-energy-err.txt")"
}

oncampus_up() { # starts On Campus (default versions: Naive, Row-by-row) and waits for it
	start_bg "$1" bin/oncampus
	OC=$LAST
	wait_http "$U/" || echo "On Campus did not come up (see $OUT/$1)" >&2
}
serve_up() { # serve_up LOG FLAGS...: starts the agent and waits for its first interval
	start_bg "$1" bin/ecobpf serve ${MW[@]+"${MW[@]}"} "${@:2}"
	SV=$LAST
	wait_http "$API/health" || echo "ecobpf serve did not come up (see $OUT/$1)" >&2
}

V7() {
	oncampus_up v7-oncampus.txt
	local jar=$OUT/.v7-teacher.jar
	curl -s -c "$jar" -o /dev/null -d username=teacher -d password=teacher "$U/login"
	start_bg v7-traffic.txt bash -c 'for i in $(seq 150); do
		curl -s -b "$1" -o /dev/null "$2/reports/college"
		curl -s -b "$1" -o /dev/null "$2/search?q=binary+trees"
		curl -s -o /dev/null -d username=teacher -d password=teacher "$2/login"
	done' _ "$jar" "$U"
	local tr=$LAST
	sleep 2
	bin/ecobpf top -comm oncampus -count 3 -n 30 >"$OUT/v7-top.txt" 2>&1
	ecobpf energy -comm oncampus -count 3 -n 200 -json >"$OUT/v7-energy.json" 2>"$OUT/v7-energy-err.txt"
	stop "$tr" "$OC"
	rm -f "$jar"
	record V7 "$($CHECK frames "$OUT/v7-energy.json")"
}

V8() {
	start_bg v8-busyloop.txt bin/busyloop
	local bl=$LAST
	serve_up v8-serve.txt
	sleep 12
	curl -s "$API/health" >"$OUT/v8-health.json"
	curl -s "$API/functions?window=10s&comm=busyloop&n=5" >"$OUT/v8-functions-busyloop.json"
	curl -s "$API/flame?window=10s&comm=busyloop" >"$OUT/v8-flame-busyloop.json"
	curl -s "$API/functions?window=10s&n=0" >"$OUT/v8-functions-all.json"
	curl -s "$API/processes?window=10s&n=5" >"$OUT/v8-processes.json"
	for p in 'flame?window=10s' 'functions?window=1s&n=500' 'intervals?since=0'; do
		curl -s -o /dev/null -w "$p %{time_total}s %{size_download}B\n" "$API/$p"
	done >"$OUT/v8-timings.txt"
	stop "$SV" "$bl"
	record V8 "$($CHECK serve "$OUT")"
}

staffroom_login() {
	JAR=$OUT/.admin.jar
	curl -s -c "$JAR" -o /dev/null -d username=admin -d password=admin "$U/login"
}
post() { # post PATH JSON
	curl -s -b "$JAR" -H 'Content-Type: application/json' -d "$2" "$U/staff-room/api/$1"
	echo
}
race() { # race SLOT A B: runs a race and waits for it to finish (up to 3 min)
	post race "{\"slot\":\"$1\",\"a\":\"$2\",\"b\":\"$3\",\"settle\":3,\"run\":20}"
	local n=0
	sleep 2
	while curl -s "$U/staff-room/status.json" | grep -q '"running":true' && [ $n -lt 90 ]; do
		sleep 2
		n=$((n + 1))
	done
}

V9() {
	serve_up v9-serve.txt
	oncampus_up v9-oncampus.txt
	sleep 5
	staffroom_login
	{
		post traffic '{"action":"apply","users":4,"rate":0,"mix":{"search":8,"attendance":1,"report":1}}'
		race search naive optimized
	} >>"$OUT/v9-api.txt" 2>&1
	curl -s "$U/staff-room/status.json" >"$OUT/v9-race-search.json"
	race report rowbyrow batched >>"$OUT/v9-api.txt" 2>&1
	curl -s "$U/staff-room/status.json" >"$OUT/v9-race-report.json"
	start_bg v9-loadgen.txt bin/loadgen -duration 20s -every 5s
	local lg=$LAST
	sleep 5
	ecobpf energy -comm oncampus -count 3 -n 200 -json >"$OUT/v9-energy.json" 2>&1
	wait "$lg" 2>/dev/null
	stop "$OC" "$SV"
	rm -f "$JAR"
	local a b c d
	a=$($CHECK race "$OUT/v9-race-search.json" search - optimized)
	b=$($CHECK race "$OUT/v9-race-report.json" report - batched)
	c=$($CHECK loadgen "$OUT/v9-loadgen.txt")
	d=$($CHECK frames "$OUT/v9-energy.json")
	record V9 "$(worst "$a" "$b" "$c" "$d")"
}

V12() {
	serve_up v12-serve.txt
	oncampus_up v12-oncampus.txt
	sleep 5
	staffroom_login
	local results=() slot a b act
	for spec in "notices standard precompress notices" "login standard everycore login" "search optimized prefetch search" \
		"search naive allcores search" "attendance standard recount attendance" "report batched rebuildall report"; do
		set -- $spec
		slot=$1 a=$2 b=$3 act=$4
		{
			post traffic "{\"action\":\"start\",\"users\":8,\"rate\":40,\"mix\":{\"$act\":4,\"notices\":1}}"
			race "$slot" "$a" "$b"
		} >>"$OUT/v12-api.txt" 2>&1
		curl -s "$U/staff-room/status.json" >"$OUT/v12-race-$slot-$b.json"
		results+=("$($CHECK race "$OUT/v12-race-$slot-$b.json" "$slot" redundant -)")
	done
	post traffic '{"action":"stop"}' >>"$OUT/v12-api.txt" 2>&1
	stop "$OC" "$SV"
	rm -f "$JAR"
	record V12 "$(worst "${results[@]}")"
}

V11() {
	bin/ecobpf doctor >"$OUT/v11-doctor.txt" 2>&1
	ecobpf power -count 2 >"$OUT/v11-power.txt" 2>&1
	mkdir -p "$CFG_DIR"
	if [ -e "$CFG_DIR/config.json" ]; then
		CFG_BACKUP=$CFG_DIR/config.json.victus-backup
		cp -p "$CFG_DIR/config.json" "$CFG_BACKUP"
	else
		CFG_BACKUP=none
	fi
	echo '{"power": {"interval": "500ms"}}' >"$CFG_DIR/config.json"
	ecobpf power -count 4 >"$OUT/v11-power-config.txt" 2>&1
	ecobpf power -count 3 -interval 1s >"$OUT/v11-power-flag.txt" 2>&1
	restore_config
	echo "config dir used: $CFG_DIR" >>"$OUT/v11-power-config.txt"
	record V11 "$($CHECK config "$OUT/v11-doctor.txt" "$OUT/v11-power.txt" "$OUT/v11-power-config.txt" "$OUT/v11-power-flag.txt")"
}

V14() {
	bin/ecobpf doctor >"$OUT/v14-doctor-root.txt" 2>&1
	if [ -n "$USER_NAME" ]; then sudo -u "$USER_NAME" bin/ecobpf doctor >"$OUT/v14-doctor-user.txt" 2>&1; fi
	serve_up v14-serve.txt
	oncampus_up v14-oncampus.txt
	start_bg v14-loadgen.txt bin/loadgen -duration 40s -rate 40
	local lg=$LAST
	sleep 25
	curl -s "$API/endpoints?window=10s&comm=oncampus&n=0" >"$OUT/v14-endpoints.json"
	curl -s "$API/endpoints?window=10s&n=0" >"$OUT/v14-endpoints-all.json"
	wait "$lg" 2>/dev/null
	stop "$OC" "$SV"
	record V14 "$($CHECK endpoints "$OUT/v14-endpoints.json" "$OUT/v14-doctor-root.txt" "$OUT/v14-doctor-user.txt")"
}

# ---- V16: every number for the paper ----

# The parts are those of victus/tasks/V16-paper-numbers.md. Each one can run alone, and what it
# prints stays in the folder of this run, so nothing is left in /tmp.
V16() {
	local part
	for part in ${PARTS:-P0 P1 P2 P3 P5 P4}; do
		echo "V16 $part ($(date +%H:%M:%S))"
		"v16_$part" "${TIMES:-5}"
	done
	$CHECK paper-table "$OUT" | tee "$OUT/v16-numbers.txt"
	record V16 "$($CHECK paper "$OUT")"
}

v16_P0() { # the machine, and the idle watts for all parts below
	{ lscpu; echo "kernel $(uname -r)"; echo "governor $(cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor || echo unknown)"; } >"$OUT/v16-p0-platform.txt" 2>&1
	bin/ecobpf doctor >"$OUT/v16-p0-doctor.txt" 2>&1
	sleep 15
	bin/ecobpf calibrate ${IDLE_MW[@]+"${IDLE_MW[@]}"} >"$OUT/v16-p0-calibration.json" 2>"$OUT/v16-p0-calibrate.txt"
}

v16_P1() { # who uses the cycles: EcoBPF and perf look at the same work, 70% of which is main.hot
	local i bl
	for i in $(seq "$1"); do
		start_bg v16-p1-busyloop.txt bin/busyloop
		bl=$LAST
		sleep 3
		ecobpf energy -comm busyloop -count 10 -json >"$OUT/v16-p1-$i.json" 2>"$OUT/v16-p1-$i-err.txt"
		perf_sees "$bl" 10 "v16-p1-$i-perf"
		stop "$bl"
		sleep 2
	done
}

v16_P2() { # do the sums hold, and does turbostat read the same watts: with half of the CPUs busy, then with all
	local load cpus busy
	for load in half all; do
		cpus=$(nproc)
		[ $load = all ] || cpus=$(((cpus + 1) / 2))
		load_cpus 75 "v16-p2-$load-stress.txt" "$cpus"
		busy=$LAST
		sleep 5
		start_bg "v16-p2-$load-turbostat.txt" turbostat --quiet --Summary --show PkgWatt,Busy%,Bzy_MHz,PkgTmp --interval 1 --num_iterations 60
		ecobpf energy -count 60 -json >"$OUT/v16-p2-$load.json" 2>"$OUT/v16-p2-$load-err.txt"
		stop "$LAST" "$busy"
		sleep 5
	done
}

v16_P3() { # the races: eight pairs, one after the other, and then all of them again
	local i spec first second
	serve_up v16-p3-serve.txt
	oncampus_up v16-p3-oncampus.txt
	sleep 5
	staffroom_login
	for i in $(seq "$1"); do
		for spec in "notices standard precompress notices" "login standard everycore login" "search optimized prefetch search" \
			"search naive allcores search" "attendance standard recount attendance" "report batched rebuildall report" \
			"search naive optimized search" "report rowbyrow batched report"; do
			set -- $spec
			first=$2 second=$3 # the CPU is warmer for the second one, so every other round swaps them
			[ $((i % 2)) = 0 ] && first=$3 second=$2
			{
				post traffic "{\"action\":\"start\",\"users\":8,\"rate\":40,\"mix\":{\"$4\":4,\"notices\":1}}"
				race "$1" "$first" "$second"
			} >>"$OUT/v16-p3-api.txt" 2>&1
			curl -s "$U/staff-room/status.json" | tr -d '\n' >>"$OUT/v16-p3-races.jsonl"
			echo >>"$OUT/v16-p3-races.jsonl"
			post traffic '{"action":"stop"}' >>"$OUT/v16-p3-api.txt" 2>&1
			sleep 3
		done
	done
	stop "$OC" "$SV"
	rm -f "$JAR"
}

v16_P5() { # joules per endpoint, in windows of 10 s
	local i lg
	serve_up v16-p5-serve.txt
	oncampus_up v16-p5-oncampus.txt
	start_bg v16-p5-loadgen.txt bin/loadgen -duration $((10 * $1 + 20))s -rate 40
	lg=$LAST
	sleep 15
	for i in $(seq "$1"); do
		curl -s "$API/endpoints?window=10s&comm=oncampus&n=0" >>"$OUT/v16-p5-endpoints.jsonl"
		sleep 10
	done
	wait "$lg" 2>/dev/null
	stop "$OC" "$SV"
}

v16_P4() { # what the agent costs others, and itself, at four sampling rates and without it (0)
	# The laptop gets warmer, so every rate is the first of a round once, the second once, and so on.
	local rates=(0 49 99 199 499) dir=v16-p4 round place hz agent
	mkdir -p "$OUT/$dir"
	oncampus_up "$dir/oncampus.txt"
	sleep 3
	bin/loadgen -duration 30s -rate 0 >"$OUT/$dir/warm-up.txt" 2>&1 # the first run is slower, and it is one without the agent
	for round in $(seq "$1"); do
		for place in 0 1 2 3 4; do
			hz=${rates[$(((round - 1 + place) % 5))]}
			if [ "$hz" != 0 ]; then
				start_bg "$dir/agent-$hz-$round.txt" bin/ecobpf energy ${MW[@]+"${MW[@]}"} -freq "$hz" -count 1000 -n 5
				agent=$LAST
				sleep 4
				used "$agent" >"$OUT/$dir/cpu-$hz-$round.txt"
			fi
			setsid -w stress-ng --cpu 0 --timeout 30s --metrics-brief >"$OUT/$dir/stress-$hz-$round.txt" 2>&1
			[ "$hz" = 0 ] || used "$agent" >>"$OUT/$dir/cpu-$hz-$round.txt"
			bin/loadgen -duration 30s -rate 0 >"$OUT/$dir/web-$hz-$round.txt" 2>&1
			if [ "$hz" != 0 ]; then
				used "$agent" >>"$OUT/$dir/cpu-$hz-$round.txt"
				stop "$agent"
			fi
			sleep 2
		done
	done
	stop "$OC"
}
used() { echo "$(cpu_ns "$1") $(date +%s%N)"; } # CPU time of a process so far, and the time, in ns

V17() { # Caddy: files, a template page, a fixed answer, and On Campus behind a reverse proxy
	local caddy=${CADDY:-$(command -v caddy)} www cy lg u=http://127.0.0.1:8081 path
	if [ -z "$caddy" ]; then
		record V17 $'FAIL	no caddy on the PATH (or in $CADDY): victus/tasks/V17-caddy.md says how to get it'
		return
	fi
	"$caddy" version >"$OUT/v17-caddy-version.txt" 2>&1
	www=$(mktemp -d) || { record V17 $'FAIL	mktemp failed'; return; }
	head -c 200000 internal/bpf/include/vmlinux.h >"$www/data.txt"
	echo '{{range $i := splitList "," "1,2,3,4,5,6,7,8"}}<p>{{$i}} {{now | date "15:04:05"}}</p>{{end}}' >"$www/page.html"
	cat >"$www/Caddyfile" <<-EOF
		{
			admin off
			auto_https off
		}
		$u {
			root * $www
			encode gzip
			log {
				output file $www/access.log
			}
			handle /data.txt {
				file_server
			}
			handle /page.html {
				templates
				file_server
			}
			handle /hello {
				respond "hello"
			}
			handle {
				reverse_proxy 127.0.0.1:8080
			}
		}
	EOF
	cp "$www/Caddyfile" "$OUT/v17-Caddyfile.txt"
	serve_up v17-serve.txt
	oncampus_up v17-oncampus.txt
	start_bg v17-caddy.txt "$caddy" run --config "$www/Caddyfile" --adapter caddyfile
	cy=$LAST
	wait_http "$u/hello" || echo "caddy did not come up (see $OUT/v17-caddy.txt)" >&2
	start_bg v17-loadgen.txt bin/loadgen -url "$u" -duration 20s -rate 60
	lg=$LAST
	for path in data.txt page.html hello; do
		start_bg v17-curl.txt timeout 20 curl -s -Z --parallel-max 2 -H 'Accept-Encoding: gzip' -o /dev/null "$u/$path?[1-9000000]"
	done
	sleep 16
	curl -s "$API/endpoints?window=10s&pid=$cy&n=0" >"$OUT/v17-endpoints.json"
	curl -s "$API/functions?window=10s&pid=$cy&n=0" >"$OUT/v17-functions.json"
	curl -s "$API/flame?window=10s&pid=$cy" >"$OUT/v17-flame.json"
	curl -s "$API/endpoints?window=10s&comm=oncampus&n=0" >"$OUT/v17-endpoints-oncampus.json"
	curl -s "$API/intervals?since=0" >"$OUT/v17-intervals.json"
	wait "$lg" 2>/dev/null
	stop "$cy" "$OC" "$SV"
	rm -rf "$www"
	record V17 "$($CHECK caddy "$OUT")"
}

cpu_ns() { # CPU time of a process so far
	cat /proc/"$1"/task/*/schedstat | awk '{ s += $1 } END { printf "%.0f\n", s }'
}

V32() { # energy per site and page: Caddy with three sites, two of them behind its reverse proxy
	local caddy=${CADDY:-$(command -v caddy)} www cy lg ld i flag a b between
	# For curl, every name that ends in .localhost is this machine.
	local site=http://127.0.0.1:8081 shop=http://shop.localhost:8081 docs=docs.localhost
	if [ -z "$caddy" ]; then
		record V32 $'FAIL	no caddy on the PATH (or in $CADDY): victus/tasks/V17-caddy.md says how to get it'
		return
	fi
	www=$(mktemp -d) || { record V32 $'FAIL	mktemp failed'; return; }
	mkdir -p "$www/site/timetable"
	for i in $(seq 101 130); do head -c 20000 internal/bpf/include/vmlinux.h >"$www/site/timetable/$i"; done
	cat >"$www/Caddyfile" <<-EOF
		{
			admin off
			auto_https disable_redirects
			skip_install_trust
		}
		$site, $shop {
			reverse_proxy 127.0.0.1:8080
		}
		http://$docs:8081 {
			root * $www/site
			encode gzip
			respond /hello "hello"
			file_server
		}
		https://$docs:8443 {
			tls internal
			root * $www/site
			file_server
		}
	EOF
	cp "$www/Caddyfile" "$OUT/v32-Caddyfile.txt"
	"$caddy" version >"$OUT/v32-caddy-version.txt" 2>&1
	oncampus_up v32-oncampus.txt
	start_bg v32-caddy.txt env XDG_DATA_HOME="$www/data" XDG_CONFIG_HOME="$www/config" "$caddy" run --config "$www/Caddyfile" --adapter caddyfile
	cy=$LAST
	wait_http "http://$docs:8081/hello" || echo "caddy did not come up (see $OUT/v32-caddy.txt)" >&2

	# Pages of both servers under load. The first samples of a server start its probe.
	serve_up v32-serve.txt -requests
	start_bg v32-loadgen.txt bin/loadgen -url "$site" -duration 24s -rate 60
	lg=$LAST
	start_bg v32-curl.txt timeout 24 curl -s -Z --parallel-max 2 -H 'Accept-Encoding: gzip' -o /dev/null "http://$docs:8081/timetable/[101-130]?[1-9000000]"
	ld=$LAST
	start_bg v32-curl.txt timeout 24 curl -s -o /dev/null "$shop/?[1-9000000]"
	ld="$ld $LAST"
	sleep 4
	# Exactly 500 of each: every request has to be counted once, over HTTP/1.1 and HTTP/2.
	curl -s -Z --parallel-max 4 -o /dev/null "http://$docs:8081/one/[1001-1500]/a"
	curl -sk --http2 -Z --parallel-max 20 -o /dev/null -w '%{http_version}\n' "https://$docs:8443/two/[1001-1500]/b" >"$OUT/v32-http2.txt"
	sleep 13
	between="from=$(date -u -d '12 seconds ago' +%Y-%m-%dT%H:%M:%SZ)&to=$(date -u -d '2 seconds ago' +%Y-%m-%dT%H:%M:%SZ)"
	curl -s "$API/requests?$between&n=0" >"$OUT/v32-requests.json"
	curl -s "$API/requests?$between&n=0&by=site" >"$OUT/v32-sites.json"
	curl -s "$API/endpoints?$between&n=0&comm=oncampus" >"$OUT/v32-endpoints.json"
	curl -s "$API/requests?window=all&n=0&comm=caddy" >"$OUT/v32-count.json"
	bin/ecobpf requests >"$OUT/v32-requests.txt" 2>&1
	wait "$lg" $ld 2>/dev/null
	stop "$SV"

	# What a probe costs: Caddy's CPU time for the same 20,000 small requests, without and with.
	for i in 1 2 3; do
		for flag in plain -requests; do
			if [ $flag = plain ]; then serve_up v32-cost-serve.txt; else serve_up v32-cost-serve.txt $flag; fi
			timeout 3 curl -s -Z --parallel-max 4 -o /dev/null "http://$docs:8081/hello?[1-9000000]"
			a=$(cpu_ns "$cy")
			curl -s -Z --parallel-max 4 -o /dev/null "http://$docs:8081/hello?[1-20000]"
			b=$(cpu_ns "$cy")
			echo "$flag $(((b - a) / 20000)) ns per request" >>"$OUT/v32-cost.txt"
			stop "$SV"
		done
	done
	stop "$cy" "$OC"
	rm -rf "$www"
	record V32 "$($CHECK requests "$OUT")"
}

V35() { # the request X-ray: searches with Prefetch and with Optimized, before and after their answers
	local lg i v flag a b between small="$U/static/crest.svg"
	serve_up v35-serve.txt -xray
	oncampus_up v35-oncampus.txt
	staffroom_login
	start_bg v35-loadgen.txt bin/loadgen -duration 60s -rate 100 -users 8 -mix search=1
	lg=$LAST
	for v in prefetch optimized; do
		post variant "{\"slot\":\"search\",\"variant\":\"$v\"}" >>"$OUT/v35-api.txt" 2>&1
		sleep 24
		between="from=$(date -u -d '22 seconds ago' +%Y-%m-%dT%H:%M:%SZ)&to=$(date -u -d '2 seconds ago' +%Y-%m-%dT%H:%M:%SZ)"
		curl -s "$API/xray?$between&comm=oncampus&method=GET&path=/search" >"$OUT/v35-$v.json"
		curl -s "$API/requests?$between&comm=oncampus&n=0" >"$OUT/v35-$v-requests.json"
		bin/ecobpf xray -window 20s -comm oncampus "GET /search" >"$OUT/v35-$v.txt" 2>&1
	done
	stop "$lg" "$SV"
	rm -f "$JAR"

	# What the second probe costs: On Campus's CPU time for the same 20,000 small requests.
	for i in 1 2 3; do
		for flag in -requests -xray; do
			serve_up v35-cost-serve.txt $flag
			timeout 3 curl -s -Z --parallel-max 4 -o /dev/null "$small?[1-9000000]"
			a=$(cpu_ns "$OC")
			curl -s -Z --parallel-max 4 -o /dev/null "$small?[1-20000]"
			b=$(cpu_ns "$OC")
			echo "$flag $(((b - a) / 20000)) ns per request" >>"$OUT/v35-cost.txt"
			stop "$SV"
		done
	done
	stop "$OC"
	record V35 "$($CHECK xray "$OUT")"
}

traces() { # every file or folder with our name in the places a service can write to
	# systemd before version 250 (Ubuntu 22.04) keeps an empty folder of every service it ran in propagate/.
	find /etc /usr/local /var/lib /opt /root /run/systemd -maxdepth 4 -name '*ecobpf*' -not -path '/run/systemd/propagate/*' 2>/dev/null | sort
}

V18() { # the agent as a service: one command in, killed once, one command out, nothing left
	local bl pid n=0
	if [ -e /etc/systemd/system/ecobpf.service ]; then
		record V18 $'FAIL	already installed, and V18 would remove it: run `sudo ecobpf uninstall` first if that is fine'
		return
	fi
	traces >"$OUT/v18-before.txt"
	ecobpf install >"$OUT/v18-install.txt" 2>&1
	echo "exit $?" >>"$OUT/v18-install.txt"
	start_bg v18-busyloop.txt bin/busyloop
	bl=$LAST
	sleep 12
	curl -s "$API/health" >"$OUT/v18-health.json"
	curl -s "$API/functions?window=10s&comm=busyloop" >"$OUT/v18-functions.json"
	curl -s -o /dev/null -w '%{http_code}\n' "${API%/api/v1}/" >"$OUT/v18-dashboard.txt"
	stop "$bl"
	ss -ltnpH | grep '"ecobpf"' >"$OUT/v18-listen.txt"
	{ systemctl is-enabled ecobpf; systemctl is-active ecobpf; } >"$OUT/v18-state.txt" 2>&1

	pid=$(systemctl show -p MainPID --value ecobpf)
	[ "${pid:-0}" -gt 1 ] && kill -KILL "$pid" # a crash: systemd must bring it back
	until curl -s "$API/health" | grep -q '"status": *"ok"' || [ $n -ge 60 ]; do sleep 0.5; n=$((n + 1)); done
	echo "$pid $(systemctl show -p MainPID --value ecobpf) $(systemctl is-active ecobpf)" >"$OUT/v18-crash.txt"
	journalctl -u ecobpf --no-pager -o cat >"$OUT/v18-journal.txt" 2>&1

	bin/ecobpf uninstall >"$OUT/v18-uninstall.txt" 2>&1
	echo "exit $?" >>"$OUT/v18-uninstall.txt"
	traces >"$OUT/v18-after.txt"
	curl -s -o /dev/null -w '%{http_code}\n' "$API/health" >"$OUT/v18-gone.txt"
	systemctl is-active ecobpf >>"$OUT/v18-gone.txt" 2>&1
	record V18 "$($CHECK install "$OUT")"
}

V23() { # Redis and Postgres, as the distribution ships them: names from its debug files
	local bin=${PGBIN:-$(ls -d /usr/lib/postgresql/*/bin 2>/dev/null | sort -V | tail -1)} tmp rd pg c
	if ! command -v redis-server >/dev/null || ! [ -x "$bin/postgres" ]; then
		record V23 $'FAIL	needs Redis and Postgres: victus/tasks/V23-redis-postgres.md says how to get them'
		return
	fi
	tmp=$(mktemp -d) || { record V23 $'FAIL	mktemp failed'; return; }
	chown postgres "$tmp"
	{ redis-server --version; "$bin/postgres" --version; } >"$OUT/v23-versions.txt" 2>&1
	# Both get a port and a folder of their own, so running servers are left alone.
	local as_pg=(setpriv --reuid=postgres --regid=postgres --init-groups env PGHOST="$tmp" PGPORT=5499 PGDATABASE=postgres)
	"${as_pg[@]}" "$bin/initdb" -D "$tmp/db" >"$OUT/v23-initdb.txt" 2>&1
	start_bg v23-postgres.txt "${as_pg[@]}" "$bin/postgres" -D "$tmp/db" -k "$tmp" -c listen_addresses=
	pg=$LAST
	start_bg v23-redis.txt redis-server --port 6399 --save '' --appendonly no --dir "$tmp"
	rd=$LAST
	for c in $(seq 60); do "${as_pg[@]}" "$bin/pg_isready" -q && break || sleep 0.5; done
	"${as_pg[@]}" "$bin/pgbench" -i -q -s 20 >>"$OUT/v23-initdb.txt" 2>&1
	cat >"$tmp/report.sql" <<-'EOF'
		select bid, count(*), sum(abalance), avg(length(filler)) from pgbench_accounts group by bid order by 2 desc;
		select a.bid, max(b.tbalance) from pgbench_accounts a join pgbench_tellers b on a.bid = b.bid where a.aid % 7 = 3 group by a.bid;
	EOF
	serve_up v23-serve.txt
	start_bg v23-benchmark.txt timeout 24 redis-benchmark -p 6399 -t set,get,incr,lpush,lrange_100,zadd,mset -n 200000 -l -q
	start_bg v23-pgbench.txt "${as_pg[@]}" "$bin/pgbench" -c 3 -T 22
	start_bg v23-report.txt "${as_pg[@]}" "$bin/pgbench" -n -c 1 -T 22 -f "$tmp/report.sql"
	sleep 20
	for c in redis-server postgres; do
		curl -s "$API/functions?window=15s&comm=$c&n=0" >"$OUT/v23-$c.json"
		curl -s "$API/flame?window=15s&comm=$c" >"$OUT/v23-$c-flame.json"
	done
	curl -s "$API/intervals?since=0" >"$OUT/v23-intervals.json"
	stop "$SV" "$rd" "$pg"
	rm -rf "$tmp"
	record V23 "$($CHECK names "$OUT")"
}

V24() { # lab mode: three patches for On Campus, tried as the user who called sudo
	local p
	if [ -z "$USER_NAME" ] || ! command -v go >/dev/null || ! [ -x bin/ecobpf-lab ] || stale ecobpf-lab cmd/ecobpf-lab internal demo/loadgen; then
		record V24 $'FAIL\trun "make lab" as your user, then: sudo env "PATH=$PATH" scripts/victus.sh V24'
		return
	fi
	serve_up v24-serve.txt
	for p in good endless network; do
		sudo -H -u "$USER_NAME" env "PATH=$PATH" bin/ecobpf-lab -json "internal/lab/testdata/$p.patch" >"$OUT/v24-$p.json" 2>"$OUT/v24-$p.txt"
		echo "$p $?" >>"$OUT/v24-exits.txt"
	done
	{ ls -d /tmp/ecobpf-lab-*; pgrep -af '^ecobpf-sandbox|/tmp/ecobpf-lab-'; } >"$OUT/v24-left.txt" 2>/dev/null
	stop "$SV"
	record V24 "$($CHECK lab "$OUT")"
}

V29() { # energy git blame: ten commits for On Campus, and one of them wastes energy
	if [ -z "$USER_NAME" ] || ! command -v go >/dev/null; then
		record V29 $'FAIL\tit builds On Campus as the user who called sudo: sudo env "PATH=$PATH" scripts/victus.sh V29'
		return
	fi
	local dir base=b21f165258bf12b56d6748b40826654a6990611a # the commit that the patches are for
	dir=$(mktemp -d)
	chown "$USER_NAME:" "$dir"
	sudo -H -u "$USER_NAME" sh -c 'git clone -q --shared . "$1/repo" && cd "$1/repo" && git checkout -q -b planted "$2" &&
		git -c user.name=EcoBPF -c user.email=ecobpf@example.invalid am -q "$3"/scripts/testdata/planted/*.patch' \
		sh "$dir" $base "$REPO" >"$OUT/v29-range.txt" 2>&1
	serve_up v29-serve.txt
	# BLAME: other options and another range, for a shorter run in CI
	sudo -H -u "$USER_NAME" env "PATH=$PATH" python3 -B scripts/blame.py -repo "$dir/repo" -out "$dir/blame.json.gz" ${BLAME:-$base..planted} \
		>"$OUT/v29-blame.txt" 2>"$OUT/v29-progress.txt"
	stop "$SV"
	cp "$dir/blame.json.gz" "$OUT/v29-blame.json.gz" 2>>"$OUT/v29-progress.txt"
	rm -rf "$dir"
	record V29 "$($CHECK blame "$OUT")"
}

busy_twice() { # busy_twice TASK: the busyloop as a systemd service and in a container, while the agent looks
	local t=$1
	# An image with nothing but the busyloop in it, so nothing has to be downloaded.
	tar -C bin -c busyloop | "$BOXES" import - "ecobpf-$t:local" >"$OUT/$t-setup.txt" 2>&1
	systemd-run --unit="ecobpf-$t" --collect "$REPO/bin/busyloop" -duration 60s >>"$OUT/$t-setup.txt" 2>&1
	"$BOXES" run -d --rm --name "ecobpf-$t-box" "ecobpf-$t:local" /busyloop -duration 60s >>"$OUT/$t-setup.txt" 2>&1
	sleep 14
	curl -s "$API/health" >"$OUT/$t-health.json"
	curl -s "$API/services?window=10s&n=0" >"$OUT/$t-services.json"
	curl -s "$API/functions?window=10s&service=ecobpf-$t-box" >"$OUT/$t-box.json"
	bin/ecobpf services -n 50 >"$OUT/$t-services.txt" 2>&1
	{
		"$BOXES" rm -f "ecobpf-$t-box"
		systemctl stop "ecobpf-$t"
		"$BOXES" rmi "ecobpf-$t:local"
	} >>"$OUT/$t-setup.txt" 2>&1
}
BOXES=$(command -v docker || command -v podman)

V25() { # energy per service and container: both by name, and the sums
	if [ -z "$BOXES" ]; then
		record V25 $'FAIL\tneeds Docker or Podman: victus/tasks/V25-services.md'
		return
	fi
	serve_up v25-serve.txt
	busy_twice v25
	stop "$SV"
	record V25 "$($CHECK services "$OUT" v25)"
}

V27() { # the same, but the agent is in a container too, with what deploy/kubernetes.yaml gives it
	local names=/var/lib/docker/containers
	if [ -z "$BOXES" ] || ! "$BOXES" image inspect ecobpf:dev >/dev/null 2>&1; then
		record V27 $'FAIL\tneeds Docker or Podman, and the image: victus/tasks/V27-container.md'
		return
	fi
	[ "${BOXES##*/}" = podman ] && names=/var/lib/containers/storage/overlay-containers
	start_bg v27-serve.txt "$BOXES" run --rm --name ecobpf-v27-agent --privileged --pid=host --network=host --read-only \
		-v /sys/fs/cgroup:/sys/fs/cgroup:ro -v "$names:$names:ro" -v "$CFG_DIR:/etc/ecobpf:ro" \
		ecobpf:dev serve -calibration /etc/ecobpf/calibration.json ${MW[@]+"${MW[@]}"}
	wait_http "$API/health" || echo "the agent did not come up (see $OUT/v27-serve.txt)" >&2
	busy_twice v27
	"$BOXES" stop ecobpf-v27-agent >>"$OUT/v27-setup.txt" 2>&1
	record V27 "$($CHECK services "$OUT" v27)"
}

V26() { # the Prometheus page: its counters against the API, twice
	serve_up v26-serve.txt
	start_bg v26-busyloop.txt bin/busyloop -duration 40s
	sleep 6
	curl -s "${API%/api/v1}/metrics" >"$OUT/v26-before.txt"
	sleep 15
	curl -s "${API%/api/v1}/metrics" >"$OUT/v26-after.txt"
	curl -s "$API/intervals?since=0" >"$OUT/v26-intervals.json"
	stop "$LAST" "$SV"
	record V26 "$($CHECK metrics "$OUT")"
}

V30() { # the dashboard: what it asks the API for, with On Campus under load, and all its pages drawn from that
	local lg q n=0 saved
	saved=$(mktemp -d) || { record V30 $'FAIL	mktemp failed'; return; }
	start_bg v30-serve.txt bin/ecobpf serve -history "$saved" ${MW[@]+"${MW[@]}"}
	SV=$LAST
	wait_http "$API/health" || echo "ecobpf serve did not come up (see $OUT/v30-serve.txt)" >&2
	oncampus_up v30-oncampus.txt
	start_bg v30-loadgen.txt bin/loadgen -duration 90s -rate 40
	lg=$LAST
	sleep 75 # so that the history has a full minute
	for q in 'flow?window=10s' 'functions?window=10s&n=0' 'functions?window=5m&points=300&n=40' 'flame?window=10s' 'processes?window=10s' 'intervals?since=0'; do
		n=$((n + 1))
		curl -s -o "$OUT/v30-$n.json" -w "%{http_code} %{time_total} %{size_download} $q\n" "$API/$q" >>"$OUT/v30-answers.txt"
	done
	if command -v node >/dev/null; then node web/pages_test.js "${API%/api/v1}" any >"$OUT/v30-pages.txt" 2>&1; else echo "no node" >"$OUT/v30-pages.txt"; fi
	staffroom_login
	curl -s -b "$JAR" "$U/staff-room/api/lanes" >"$OUT/v30-lanes.json"
	rm -f "$JAR"
	wait "$lg" 2>/dev/null
	stop "$OC" "$SV"
	rm -r "$saved"
	record V30 "$($CHECK dashboard "$OUT")"
}

V31() { # the ±: 30 looks at work that never changes, and On Campus recorded twice without a change
	local lg i t0
	at() { date -u -d "@$1" +%Y-%m-%dT%H:%M:%SZ; }
	serve_up v31-serve.txt
	start_bg v31-busyloop.txt bin/busyloop -spread -duration 68s
	lg=$LAST
	sleep 4
	t0=$(date +%s)
	wait "$lg" 2>/dev/null
	for i in $(seq 0 29); do
		curl -s "$API/functions?n=0&from=$(at $((t0 + 2 * i)))&to=$(at $((t0 + 2 * i + 2)))" >"$OUT/v31-$(printf %02d "$i").json"
	done
	oncampus_up v31-oncampus.txt
	start_bg v31-loadgen.txt bin/loadgen -duration 50s -rate 40 -users 16
	sleep 5
	for i in 1 2; do bin/ecobpf record -for 20s "$OUT/v31-run$i.json" >>"$OUT/v31-record.txt" 2>&1; done
	bin/ecobpf compare -comm oncampus -rps 40,40 -n 1000 "$OUT/v31-run1.json" "$OUT/v31-run2.json" >"$OUT/v31-compare.txt" 2>&1
	stop "$OC" "$SV"
	record V31 "$($CHECK chance "$OUT")"
}

V36() { # programs that end within a moment: their names, and what the agent uses itself
	start_bg v36-load.txt timeout 26 bash -c 'while :; do find /usr/bin -type f | xargs -P 4 -n 1 sha256sum; done >/dev/null 2>&1'
	sleep 2
	ecobpf energy -count 20 -n 100000 -json >"$OUT/v36-energy.json" 2>"$OUT/v36-warnings.txt"
	wait "$LAST" 2>/dev/null
	record V36 "$($CHECK ended "$OUT")"
}

V37() { # the computer sleeps for 10 s: every CPU has samples after it, and the sleep is left out
	load_cpus 40 v37-load.txt
	sleep 2
	start_bg v37-top.txt bin/ecobpf top -raw -n 1 -count 24
	start_bg v37-energy.txt bin/ecobpf energy ${MW[@]+"${MW[@]}"} -n 5 -count 24 -json
	sleep 5
	{ cat /sys/power/mem_sleep; rtcwake -m mem -s 10; } >"$OUT/v37-sleep.txt" 2>&1
	wait "$LAST" 2>/dev/null
	record V37 "$($CHECK slept "$OUT")"
}

V10() { record V10 $'CHECK	that dashboard is gone, V30 checks the new one: victus/tasks/V30-dashboard.md'; }
V13() { record V13 $'CHECK	that dashboard is gone, V30 checks the new one: victus/tasks/V30-dashboard.md'; }
V15() { record V15 $'CHECK	needs a browser, only steps 1 and 6: victus/tasks/V15-usability.md (the rest is in V30)'; }

worst() { # worst LINE...: FAIL > CHECK > PASS; notes joined
	local r=PASS l notes=()
	for l in "$@"; do
		case ${l%%$'\t'*} in
		FAIL) r=FAIL ;;
		CHECK) [ $r = PASS ] && r=CHECK ;;
		esac
		notes+=("${l#*$'\t'}")
	done
	local IFS='|'
	printf '%s\t%s' "$r" "${notes[*]}"
}

V19() { # before/after: record search Naive, then Optimized, and compare; then race the two
	local v
	serve_up v19-serve.txt
	oncampus_up v19-oncampus.txt
	staffroom_login
	post traffic '{"action":"start","users":8,"rate":40,"mix":{"search":1}}' >"$OUT/v19-api.txt" 2>&1
	for v in naive optimized; do
		post variant "{\"slot\":\"search\",\"variant\":\"$v\"}" >>"$OUT/v19-api.txt" 2>&1
		sleep 3
		bin/ecobpf record -for 20s "$OUT/v19-$v.json" >>"$OUT/v19-record.txt" 2>&1
	done
	bin/ecobpf compare -comm oncampus -rps 40,40 -svg "$OUT/v19.svg" "$OUT/v19-naive.json" "$OUT/v19-optimized.json" >"$OUT/v19-compare.txt" 2>&1
	bin/ecobpf compare "$OUT/v19-naive.json" "$OUT/v19-optimized.json" >"$OUT/v19-compare-all.txt" 2>&1
	race search naive optimized >>"$OUT/v19-api.txt" 2>&1
	curl -s "$U/staff-room/status.json" >"$OUT/v19-race.json"
	stop "$OC" "$SV"
	rm -f "$JAR"
	record V19 "$($CHECK compare "$OUT")"
}
V20() { # ghost joules, the candidates: On Campus with its normal versions, then with the wasteful ones
	local v mode
	serve_up v20-serve.txt
	oncampus_up v20-oncampus.txt
	staffroom_login
	start_bg v20-loadgen.txt bin/loadgen -duration 45s -rate 40 -users 16 -mix notices=2,login=1,search=4,attendance=3,report=1
	for mode in normal wasteful; do
		if [ $mode = wasteful ]; then
			for v in notices:precompress login:everycore search:prefetch attendance:recount report:rebuildall; do
				post variant "{\"slot\":\"${v%:*}\",\"variant\":\"${v#*:}\"}" >>"$OUT/v20-api.txt" 2>&1
			done
		fi
		sleep 4
		bin/ecobpf record -for 15s "$OUT/v20-$mode-run.json" >>"$OUT/v20-record.txt" 2>&1
		curl -s "$API/endpoints?window=15s&comm=oncampus&n=0" >"$OUT/v20-$mode-endpoints.json"
		bin/ecobpf ghosts -json -file "$OUT/v20-$mode-run.json" >"$OUT/v20-$mode.json" 2>&1
		bin/ecobpf ghosts -file "$OUT/v20-$mode-run.json" >"$OUT/v20-$mode.txt" 2>&1
	done
	stop "$LAST" "$OC" "$SV"
	rm -f "$JAR"
	record V20 "$($CHECK ghosts "$OUT")"
}
V38() { # what holds the watts down at full load (PLAN.md, S15 notes)? It collects the clues and names the likely cause
	local busy watts
	if ! turbostat --version >/dev/null 2>&1; then
		record V38 "$(printf 'FAIL\tneeds turbostat: sudo apt install linux-tools-%s linux-tools-common' "$(uname -r)")"
		return
	fi
	scripts/doctor.sh limits >"$OUT/v38-before.txt" 2>&1
	timeout -k 5 20 turbostat --interval 1 --num_iterations 1 >"$OUT/v38-turbostat-all.txt" 2>&1 # it begins with the limits in the CPU's registers
	start_bg v38-turbostat.txt turbostat --quiet --Summary --show PkgWatt,Busy%,Bzy_MHz,PkgTmp --interval 1 --num_iterations 75
	watts=$LAST
	load_cpus 80 v38-stress.txt # longer than the time that a power limit looks back, which is often 28 s
	busy=$LAST
	sleep 60
	scripts/doctor.sh limits >"$OUT/v38-load.txt" 2>&1
	wait "$watts"
	stop "$busy"
	record V38 "$($CHECK limits "$OUT")"
}
V39() { # the review's demo (docs/demo.md), twice: install the agent, find the slow function, race it, fix it, remove the agent
	DEMO_MOCK_WATTS=${VICTUS_SELFTEST_MOCK_WATTS:-} scripts/demo.py check >"$OUT/v39-demo.txt" 2>&1
	record V39 "$($CHECK demo "$OUT")"
}
# ---- "what if": V21 predicts, V22 races ----

# slot:from:to:action:requests per second. "from" is the version that uses more. At these
# rates every version keeps up, on four CPUs too. Fewer pairs: PAIRS="..." before the script.
WHATIF_PAIRS=${PAIRS:-"search:naive:optimized:search:150 search:prefetch:optimized:search:800
	search:allcores:naive:search:150 report:rowbyrow:batched:report:8 report:rebuildall:batched:report:6
	notices:precompress:standard:notices:600 login:everycore:standard:login:14 attendance:recount:standard:attendance:150"}

served() { curl -s -b "$JAR" "$U/staff-room/api/state" | $CHECK served; } # requests and seconds of the running traffic

whatif_run() { # whatif_run NAME SLOT VERSION CMD...: switch, let it settle, run CMD, and note the requests meanwhile
	local before
	post variant "{\"slot\":\"$2\",\"variant\":\"$3\"}" >>"$OUT/whatif-api.txt" 2>&1
	sleep 4
	before=$(served)
	"${@:4}" >>"$OUT/whatif-runs.txt" 2>&1
	echo "$1 $before $(served)" >>"$OUT/whatif-served.txt"
}
V21() { # the predictions, from a short run of both versions of every pair
	local spec slot from to act rate pair v f percent
	serve_up v21-serve.txt
	oncampus_up v21-oncampus.txt
	staffroom_login
	curl -s "$U/staff-room/status.json" >"$OUT/v21-status.json"
	for spec in $WHATIF_PAIRS; do
		IFS=: read -r slot from to act rate <<<"$spec"
		pair=$slot-$from-$to
		post traffic "{\"action\":\"start\",\"users\":16,\"rate\":$rate,\"mix\":{\"$act\":1}}" >>"$OUT/whatif-api.txt" 2>&1
		for v in "$from" "$to"; do
			whatif_run "v21-$pair-$v" "$slot" "$v" bin/ecobpf record -for 12s "$OUT/v21-$pair-$v.json"
			curl -s "$API/functions?window=12s&comm=oncampus&n=0" >"$OUT/v21-$pair-$v-functions.json"
		done
		$CHECK cheaper "$OUT" "$pair" | while read -r f percent; do
			bin/ecobpf whatif -json -comm oncampus -file "$OUT/v21-$pair-$from.json" "$f" "$percent" 2>>"$OUT/whatif-runs.txt"
		done >"$OUT/v21-$pair-whatif.json"
	done
	stop "$OC" "$SV"
	rm -f "$JAR"
	$CHECK predictions "$OUT" >"$OUT/v21-predictions.md"
	record V21 "$($CHECK predicted "$OUT")"
	for spec in $WHATIF_PAIRS; do # the recordings are big, and only the check above reads them
		IFS=: read -r slot from to act rate <<<"$spec"
		gzip -f "$OUT/v21-$slot-$from-$to-$from"*.json "$OUT/v21-$slot-$from-$to-$to"*.json
	done
}
V22() { # the check: the same pairs at the same request rate, and what RAPL shows
	local spec slot from to act rate pair i v pred
	pred=$(ls -td victus/results/*/v21-predictions.md 2>/dev/null | head -n 1)
	if [ -z "$pred" ]; then
		record V22 "$(printf 'FAIL\tno predictions yet: run V21 first')"
		return
	fi
	pred=$(dirname "$pred")
	serve_up v22-serve.txt
	oncampus_up v22-oncampus.txt
	staffroom_login
	curl -s "$API/health" >"$OUT/v22-health.json"
	for spec in $WHATIF_PAIRS; do
		IFS=: read -r slot from to act rate <<<"$spec"
		pair=$slot-$from-$to
		post traffic "{\"action\":\"start\",\"users\":16,\"rate\":$rate,\"mix\":{\"$act\":1}}" >>"$OUT/whatif-api.txt" 2>&1
		i=0
		for v in "$from" "$to" "$to" "$from"; do # in this order, a machine that slowly warms up favours neither
			i=$((i + 1))
			whatif_run "v22-$pair-$i" "$slot" "$v" sleep 16
			curl -s "$API/processes?window=15s&comm=oncampus&n=1" >"$OUT/v22-$pair-$i.json"
		done
	done
	stop "$OC" "$SV"
	rm -f "$JAR"
	$CHECK whatif-table "$OUT" "$pred" >"$OUT/v22-table.md"
	record V22 "$($CHECK whatif "$OUT" "$pred")"
}
# ---- run ----
for t in $TASKS; do
	declare -F "$t" >/dev/null || die "unknown task $t (known: $DEFAULT_TASKS V12, V16 to V27, V29 to V32, V35 to V39; V28 is done by hand)"
done
BEGAN=$(date -u +%Y-%m-%dT%H:%M:%SZ)
summary() {
	echo "# Victus run $BEGAN, commit $COMMIT"
	[ ${#MW[@]} -gt 0 ] && echo "**SELF-TEST WITH MOCK WATTS ($VICTUS_SELFTEST_MOCK_WATTS W): NOT EVIDENCE**"
	echo
	echo "Conditions (scripts/doctor.sh context):"
	echo '```'
	sed -n '/^== context/,/^$/p' "$OUT/conditions.txt" | grep -v -E '^(Flags|Vulnerability|$)' # the limits after it are long
	echo '```'
	echo
	echo "| Task | Result | Key numbers and reasons |"
	echo "|---|---|---|"
	for t in "${ORDER[@]}"; do
		printf '| %s | %s | %s |\n' "$t" "${RES[$t]}" "${NOTE[$t]//|/\\|}"
	done
	echo
	echo "PASS: the automatic criteria hold. FAIL: fix it (VICTUS.md section 5, the task's file in victus/tasks/). CHECK: look at the logs."
}
scripts/doctor.sh >"$OUT/conditions.txt" 2>&1
echo "results in $OUT"
for t in $TASKS; do
	echo "== $t ($(date +%H:%M:%S))"
	"$t"
	summary >"$OUT/summary.md" # after each one, so that a run that is stopped has its results too
done
echo
cat "$OUT/summary.md"
[ ${#MW[@]} -gt 0 ] || printf '\nThis run counts only once it is pushed (VICTUS.md, "MANDATORY"): write its rows under\n"Victus results" in state/victus.md, then commit and push that file and\n%s\n' "$OUT"
fails=0
for t in "${ORDER[@]}"; do [ "${RES[$t]}" = FAIL ] && fails=$((fails + 1)); done
exit $((fails > 0))
