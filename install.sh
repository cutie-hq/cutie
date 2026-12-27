#!/bin/sh
# Installs qt, cutie's command, from a GitHub release:
#
#   curl -fsSL https://cutie.sh/install.sh | sh
#
# It picks the archive for this OS and CPU (Linux or macOS, amd64 or arm64),
# checks it against the release's checksums.txt, and puts qt in ~/.local/bin
# (/usr/local/bin as root). Settings, all optional:
#   CUTIE_VERSION       a release such as 0.10.0 (default: the latest)
#   CUTIE_BIN_DIR       where to put qt
#   CUTIE_DOWNLOAD_URL  a mirror of the release's files, used as is
set -eu

repo=cutie-hq/cutie

fail() {
	echo "install.sh: $*" >&2
	exit 1
}

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
MINGW* | MSYS* | CYGWIN*) fail "on Windows, run this in PowerShell instead: irm https://cutie.sh/install.ps1 | iex" ;;
*) fail "qt is built for Linux and macOS, not $(uname -s)" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "qt is built for amd64 and arm64, not $(uname -m)" ;;
esac

if [ -n "${CUTIE_DOWNLOAD_URL:-}" ]; then
	base=$CUTIE_DOWNLOAD_URL
elif [ -n "${CUTIE_VERSION:-}" ]; then
	base=https://github.com/$repo/releases/download/v${CUTIE_VERSION#v}
else
	base=https://github.com/$repo/releases/latest/download
fi
if [ -z "${CUTIE_BIN_DIR:-}" ]; then
	if [ "$(id -u)" = 0 ]; then CUTIE_BIN_DIR=/usr/local/bin; else CUTIE_BIN_DIR=$HOME/.local/bin; fi
fi

fetch() { # url file
	if command -v curl >/dev/null; then
		curl -fsSL -o "$2" "$1"
	elif command -v wget >/dev/null; then
		wget -qO "$2" "$1"
	else
		fail "needs curl or wget"
	fi || fail "could not download $1"
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
archive=cutie_${os}_${arch}.tar.gz

echo "Downloading $base/$archive"
fetch "$base/$archive" "$tmp/$archive"
fetch "$base/checksums.txt" "$tmp/checksums.txt"

want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$want" ] || fail "checksums.txt does not list $archive"
if command -v sha256sum >/dev/null; then
	got=$(sha256sum "$tmp/$archive" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$tmp/$archive" | awk '{ print $1 }')
fi
[ "$got" = "$want" ] || fail "checksum mismatch for $archive: the download is corrupt or was tampered with"

tar -xzf "$tmp/$archive" -C "$tmp" qt
# Run it before it replaces anything: Linux builds need glibc 2.28+ (not
# Alpine's musl), macOS builds need macOS 12+.
version=$("$tmp/qt" --version 2>/dev/null) || fail "this qt can't run here: it needs Linux with glibc 2.28 or newer, or macOS 12 or newer"
mkdir -p "$CUTIE_BIN_DIR" || fail "cannot create $CUTIE_BIN_DIR: set CUTIE_BIN_DIR, or run as root"
# Write beside the target, then rename over it, so a running qt is never
# left half-written.
new=$CUTIE_BIN_DIR/.qt.new.$$
cp "$tmp/qt" "$new" 2>/dev/null || fail "cannot write to $CUTIE_BIN_DIR: set CUTIE_BIN_DIR, or run as root"
chmod 755 "$new"
mv -f "$new" "$CUTIE_BIN_DIR/qt"

echo "Installed $version to $CUTIE_BIN_DIR/qt"
case :$PATH: in
*:"$CUTIE_BIN_DIR":*) ;;
*) echo "$CUTIE_BIN_DIR is not on your PATH: add it in your shell's profile." ;;
esac
echo "Next: qt init in a repo makes a board, then qt mcp setup connects your agents."
