#!/bin/sh
# Tests a package in a clean container, see "make test-deb" and "make test-rpm". /t
# has the package, one with a lower version, and the compiled tests. $1 is the version.
set -eu

step() { echo "== $*"; }
fail() { echo "FAILED: $*"; exit 1; }
quiet() { "$@" >/tmp/log 2>&1 || { tail -n 30 /tmp/log; fail "$*"; }; }
user() { su - user -c "$1"; }

if command -v apt-get >/dev/null; then
	export DEBIAN_FRONTEND=noninteractive
	type=deb zsh=/usr/share/zsh/vendor-completions
	install() { quiet apt-get install -y --no-install-recommends "$@"; }
	remove() { quiet apt-get purge -y doener; }
	files() { dpkg -L doener; }
	quiet apt-get update
else
	type=rpm zsh=/usr/share/zsh/site-functions
	install() { quiet dnf install -y --setopt=install_weak_deps=False --allowerasing "$@"; }
	remove() { quiet dnf remove -y doener; }
	files() { rpm -ql doener; }
	install ffmpeg-free # Fedora's desktop has it, and the package has to replace it
	install "https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm"
fi
useradd -m user

step "install the old version"
install /t/old.$type
grep -q "doener needs MakeMKV" /tmp/log || fail "no hint about MakeMKV"
user "doener config init" >/dev/null
user "mkdir -p .local/state/doener/jobs && touch .local/state/doener/jobs/mine"

step "update"
install /t/doener.$type
if grep -q "doener needs MakeMKV" /tmp/log; then fail "the hint is repeated"; fi
user "doener version" | grep -F "doener $1 (" || fail "wrong version: $(user "doener version")"

step "dependencies"
user "doener doctor" >/tmp/doctor || true # there is no drive
for tool in cdparanoia ffmpeg ffprobe flac metaflac eject HandBrakeCLI fpcalc; do
	grep -qx "✓ $tool" /tmp/doctor || { cat /tmp/doctor; fail "$tool"; }
done
grep "executable file not found" /tmp/doctor | grep -v "^✗ makemkvcon:" && fail "a dependency is missing"

step "tests with the tools of the package"
for t in engine media; do
	user "mkdir -p $t && cd $t && /t/$t.test -test.timeout 5m" >/tmp/log 2>&1 || { grep -vE '^[0-9]{4}/' /tmp/log | tail -n 60; fail "$t"; }
done

step "completions and service"
bash -n /usr/share/bash-completion/completions/doener
head -n 1 $zsh/_doener | grep -q "^#compdef doener" || fail "zsh completion"
grep -q "complete.* doener" /usr/share/fish/vendor_completions.d/doener.fish || fail "fish completion"
install systemd
mkdir -p /tmp/run
XDG_RUNTIME_DIR=/tmp/run systemd-analyze --user verify /usr/lib/systemd/user/doener.service || fail "service"

step "remove"
files >/tmp/files
remove
while read -r f; do
	[ -d "$f" ] || [ ! -e "$f" ] || fail "$f is left"
done </tmp/files
for d in doener doc/doener licenses/doener; do
	[ ! -e /usr/share/$d ] || fail "/usr/share/$d is left"
done
user "test -s .config/doener/config.toml && test -e .local/state/doener/jobs/mine" || fail "the user's files are gone"
step ok
