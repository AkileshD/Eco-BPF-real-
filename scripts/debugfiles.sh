#!/usr/bin/env bash
# debugfiles.sh FILE...: gets the function names of installed programs and libraries, so
# that EcoBPF can show them. Distributions strip the names from what they install and keep
# them in debug files, which belong to exactly one build.
#
#   sudo scripts/debugfiles.sh /usr/bin/redis-server /usr/lib/postgresql/16/bin/postgres
#
# The C library works too: /usr/lib/x86_64-linux-gnu/libc.so.6. Restart the agent
# afterwards. Needs curl and readelf (package binutils).
set -uo pipefail
if [ $# = 0 ]; then
	sed -n '2,/^set/s/^# \{0,1\}//p' "$0"
	exit 2
fi
. /etc/os-release
get() { curl -fsSL --connect-timeout 10 --max-time 300 "$@"; }

# from_launchpad FILE DEBUGFILE: Ubuntu's debug-file server often lacks the newest
# security updates. Launchpad, where Ubuntu builds its packages, has every version.
from_launchpad() {
	local api=https://api.launchpad.net/devel/ubuntu file arch pkg debug version entry url
	file=$(readlink -f "$1") arch=$(dpkg --print-architecture)
	# Before 24.04, dpkg lists some files under /lib, which is a link to /usr/lib.
	pkg=$({ dpkg -S "$file" || dpkg -S "${file#/usr}"; } 2>/dev/null | head -n 1 | cut -d : -f 1)
	version=$(dpkg-query -W -f '${Version}' "$pkg:$arch" 2>/dev/null) || return
	debug=$pkg-dbgsym
	[ "$pkg" = libc6 ] && debug=libc6-dbg # the C library's has a name of its own
	entry=$(get -G "$api/+archive/primary" -d ws.op=getPublishedBinaries -d exact_match=true \
		-d "binary_name=$debug" --data-urlencode "version=$version" \
		-d "distro_arch_series=$api/$VERSION_CODENAME/$arch" |
		grep -o '"self_link": "[^"]*' | head -n 1 | cut -d '"' -f 4)
	[ -n "$entry" ] || return
	url=$(get "$entry?ws.op=binaryFileUrls" | grep -o 'http[^"]*' | head -n 1)
	[ -n "$url" ] || return
	# Only the one file comes out of the package; nothing gets installed.
	get -o "$tmp/ddeb" "https://${url#*://}" && dpkg-deb --fsys-tarfile "$tmp/ddeb" | tar -xO ".$2"
}

# from_debuginfod BUILDID: other distributions answer by build ID.
from_debuginfod() { get "https://debuginfod.elfutils.org/buildid/$1/debuginfo"; }

tmp=$(mktemp -d) && trap 'rm -rf "$tmp"' EXIT || exit 1
failed=0
for f in "$@"; do
	id=$(readelf -n "$f" | awk '/Build ID:/ {print $3}')
	to=/usr/lib/debug/.build-id/${id:0:2}/${id:2}.debug
	if [ -z "$id" ]; then
		echo "$f: has no build ID"
		failed=1
	elif [ -e "$to" ]; then
		echo "$f: already there"
	elif { if [ "$ID" = ubuntu ]; then from_launchpad "$f" "$to"; else from_debuginfod "$id"; fi; } >"$tmp/debug" && [ -s "$tmp/debug" ]; then
		install -D -m 644 "$tmp/debug" "$to"
		echo "$f: got $(du -h "$to" | cut -f 1)B, $to"
	else
		echo "$f: no debug file found for build $id"
		failed=1
	fi
done
exit $failed
