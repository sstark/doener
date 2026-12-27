#!/usr/bin/env bash
# Tries the package from "make deb" or "make rpm" with real discs, in a fresh virtual machine:
#
#   contrib/vm.sh debian|ubuntu|fedora [command]
#
# It has MakeMKV, the optical drive, a copy of your configuration with the keys, and
# an empty library. When its shell ends, everything in it is gone.
#
# Your keys are only in its memory, never on a disk. MakeMKV is built the first time
# and kept, together with the images, in ~/.cache/doener-vm. That can be deleted at
# any time.
#
# Needs qemu, xorriso, curl and python3 ("nix develop" has them) and /dev/kvm.
set -euo pipefail

cd "$(dirname "$0")/.."
cache=${XDG_CACHE_HOME:-$HOME/.cache}/doener-vm
config=${XDG_CONFIG_HOME:-$HOME/.config}/doener/config.toml
case ${1:-} in
# Not genericcloud: its kernel has no drivers for optical drives.
debian) url=https://cloud.debian.org/images/cloud/trixie/latest image=debian-13-generic-amd64.qcow2 sums=SHA512SUMS ;;
ubuntu) url=https://cloud-images.ubuntu.com/releases/26.04/release image=ubuntu-26.04-server-cloudimg-amd64.img sums=SHA256SUMS ;;
fedora) url=https://download.fedoraproject.org/pub/fedora/linux/releases/45/Cloud/x86_64/images image=Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2 sums=Fedora-Cloud-45-1.4-x86_64-CHECKSUM ;;
*) sed -n '2,/^set/s/^# \{0,1\}//p' "$0" >&2; exit 2 ;;
esac
distro=$1
shift
# prepare is only done once, before MakeMKV is installed.
if [[ $distro == fedora ]]; then
	type=rpm admins=wheel packages=(dist/doener-*.x86_64.rpm)
	# shellcheck disable=SC2016 # for the machine
	prepare='sudo dnf install -y -q "https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm"'
	install='sudo dnf install -y --allowerasing ./doener-*.rpm'
else
	type=deb admins=sudo packages=(dist/doener_*_amd64.deb)
	prepare=true
	install='sudo apt-get update -qq && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq ./doener_*.deb'
fi
[[ -f ${packages[0]} ]] || { echo "there is no package, run \"make $type\" first" >&2; exit 1; }

umask 077
mkdir -p "$cache"
if [[ ! -f $cache/$image ]]; then
	echo "downloading $image"
	curl -fL --progress-bar -o "$cache/$image.part" "$url/$image"
	# "sum  file", "sum *file", or "SHA256 (file) = sum" on Fedora
	want=$(curl -fsSL "$url/$sums" | awk -v f="$image" '$2 == f || $2 == "*" f { print $1 } $2 == "(" f ")" { print $4 }')
	tool=sha256sum
	[[ $sums != SHA512* ]] || tool=sha512sum
	got=$("$tool" "$cache/$image.part")
	[[ -n $want && ${got%% *} == "$want" ]] || { echo "wrong checksum of $image" >&2; exit 1; }
	mv "$cache/$image.part" "$cache/$image"
fi
[[ -f $cache/key ]] || ssh-keygen -q -t ed25519 -N '' -C doener-vm -f "$cache/key"

run=$(mktemp -d "$cache/run.XXXXXX")
qemu=''
cleanup() {
	[[ -z $qemu ]] || { kill "$qemu" && wait "$qemu"; } 2>/dev/null || true
	rm -rf "$run"
}
trap cleanup EXIT

# The same user and home directory as here, so that the paths in the configuration fit.
cat >"$run/user-data" <<EOF
#cloud-config
users:
  - name: $(id -un)
    homedir: $HOME
    groups: [$admins, cdrom]
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    ssh_authorized_keys: ["$(cat "$cache/key.pub")"]
EOF
printf 'instance-id: doener\nlocal-hostname: %s\n' "$distro" >"$run/meta-data"
xorriso -as genisoimage -quiet -V cidata -J -r -o "$run/seed.iso" "$run/user-data" "$run/meta-data" 2>/dev/null

