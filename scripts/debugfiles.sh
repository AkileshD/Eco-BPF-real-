#!/usr/bin/env bash
# debugfiles.sh FILE...: gets the function names of installed programs and libraries, so
# that EcoBPF can show them. Distributions strip the names from what they install and keep
# them in debug files. Their debuginfod server hands those out by the build ID in each file.
#
#   sudo scripts/debugfiles.sh /usr/bin/redis-server /usr/lib/postgresql/16/bin/postgres
#
# Restart the agent afterwards. Needs curl and readelf (package binutils).
# DEBUGINFOD_URL names another server.
set -uo pipefail
if [ $# = 0 ]; then
	sed -n '2,/^set/s/^# \{0,1\}//p' "$0"
	exit 2
fi
. /etc/os-release
case $ID in
ubuntu) server=https://debuginfod.ubuntu.com ;;
*) server=https://debuginfod.elfutils.org ;; # passes the question on to other distributions' servers
esac
server=${DEBUGINFOD_URL:-$server}
failed=0
for f in "$@"; do
	id=$(readelf -n "$f" | awk '/Build ID:/ {print $3}')
	to=/usr/lib/debug/.build-id/${id:0:2}/${id:2}.debug
	if [ -z "$id" ]; then
		echo "$f: has no build ID"
		failed=1
	elif [ -e "$to" ]; then
		echo "$f: already there"
	elif curl -fsSL --retry 3 --create-dirs -o "$to.part" "$server/buildid/$id/debuginfo" && mv "$to.part" "$to"; then
		echo "$f: got $(du -h "$to" | cut -f1)B, $to"
	else
		rm -f "$to.part"
		echo "$f: $server has nothing for build $id"
		failed=1
	fi
done
exit $failed
