#!/bin/sh
# Builds and installs MakeMKV on Debian, Ubuntu and Fedora, which don't have a
# package of it. Run it as a normal user; it asks for the password (sudo), and
# for your consent to MakeMKV's license. Run it again to update.
set -eu

site=https://www.makemkv.com/download
sudo=sudo
[ "$(id -u)" != 0 ] || sudo=

if command -v apt-get >/dev/null; then
	$sudo apt-get update
	$sudo apt-get install -y build-essential pkg-config libssl-dev libexpat1-dev libavcodec-dev zlib1g-dev less curl ca-certificates
elif command -v dnf >/dev/null; then
	# MakeMKV can't be built with the ffmpeg 9 of Fedora.
	$sudo dnf install -y gcc gcc-c++ make openssl-devel expat-devel zlib-devel compat-ffmpeg4-devel less which curl tar gzip || {
		echo "compat-ffmpeg4-devel is in RPM Fusion, see https://rpmfusion.org/Configuration" >&2
		exit 1
	}
else
	echo "This only works on Debian, Ubuntu and Fedora." >&2
	exit 1
fi

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
trap 'exit 1' INT TERM HUP
cd "$dir"

version=${1:-$(curl -fsSL $site/ | sed -n 's/.*makemkv-sha-\([0-9.]*\)\.txt.*/\1/p' | head -n 1)}
[ -n "$version" ] || { echo "can't find out the current version, give it as an argument" >&2; exit 1; }
echo "MakeMKV $version"
curl -fsSL -o sums "$site/makemkv-sha-$version.txt"
for part in oss bin; do
	file=makemkv-$part-$version.tar.gz
	curl -fL --progress-bar -o "$file" "$site/$file"
	grep " [*]\{0,1\}$file\$" sums | tr -d '\r' >sum
	sha256sum -c sum
	tar -xzf "$file"
done

(
	cd "makemkv-oss-$version"
	./configure --disable-gui
	make -j"$(nproc)"
	$sudo make install
) >log 2>&1 || { tail -n 30 log; exit 1; }
cd "makemkv-bin-$version"
make # shows the license
$sudo make install >/dev/null
$sudo ldconfig
echo "MakeMKV $version is installed."