# start disk [qemu options]
start() {
	local disk=$1 i
	shift
	port=$((20000 + RANDOM % 20000))
	# Without the user's settings, which might forward an agent or variables
	options=(-F /dev/null -i "$cache/key" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR)
	ssh=(ssh -p "$port" "${options[@]}" 127.0.0.1)
	qemu-system-x86_64 -enable-kvm -cpu host -smp "$(nproc)" -m 4G -nodefaults -vga std -display none -serial "file:$run/console.log" \
		-drive "file=$disk,if=virtio,discard=unmap" -drive "file=$run/seed.iso,if=virtio,format=raw,readonly=on" \
		-nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$port-:22" "$@" 2>"$run/qemu.log" &
	qemu=$!
	echo "starting $distro"
	for i in {1..90}; do
		"${ssh[@]}" -n -o ConnectTimeout=2 true 2>/dev/null && break
		if ! kill -0 "$qemu" 2>/dev/null || ((i == 90)); then
			cat "$run/qemu.log" >&2
			tail -n 20 "$run/console.log" >&2 || true
			echo "the machine doesn't start" >&2
			exit 1
		fi
		sleep 1
	done
	"${ssh[@]}" -n 'cloud-init status --wait >/dev/null' || true
}

# An image with MakeMKV, made before anything private gets into a machine
makemkv=$cache/$distro-makemkv.qcow2
if [[ ! -f $makemkv ]]; then
	# Sparse; a UHD needs up to 100 GB
	qemu-img create -q -f qcow2 -b "$cache/$image" -F qcow2 "$run/makemkv.qcow2" 200G
	start "$run/makemkv.qcow2"
	echo "installing MakeMKV, only this time"
	"${ssh[@]}" -n "$prepare"
	scp -q -P "$port" "${options[@]}" contrib/install-makemkv.sh 127.0.0.1:
	"${ssh[@]}" -t 'sh install-makemkv.sh && rm install-makemkv.sh'
	"${ssh[@]}" -n 'sudo poweroff' || true
	wait "$qemu" || true
	qemu=''
	mv "$run/makemkv.qcow2" "$makemkv"
fi

args=()
if systemctl --user --quiet is-active doener 2>/dev/null; then
	echo "NO DRIVE: doener is running here and uses it, see systemctl --user stop doener"
elif sg=$(ls /sys/block/sr0/device/scsi_generic 2>/dev/null) && [[ -w /dev/$sg ]]; then
	# shellcheck disable=SC2054 # the commas are meant for qemu
	args+=(-device virtio-scsi-pci -drive "file=/dev/$sg,if=none,id=optical,format=raw" -device scsi-generic,drive=optical)
else
	echo "NO DRIVE: none found, or no permission to use it"
fi
qemu-img create -q -f qcow2 -b "$makemkv" -F qcow2 "$run/disk.qcow2"
start "$run/disk.qcow2" "${args[@]}"

scp -q -P "$port" "${options[@]}" "${packages[@]}" 127.0.0.1:
"${ssh[@]}" -n "{ $install; } >install.log 2>&1 || { tail -n 20 install.log; exit 1; }"
if [[ -f $config ]]; then
	# /run is in memory. The keys go through the pipe, so they are in no argument either.
	# shellcheck disable=SC2016 # $USER is for the machine
	python3 contrib/vm-config.py "$config" |
		"${ssh[@]}" 'umask 077; sudo install -d -m 700 -o "$USER" /run/doener-vm && tar -x -C /run/doener-vm && sh /run/doener-vm/setup.sh'
fi

if (($#)); then
	"${ssh[@]}" "$@"
else
	cat <<EOF
doener is installed. Check it with "doener doctor", start it with "doener run".
In another terminal: ssh -F /dev/null -p $port -i $cache/key 127.0.0.1
exit throws the machine away.
EOF
	"${ssh[@]}" || true
fi
