#!/usr/bin/env bash
#
# run-qemu-tests.sh — run the serial driver tests in QEMU VMs with qemu-test.
#
# The tests in internal/qemutest (build tag qemu) run against the Linux kernel's 8250 and
# ftdi_sio drivers on QEMU-emulated devices. Each scenario boots one VM with the devices it
# needs and sets SERIAL_QEMU_SCENARIO, so the other scenarios' tests skip. No Linux host and no
# hardware are needed; this runs from macOS too.
#
# Scenarios:
#   uart     one pci-serial UART whose chardev is a UDP socket sending to itself, so TX loops
#            back to RX: data, speeds, queues, modem lines (through the 8250's loopback mode)
#   pair     pci-serial-2x with its two UARTs cross-connected through UDP chardevs: data both
#            ways, XON/XOFF
#   usb      qemu-xhci + usb-serial (an emulated FTDI FT232BM) with a UDP loopback chardev:
#            enumeration, data, speeds through ftdi_sio
#   hotplug  qemu-xhci only; the test adds and removes usb-serial over QMP
#
# Usage:
#   ./run-qemu-tests.sh [qemu-test VM flags...] [-- go test flags...]
#
# Arguments before "--" are qemu-test VM flags; arguments after it are go test flags. Both are
# passed to every scenario:
#   ./run-qemu-tests.sh -arch ppc64          # big-endian guest
#   ./run-qemu-tests.sh -v                   # verbose qemu-test (boot console) output
#   ./run-qemu-tests.sh -- -run TestHotplug
#
# Select scenarios with SCENARIOS (space-separated), and run several architectures with ARCHES:
#   SCENARIOS="uart pair" ./run-qemu-tests.sh
#   ARCHES="amd64 arm64 ppc64 s390x" ./run-qemu-tests.sh
# The script skips what an architecture can't run: s390x has no 8250, loong64's pci-serial
# doesn't work, and the arm and riscv64 kernels have no ftdi_sio.
#
# The UDP chardevs use host ports from BASE_PORT (default: random in 40000-59999) upward.
#
# Exit status is non-zero if any scenario fails.

set -euo pipefail

case "${1:-}" in
-h | --help)
	sed -n '2,/^set -euo/p' "$0" | sed 's/^# \{0,1\}//; s/^#$//; $d'
	exit 0
	;;
esac

cd "$(dirname "$0")"

readonly PKG=./internal/qemutest

if ! command -v qemu-test >/dev/null 2>&1; then
	gobin="$(go env GOPATH)/bin"
	if [ -x "$gobin/qemu-test" ]; then
		export PATH="$gobin:$PATH"
	else
		echo "error: qemu-test not found in PATH or $gobin" >&2
		echo "       install it with: go install samuelks.com/qemu-test@latest" >&2
		exit 1
	fi
fi

VM_EXTRA=()
GO_EXTRA=()
seen_sep=0
for a in "$@"; do
	if [ "$seen_sep" -eq 0 ] && [ "$a" = "--" ]; then
		seen_sep=1
	elif [ "$seen_sep" -eq 0 ]; then
		VM_EXTRA+=("$a")
	else
		GO_EXTRA+=("$a")
	fi
done

port=${BASE_PORT:-$((40000 + RANDOM % 20000))}

# udp_loop ID: sets chardev to a chardev that sends to itself, on the next free port.
udp_loop() {
	chardev="-chardev udp,id=$1,host=127.0.0.1,port=$port,localaddr=127.0.0.1,localport=$port"
	port=$((port + 1))
}

declare -i FAILED=0
declare -a RESULTS=()

# run ARCH SCENARIO [qemu-test flags...]
run() {
	local arch="$1" name="$2"
	shift 2
	# ${X[@]+...} guards the empty-array expansion on bash 3.2 (macOS) under set -u.
	local -a cmd=(qemu-test test ${arch:+-arch "$arch"} -env "SERIAL_QEMU_SCENARIO=$name" "$@"
		${VM_EXTRA[@]+"${VM_EXTRA[@]}"} -- -tags qemu -count 1 -v ${GO_EXTRA[@]+"${GO_EXTRA[@]}"} "$PKG")
	local label="${arch:-default} $name"
	echo
	echo "==> [$label] starting"
	printf '    '
	printf '%q ' "${cmd[@]}"
	echo
	if "${cmd[@]}"; then
		RESULTS+=("PASS  $label")
		echo "<== [$label] PASS"
	else
		RESULTS+=("FAIL  $label")
		FAILED+=1
		echo "<== [$label] FAIL"
	fi
}

SCENARIOS="${SCENARIOS:-uart pair usb hotplug}"
ARCHES="${ARCHES:-}"

for arch in ${ARCHES:-""}; do
	for s in $SCENARIOS; do
		case "$arch/$s" in
		s390x/uart | s390x/pair)
			RESULTS+=("SKIP  $arch $s (no 8250)")
			continue
			;;
		loong64/uart | loong64/pair)
			# The 8250 finds no UART behind pci-serial's I/O BAR, and open fails with EIO.
			RESULTS+=("SKIP  $arch $s (pci-serial doesn't work)")
			continue
			;;
		arm/usb | arm/hotplug | riscv64/usb | riscv64/hotplug)
			# The arm and riscv64 bundles use the Debian installer's module set.
			RESULTS+=("SKIP  $arch $s (kernel has no ftdi_sio)")
			continue
			;;
		esac
		case "$s" in
		uart)
			udp_loop lb
			run "$arch" uart -module 8250_pci \
				-qemu.arg "$chardev" \
				-qemu.device pci-serial,chardev=lb
			;;
		pair)
			a=$port
			b=$((port + 1))
			port=$((port + 2))
			run "$arch" pair -module 8250_pci \
				-qemu.arg "-chardev udp,id=ca,host=127.0.0.1,port=$b,localaddr=127.0.0.1,localport=$a" \
				-qemu.arg "-chardev udp,id=cb,host=127.0.0.1,port=$a,localaddr=127.0.0.1,localport=$b" \
				-qemu.device pci-serial-2x,chardev1=ca,chardev2=cb
			;;
		usb)
			udp_loop lb
			run "$arch" usb -module xhci_pci -module ftdi_sio \
				-qemu.arg "$chardev" \
				-qemu.device qemu-xhci,id=xhci \
				-qemu.device usb-serial,bus=xhci.0,chardev=lb,always-plugged=on
			;;
		hotplug)
			udp_loop hp
			run "$arch" hotplug -module xhci_pci -module ftdi_sio \
				-qemu.arg "$chardev" \
				-qemu.device qemu-xhci,id=xhci
			;;
		*)
			echo "error: unknown scenario '$s' (valid: uart pair usb hotplug)" >&2
			exit 2
			;;
		esac
	done
done

echo
echo "==> summary"
for r in "${RESULTS[@]}"; do
	echo "    $r"
done

if ((FAILED > 0)); then
	echo "==> $FAILED scenario(s) failed"
	exit 1
fi
echo "==> all scenarios passed"
