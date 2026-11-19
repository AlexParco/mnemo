#!/usr/bin/env bash
# The negative controls: docs/specs/testing.md, "Negative controls".
#
# Every patch in testdata/mutations/ breaks one behaviour on purpose, and its
# header names the tests that must then fail:
#
#   line 1: Breaks: <what the mutation breaks>
#   line 2: Must fail: go test <package> -run '<tests>' [-count=1]
#
#   scripts/mutate.sh [-j N] [patch ...]   run every control, or only these
#   scripts/mutate.sh --reverse [patch ...] check that no patch applies in reverse
#
# The working tree is never touched. The repository's files as they are now -
# tracked and untracked-but-not-ignored, so uncommitted work is tested exactly
# as it stands - are copied to a temporary directory, and every patch is applied
# and taken back out there. Taking it back out is `git apply -R` of that same
# patch, so nothing that is not the mutation is ever reverted; if that fails,
# the copy is thrown away and made again from the pristine one.
#
# A control counts only when its tests pass without the mutation, so the
# failure is the mutation's: before a patch goes in, its `Must fail` command is
# run on the unpatched copy, and a failure there is BASELINE FAILS. Each
# distinct command is run once per sweep, and only for the patches being checked.
# Both runs get -count=1 (a header's own -count comes after it, and wins): a
# mutation the test binary does not link - code only the mnemo binary the test
# builds for itself reaches - leaves the binary identical, and go test would
# answer the mutated run with the baseline's cached pass.
#
# A control counts only when the test ran and did not pass. A non-zero exit is
# not enough: a mutation that stops the package compiling, and a `Must fail`
# naming a test that does not exist, both come back non-zero while the test
# binary never ran. So a control is ok only when go test exits non-zero, prints
# the FAIL line a test binary that ran prints (`FAIL<tab>pkg<tab>1.23s`, which a
# crash or a timeout prints too), and prints neither `[build failed]`,
# `[setup failed]` nor `no tests to run`.
#
# --reverse is the check before a release: a patch that applies backwards means
# the defect it describes is in the code - a mutation committed by accident.
#
# Written for bash 3.2 as well (macOS), so no mapfile, no associative arrays,
# no `wait -n`.

set -u

