#!/bin/sh
# Install mnemo on Linux or macOS.
#
#   curl -fsSL https://raw.githubusercontent.com/AlexParco/mnemo/main/install.sh | sh
#
# It downloads one release archive, verifies it against the checksums published
# beside it, and puts the binary in a directory this user owns. It never uses
# sudo and it never touches anything else.
#
# Environment:
#   MNEMO_VERSION       the version to install, with or without its v; default
#                       is the latest release
#   MNEMO_INSTALL_DIR   where to put the binary; default ~/.local/bin
#   MNEMO_BASE_URL      where the release archives hang; scripts/test-install.sh
#                       points it at a fake release on disk. An installer that
#                       can only be exercised against GitHub is an installer
#                       nobody tests.
#   MNEMO_LATEST_URL    what answers with the latest release
set -eu

REPO=AlexParco/mnemo
BASE_URL=${MNEMO_BASE_URL:-https://github.com/$REPO/releases/download}
LATEST_URL=${MNEMO_LATEST_URL:-https://api.github.com/repos/$REPO/releases/latest}
INSTALL_DIR=${MNEMO_INSTALL_DIR:-$HOME/.local/bin}

say() { printf '%s\n' "$*"; }
stop() { printf 'install: %s\n' "$*" >&2; exit 1; }

# --- what this machine is ---------------------------------------------------
# The names are Go's, because the archives are named after Go's.
case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) stop "mnemo has no build for $(uname -s). The releases are at https://github.com/$REPO/releases" ;;
esac
case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) stop "mnemo has no build for $(uname -m). The releases are at https://github.com/$REPO/releases" ;;
esac

# --- the tools this needs ---------------------------------------------------
if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL "$1" -o "$2"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -qO "$2" "$1"; }
else
	stop "this needs curl or wget, and neither is installed"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	stop "this needs sha256sum or shasum to verify the download, and neither is installed"
fi

# --- which version ----------------------------------------------------------
version=${MNEMO_VERSION:-}
if [ -z "$version" ]; then
	latest=$(fetch "$LATEST_URL" /dev/stdout 2>/dev/null) ||
		stop "asking $LATEST_URL which version is the newest failed. Name one with MNEMO_VERSION."
	version=$(printf '%s' "$latest" | tr ',' '\n' | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)
	[ -n "$version" ] ||
		stop "$LATEST_URL did not answer with a release, so mnemo cannot tell which version is the newest. Name one with MNEMO_VERSION."
fi
# The tag carries its v and the file names do not, so both are kept.
tag=v${version#v}
version=${version#v}

# --- download and verify ----------------------------------------------------
archive=mnemo_${version}_${os}_${arch}.tar.gz
work=$(mktemp -d "${TMPDIR:-/tmp}/mnemo-install.XXXXXX")
trap 'rm -rf "$work"' EXIT INT TERM

say "Downloading mnemo $version for $os/$arch"
fetch "$BASE_URL/$tag/$archive" "$work/$archive" ||
	stop "downloading $archive failed. Check that $tag is a release that has a build for $os/$arch."
fetch "$BASE_URL/$tag/checksums.txt" "$work/checksums.txt" ||
	stop "downloading the checksums for $tag failed, so the download cannot be verified and nothing was installed."

want=$(sed -n "s/^\([0-9a-f]\{64\}\)[[:space:]][[:space:]]*\*\{0,1\}${archive}\$/\1/p" "$work/checksums.txt" | head -n1)
[ -n "$want" ] ||
	stop "checksums.txt for $tag does not list $archive, so the download cannot be verified and nothing was installed."
got=$(sha256 "$work/$archive")
if [ "$got" != "$want" ]; then
	stop "$archive does not match its published checksum, so nothing was installed.
  published $want
  this file $got
Either the download is damaged or it is not the file that was published. Try again, and if it keeps
failing, say so at https://github.com/$REPO/issues rather than installing it."
fi

# --- install ----------------------------------------------------------------
tar -xzf "$work/$archive" -C "$work" ||
	stop "unpacking $archive failed, so nothing was installed."
[ -f "$work/mnemo" ] ||
	stop "$archive holds no mnemo binary, so it is not a mnemo release archive and nothing was installed."

mkdir -p "$INSTALL_DIR" || stop "$INSTALL_DIR could not be created. Set MNEMO_INSTALL_DIR to a directory you own."
# Written next to the target and renamed over it, so a mnemo that is running
# right now keeps the file it started with.
install_path=$INSTALL_DIR/mnemo
cp "$work/mnemo" "$install_path.new" || stop "writing to $INSTALL_DIR failed. Set MNEMO_INSTALL_DIR to a directory you own."
chmod 0755 "$install_path.new"
mv "$install_path.new" "$install_path"

say "Installed mnemo $version to $install_path"

# --- is it reachable --------------------------------------------------------
case ":$PATH:" in
	*":$INSTALL_DIR:"*)
		# On the PATH is not enough when an older mnemo sits earlier on it.
		found=$(command -v mnemo 2>/dev/null || true)
		if [ -n "$found" ] && [ "$found" != "$install_path" ]; then
			say ""
			say "Another mnemo comes first on your PATH, so typing mnemo runs $found, not this one."
			say "Remove it, or move $INSTALL_DIR ahead of it."
		fi
		;;
	*)
		say ""
		say "$INSTALL_DIR is not on your PATH. Add this line to your shell's startup file:"
		say ""
		say "  export PATH=\"$INSTALL_DIR:\$PATH\""
		;;
esac

say ""
say "Next: mnemo mcp add"
