#!/bin/sh
# Installs the Uptime companion on macOS or Linux.
#
#   curl -fsSL https://uptime.nuxx.lol/install.sh | sh
#
# It downloads the release for this computer from
# https://github.com/nuxx-3054747/uptime-companion/releases, checks it against the release's
# checksums.txt, and puts the one file in ~/.local/bin. Nothing runs as root, and nothing is
# started. Read it first if you like: this is the whole of it.
#
# Settings, all optional:
#   UPTIME_COMPANION_VERSION=v1.2.3   a particular release instead of the latest
#   UPTIME_COMPANION_DIR=/some/dir    where to put it instead of ~/.local/bin
set -eu

repo="nuxx-3054747/uptime-companion"
name="uptime-companion"

fail() {
	echo "Error: $*" >&2
	exit 1
}

case "$(uname -s)" in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) fail "this installer is for macOS and Linux. On Windows, see https://github.com/$repo#install" ;;
esac

case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "there is no build for $(uname -m) processors. You can build it from source: https://github.com/$repo" ;;
esac

# A Mac running this under Rosetta reports x86_64; it should get the native build.
if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
	arch=arm64
fi

version="${UPTIME_COMPANION_VERSION:-latest}"
if [ "$version" = latest ]; then
	base="https://github.com/$repo/releases/latest/download"
else
	base="https://github.com/$repo/releases/download/$version"
fi
dir="${UPTIME_COMPANION_DIR:-$HOME/.local/bin}"
archive="${name}_${os}_${arch}.tar.gz"

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL --proto '=https' --tlsv1.2 -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	# BusyBox wget, as on Alpine, has no --https-only.
	if wget --help 2>&1 | grep -q -- --https-only; then
		fetch() { wget -q --https-only -O "$2" "$1"; }
	else
		fetch() { wget -q -O "$2" "$1"; }
	fi
else
	fail "this needs curl or wget"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	fail "this needs sha256sum or shasum to check the download"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

echo "Downloading $archive ($version)"
fetch "$base/$archive" "$tmp/$archive" || fail "couldn't download $base/$archive"
fetch "$base/checksums.txt" "$tmp/checksums.txt" || fail "couldn't download $base/checksums.txt"

want="$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")"
[ -n "$want" ] || fail "checksums.txt has no line for $archive"
got="$(sha256 "$tmp/$archive")"
[ "$got" = "$want" ] || fail "the download doesn't match its checksum, so it wasn't installed (expected $want, got $got)"
echo "Checksum matches: $got"

tar -xzf "$tmp/$archive" -C "$tmp" "$name"
mkdir -p "$dir"
# Replace rather than overwrite, so a companion that is running keeps working until restarted.
mv -f "$tmp/$name" "$dir/$name.new"
chmod 755 "$dir/$name.new"
mv -f "$dir/$name.new" "$dir/$name"

echo "Installed $("$dir/$name" -version) in $dir"
case ":$PATH:" in
*":$dir:"*) run="$name" ;;
*)
	run="$dir/$name"
	echo
	echo "$dir isn't on your PATH. To run it by name, add this line to your shell's startup file:"
	echo "  export PATH=\"$dir:\$PATH\""
	;;
esac
echo
echo "Start it with:  $run"
echo "It shows a code to enter on the website, then keeps running while you play."
