#!/bin/sh
# Tests the Debian package in a clean container, see "make test-deb". /t has the
# package, one with a lower version, and the compiled tests. $1 is the version.
set -eu
export DEBIAN_FRONTEND=noninteractive

step() { echo "== $*"; }
fail() { echo "FAILED: $*"; exit 1; }
quiet() { "$@" >/tmp/log 2>&1 || { tail -n 30 /tmp/log; fail "$*"; }; }
user() { su - user -c "$1"; }

quiet apt-get update
useradd -m user

step "install the old version"
quiet apt-get install -y --no-install-recommends /t/old.deb
grep -q "doener needs MakeMKV" /tmp/log || fail "no hint about MakeMKV"
user "doener config init" >/dev/null
user "mkdir -p .local/state/doener/jobs && touch .local/state/doener/jobs/mine"

step "update"
quiet apt-get install -y --no-install-recommends /t/doener.deb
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
head -n 1 /usr/share/zsh/vendor-completions/_doener | grep -q "^#compdef doener" || fail "zsh completion"
grep -q "complete.* doener" /usr/share/fish/vendor_completions.d/doener.fish || fail "fish completion"
quiet apt-get install -y --no-install-recommends systemd
mkdir -p /tmp/run
XDG_RUNTIME_DIR=/tmp/run systemd-analyze --user verify /usr/lib/systemd/user/doener.service || fail "service"

step "remove"
dpkg -L doener >/tmp/files
quiet apt-get purge -y doener
while read -r f; do
	[ -d "$f" ] || [ ! -e "$f" ] || fail "$f is left"
done </tmp/files
[ ! -e /usr/share/doc/doener ] || fail "the documentation is left"
user "test -s .config/doener/config.toml && test -e .local/state/doener/jobs/mine" || fail "the user's files are gone"
step ok