usage() {
	cat <<'EOF'
usage: scripts/mutate.sh [-j N] [patch ...]
       scripts/mutate.sh --reverse [patch ...]

With no patch named, every testdata/mutations/*.patch is checked.
  -j N       run N controls at a time, each worker on its own copy (default 1)
  --reverse  fail if any patch applies in reverse (the mutation is in the code)
EOF
}

reverse=0
jobs=1
patches=()
while [ $# -gt 0 ]; do
	case "$1" in
	--reverse) reverse=1 ;;
	-j)
		[ $# -ge 2 ] || { usage >&2; exit 2; }
		jobs=$2
		shift
		;;
	-j*) jobs=${1#-j} ;;
	-h | --help) usage; exit 0 ;;
	--) shift; while [ $# -gt 0 ]; do patches+=("$1"); shift; done; break ;;
	-*) echo "mutate: unknown flag $1" >&2; usage >&2; exit 2 ;;
	*) patches+=("$1") ;;
	esac
	shift
done
case "$jobs" in
'' | *[!0-9]* | 0) echo "mutate: -j needs a positive number, not '$jobs'" >&2; exit 2 ;;
esac

root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel) || {
	echo "mutate: cannot find the repository this script belongs to" >&2
	exit 2
}

# Patches named on the command line are relative to where the command was run.
if [ ${#patches[@]} -eq 0 ]; then
	for p in "$root"/testdata/mutations/*.patch; do
		[ -e "$p" ] && patches+=("$p")
	done
else
	i=0
	while [ $i -lt ${#patches[@]} ]; do
		p=${patches[$i]}
		case "$p" in /*) ;; *) p="$PWD/$p" ;; esac
		[ -f "$p" ] || { echo "mutate: no such patch: ${patches[$i]}" >&2; exit 2; }
		patches[$i]=$p
		i=$((i + 1))
	done
fi
[ ${#patches[@]} -gt 0 ] || { echo "mutate: no patches to check" >&2; exit 2; }

tmp=$(mktemp -d "${TMPDIR:-/tmp}/mnemo-mutate.XXXXXX") || exit 2
# Every worker runs in a process group of its own, whose id is its pid, so that
# stopping the sweep stops the go test it is running and that test's binary as
# well. Killing only the worker's shell left those running, and writing into a
# temporary directory that had just been deleted. The groups are told to stop,
# and whatever is still there three seconds later is killed; only then is the
# directory removed. Not an interrupt: a sweep started in the background has
# SIGINT ignored, and so does everything it starts. go test's own scratch files
# go under the directory too (GOTMPDIR), so a go test stopped halfway leaves
# none behind.
workers=""
cleanup() {
	local pid tries
	for pid in $workers; do kill -TERM -- "-$pid" 2>/dev/null; done
	for pid in $workers; do
		tries=0
		while kill -0 -- "-$pid" 2>/dev/null && [ $tries -lt 50 ]; do
			[ $tries -eq 30 ] && kill -KILL -- "-$pid" 2>/dev/null
			sleep 0.1
			tries=$((tries + 1))
		done
	done
	wait 2>/dev/null
	chmod -R u+w "$tmp" 2>/dev/null
	rm -rf "$tmp"
}
trap cleanup EXIT
mkdir -p "$tmp/gotmp" && export GOTMPDIR="$tmp/gotmp"
trap 'exit 130' INT
trap 'exit 143' TERM

# git apply in a directory that is not a repository behaves like patch(1), but
# only if git does not find a repository further up; the copy must never be
# taken for part of one.
gapply() {
	(cd "$1" && shift && GIT_CEILING_DIRECTORIES=$(dirname "$PWD") git apply "$@")
}

# copy SRC DEST: the files listed in $tmp/files, from SRC into DEST.
copy() {
	mkdir -p "$2" &&
		(cd "$1" && tar --null -T "$tmp/files" -cf -) | (cd "$2" && tar -xf -)
}

# The list is taken once, so every copy is the same snapshot. A tracked file
# deleted in the working tree is listed by git but is not there to copy.
(cd "$root" && git ls-files -co --exclude-standard -z) |
	while IFS= read -r -d '' f; do
		if [ -e "$root/$f" ] || [ -L "$root/$f" ]; then printf '%s\0' "$f"; fi
	done >"$tmp/files"
copy "$root" "$tmp/pristine" || { echo "mutate: could not copy the repository" >&2; exit 2; }

if [ $reverse -eq 1 ]; then
	bad=0
	for p in "${patches[@]}"; do
		name=$(basename "$p" .patch)
		if gapply "$tmp/pristine" --check -R "$p" 2>/dev/null; then
			echo "APPLIES IN REVERSE: $name - the mutation is in the code"
			bad=$((bad + 1))
		else
			echo "ok $name"
		fi
	done
	echo
	echo "reverse: ${#patches[@]} patches, $bad apply in reverse"
	[ $bad -eq 0 ]
	exit
fi

# parse_must PATCH: put the go test arguments of line 2 in $args, or put why
# not in $why and return 1. (Not run in a subshell: $args has to survive.) The line is never evaluated: it is split on blanks, a word
# may be wrapped whole in single quotes, and only the flags a control needs are
# accepted - nothing that would run another program (-exec, -toolexec) or write
# somewhere (-o, -c).
word_re='^[A-Za-z0-9_./=^$|()?*+,:-]+$'
pkg_re='^\./[A-Za-z0-9_./-]*$'
parse_must() {
	local first second rest tok seen_run want_value
	first=$(sed -n 1p "$1")
	second=$(sed -n 2p "$1")
	case "$first" in "Breaks: "?*) ;; *) why="line 1 is not 'Breaks: <what>'"; return 1 ;; esac
	case "$second" in "Must fail: go test "?*) ;; *) why="line 2 is not 'Must fail: go test ...'"; return 1 ;; esac
	rest=${second#Must fail: go test }
	args=()
	seen_run=0
	want_value=0
	set -f
	for tok in $rest; do
		case "$tok" in
		\'*\')
			tok=${tok#\'}
			tok=${tok%\'}
			;;
		esac
		if ! [[ $tok =~ $word_re ]]; then
			set +f
			why="line 2 has a word that is not plain: $tok"
			return 1
		fi
		if [ $want_value -eq 1 ]; then
			want_value=0
		elif [ "$tok" = "-run" ]; then
			want_value=1
			seen_run=1
		else
			case "$tok" in
			-run=?*) seen_run=1 ;;
			-count=[0-9]* | -v | -short | -race | -timeout=[0-9]*) ;;
			-*)
				set +f
				why="line 2 has a flag the runner does not accept: $tok"
				return 1
				;;
			*)
				if ! [[ $tok =~ $pkg_re ]]; then
					set +f
					why="line 2 names something that is not a package in this module: $tok"
					return 1
				fi
				;;
			esac
		fi
		args+=("$tok")
	done
	set +f
	if [ $want_value -eq 1 ] || [ $seen_run -eq 0 ]; then
		why="line 2 does not name the tests with -run"
		return 1
	fi
	return 0
}

# baseline DIR LOG: run the parsed `Must fail` command on DIR, which holds the
# unpatched files, and return 0 when it passes. The result is kept under the
# command, so the next control that names the same tests does not run them
# again; two workers that reach it at once both run it and agree. LOG gets the
# output when it fails.
baseline() {
	local dir=$1 log=$2 key result
	key=$(printf '%s\n' "${args[@]}" | cksum | tr ' ' _)
	if [ ! -e "$tmp/baseline/$key" ]; then
		if (cd "$dir" && go test -count=1 "${args[@]}") >"$tmp/baseline/$key.log.${dir##*/}" 2>&1; then
			result=pass
		else
			result=fail
		fi
		mv "$tmp/baseline/$key.log.${dir##*/}" "$tmp/baseline/$key.log"
		echo $result >"$tmp/baseline/$key.${dir##*/}"
		mv "$tmp/baseline/$key.${dir##*/}" "$tmp/baseline/$key"
	fi
	[ "$(cat "$tmp/baseline/$key")" = pass ] && return 0
	cp "$tmp/baseline/$key.log" "$log"
	return 1
}

