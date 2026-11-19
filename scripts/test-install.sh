#!/usr/bin/env bash
# The test for install.sh: docs/specs/release.md, "install.sh".
#
#   scripts/test-install.sh
#
# It builds a fake release on disk - an archive for every os/arch the installer
# can ask for, and the checksums.txt beside them, laid out as GitHub lays them
# out - and runs install.sh against it with MNEMO_BASE_URL=file://... It checks
# that a good archive installs, and that an archive that does not match its
# checksum, or that the checksums do not list, is refused with nothing written.
#
# install.sh is run by every POSIX shell found here among sh and dash, since
# `curl | sh` runs it under whatever sh is: dash on Debian and Ubuntu.
# It needs curl, as install.sh's file:// download goes through it.

set -u

root=$(cd "$(dirname "$0")/.." && pwd)
installer=$root/install.sh
command -v curl >/dev/null 2>&1 || { echo "test-install: needs curl" >&2; exit 2; }

tmp=$(mktemp -d "${TMPDIR:-/tmp}/mnemo-test-install.XXXXXX") || exit 2
trap 'rm -rf "$tmp"' EXIT

fails=0
fail() { echo "FAIL: $*"; fails=$((fails + 1)); }

sha() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# release DIR VERSION: a release of VERSION under DIR/vVERSION, whose mnemo
# prints "fake mnemo VERSION".
release() {
	local dir=$1/v$2 stage=$tmp/stage os arch name
	mkdir -p "$dir" "$stage"
	printf '#!/bin/sh\necho fake mnemo %s\n' "$2" >"$stage/mnemo"
	chmod 0755 "$stage/mnemo"
	echo licence >"$stage/LICENSE"
	: >"$dir/checksums.txt"
	for os in linux darwin; do
		for arch in amd64 arm64; do
			name=mnemo_$2_${os}_${arch}.tar.gz
			tar -czf "$dir/$name" -C "$stage" mnemo LICENSE
			printf '%s  %s\n' "$(sha "$dir/$name")" "$name" >>"$dir/checksums.txt"
		done
	done
	rm -rf "$stage"
}

# run SHELL CASE [VAR=VALUE...]: run the installer into $tmp/CASE/bin, with
# its output in $tmp/CASE/out and its status in $st.
run() {
	local shell=$1 case=$2
	shift 2
	mkdir -p "$tmp/$case"
	env HOME="$tmp/$case" MNEMO_BASE_URL="file://$tmp/releases" MNEMO_INSTALL_DIR="$tmp/$case/bin" "$@" \
		"$shell" "$installer" >"$tmp/$case/out" 2>&1
	st=$?
}

release "$tmp/releases" 9.9.9
release "$tmp/releases" 9.9.8
printf '{"url":"x","tag_name":"v9.9.9","name":"v9.9.9"}\n' >"$tmp/latest.json"

# The tampered release: v9.9.7's archives replaced, after their checksums were
# taken, by archives that unpack perfectly well - so only the checksum stops them.
release "$tmp/releases" 9.9.7
for a in "$tmp"/releases/v9.9.7/*.tar.gz; do
	b=$(basename "$a")
	cp "$tmp/releases/v9.9.8/${b/9.9.7/9.9.8}" "$a"
done
# The unlisted release: v9.9.6's checksums name none of its archives.
release "$tmp/releases" 9.9.6
: >"$tmp/releases/v9.9.6/checksums.txt"

shells=sh
if command -v dash >/dev/null 2>&1; then shells="$shells dash"; fi

for shell in $shells; do
	echo "== install.sh under $shell"
	n=0
	c() { n=$((n + 1)); case=$shell-$n; }

	c
	run "$shell" "$case" MNEMO_VERSION=v9.9.8
	if [ $st -ne 0 ]; then
		fail "$shell: a good archive did not install: $(cat "$tmp/$case/out")"
	elif [ "$("$tmp/$case/bin/mnemo")" != "fake mnemo 9.9.8" ]; then
		fail "$shell: the installed binary is not the one in the archive"
	else
		echo "ok a good archive installs"
	fi
	[ -e "$tmp/$case/bin/mnemo.new" ] && fail "$shell: the temporary copy was left beside the binary"

	c
	run "$shell" "$case" MNEMO_LATEST_URL="file://$tmp/latest.json"
	if [ $st -ne 0 ] || [ "$("$tmp/$case/bin/mnemo" 2>&1)" != "fake mnemo 9.9.9" ]; then
		fail "$shell: without MNEMO_VERSION the latest release was not installed: $(cat "$tmp/$case/out")"
	else
		echo "ok the latest release is what installs by default"
	fi

	for bad in 9.9.7:"does not match its published checksum" 9.9.6:"does not list"; do
		c
		run "$shell" "$case" MNEMO_VERSION=${bad%%:*}
		if [ $st -eq 0 ]; then
			fail "$shell: v${bad%%:*} installed although it should have been refused"
		elif ! grep -q "${bad#*:}" "$tmp/$case/out"; then
			fail "$shell: v${bad%%:*} was refused without saying why: $(cat "$tmp/$case/out")"
		elif [ -e "$tmp/$case/bin" ]; then
			fail "$shell: v${bad%%:*} was refused but something was written to the install directory"
		else
			echo "ok v${bad%%:*} is refused and nothing is written (${bad#*:})"
		fi
	done

	# An older mnemo earlier on the PATH wins, and the installer says so.
	c
	mkdir -p "$tmp/$case/old"
	printf '#!/bin/sh\necho old\n' >"$tmp/$case/old/mnemo"
	chmod 0755 "$tmp/$case/old/mnemo"
	run "$shell" "$case" MNEMO_VERSION=9.9.9 PATH="$tmp/$case/old:$tmp/$case/bin:$PATH"
	if [ $st -ne 0 ] || ! grep -q "runs $tmp/$case/old/mnemo, not this one" "$tmp/$case/out"; then
		fail "$shell: an earlier mnemo on the PATH was not named: $(cat "$tmp/$case/out")"
	else
		echo "ok an older mnemo earlier on the PATH is named"
	fi
done

echo
if [ $fails -gt 0 ]; then
	echo "test-install: $fails failed"
	exit 1
fi
echo "test-install: ok"