# control DIR PATCH LOG: print one result line; return 0 for ok.
control() {
	local dir=$1 p=$2 log=$3 name why st
	name=$(basename "$p" .patch)
	if ! parse_must "$p"; then
		echo "BAD HEADER: $name - $why"
		return 1
	fi
	if ! gapply "$dir" --check "$p" 2>"$log"; then
		echo "DOES NOT APPLY: $name"
		return 1
	fi
	if ! baseline "$dir" "$log"; then
		echo "BASELINE FAILS: $name - its tests fail without the mutation"
		return 1
	fi
	gapply "$dir" "$p" 2>"$log" || { echo "DOES NOT APPLY: $name"; return 1; }
	(cd "$dir" && go test -count=1 "${args[@]}") >"$log" 2>&1
	st=$?
	if ! gapply "$dir" -R "$p" 2>/dev/null; then
		# Something besides the patch changed the files it touches; start over
		# from the pristine copy rather than guess.
		chmod -R u+w "$dir" 2>/dev/null
		rm -rf "$dir"
		copy "$tmp/pristine" "$dir"
	fi
	if grep -q '\[build failed\]' "$log"; then
		echo "DID NOT RUN (build): $name"
	elif grep -q '\[setup failed\]' "$log"; then
		echo "DID NOT RUN (setup): $name"
	elif grep -q 'no tests to run' "$log"; then
		echo "DID NOT RUN (no such test): $name"
	elif [ $st -eq 0 ]; then
		echo "DID NOT FAIL: $name"
	elif grep -Eq "^FAIL	[^[:space:]]+	[0-9.]+s\$" "$log"; then
		echo "ok $name"
		return 0
	else
		echo "DID NOT RUN (no test binary failed): $name"
	fi
	return 1
}

# Worker n takes every jobs-th patch starting at n, on its own copy.
worker() {
	local n=$1 dir="$tmp/w$1" i=$1 p name line
	copy "$tmp/pristine" "$dir" || { echo "mutate: could not copy for worker $n" >&2; return 2; }
	while [ $i -lt ${#patches[@]} ]; do
		p=${patches[$i]}
		name=$(basename "$p" .patch)
		line=$(control "$dir" "$p" "$tmp/logs/$name.log")
		echo "$line"
		printf '%s\t%s\n' "$name" "$line" >>"$tmp/results.$n"
		i=$((i + jobs))
	done
}

mkdir -p "$tmp/logs" "$tmp/baseline"
n=0
set -m # each worker its own process group; see cleanup
while [ $n -lt $jobs ] && [ $n -lt ${#patches[@]} ]; do
	: >"$tmp/results.$n"
	worker $n &
	workers="$workers $!"
	n=$((n + 1))
done
set +m
wstatus=0
for pid in $workers; do wait "$pid" || wstatus=1; done
workers=""

cat "$tmp"/results.* | sort >"$tmp/all"
total=$(wc -l <"$tmp/all" | tr -d ' ')
okc=$(cut -f2- "$tmp/all" | grep -c '^ok ')
bad=$((total - okc))

if [ $bad -gt 0 ]; then
	echo
	echo "== what the bad controls printed (last 20 lines each)"
	grep -v '	ok ' "$tmp/all" | while IFS='	' read -r name line; do
		echo
		echo "-- $line"
		[ -s "$tmp/logs/$name.log" ] && tail -n 20 "$tmp/logs/$name.log"
	done
	echo
	grep -v '	ok ' "$tmp/all" | cut -f2- | sed 's/: .*//' | sort | uniq -c
fi
echo
echo "controls: ${#patches[@]} patches, $total checked, $okc ok, $bad bad"
[ $wstatus -eq 0 ] && [ $total -eq ${#patches[@]} ] && [ $bad -eq 0 ]
