#!/usr/bin/env bash
#
# run-qemu-tests.sh — run the serial driver tests in QEMU VMs with qemu-test.
#
# The tests in internal/qemutest (build tag qemu) run against the kernel's serial drivers on
# QEMU-emulated devices: the 8250 and ftdi_sio on Linux, uart and uftdi on FreeBSD, com and
# uftdi on OpenBSD. Each scenario boots one VM with the devices it needs and sets
# SERIAL_QEMU_SCENARIO, so the other scenarios' tests skip. No Linux or BSD host and no hardware
# are needed; this runs from macOS too.
#
# Scenarios:
#   uart     one 16550 UART (pci-serial on Linux, isa-serial on the BSDs) whose chardev is a UDP
#            socket sending to itself, so TX loops back to RX: data, speeds, queues, and on Linux
#            modem lines (through the 8250's loopback mode)
#   pair     two UARTs (pci-serial-2x on Linux, two isa-serial on the BSDs) cross-connected
#            through UDP chardevs: data both ways, XON/XOFF
#   usb      qemu-xhci + usb-serial (an emulated FTDI FT232BM) with a UDP loopback chardev:
#            enumeration, data, speeds through ftdi_sio or uftdi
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
# Select scenarios with SCENARIOS (space-separated), guest OSes with OSES (linux, freebsd,
# openbsd; default linux), and architectures with ARCHES:
#   SCENARIOS="uart pair" ./run-qemu-tests.sh
#   ARCHES="amd64 arm64 ppc64 s390x" ./run-qemu-tests.sh
#   OSES="linux freebsd openbsd" ARCHES="amd64 arm64" ./run-qemu-tests.sh
# The script skips what a guest can't run: on Linux, s390x has no 8250, loong64's pci-serial
# doesn't work, and the arm and riscv64 kernels have no ftdi_sio. On the BSDs the UART scenarios
# use isa-serial and run only on amd64: FreeBSD has no driver for pci-serial, OpenBSD has none
# on arm64, and on amd64 edk2 takes a PCI UART as a console (see freebsd_scenario). BSD guests
# are amd64 and arm64 only.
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

# udp_pair: sets chardev_a and chardev_b to chardevs ca and cb that send to each other.
udp_pair() {
	local a=$port b=$((port + 1))
	port=$((port + 2))
	chardev_a="-chardev udp,id=ca,host=127.0.0.1,port=$b,localaddr=127.0.0.1,localport=$a"
	chardev_b="-chardev udp,id=cb,host=127.0.0.1,port=$a,localaddr=127.0.0.1,localport=$b"
}

declare -i FAILED=0
declare -a RESULTS=()

# run OS ARCH SCENARIO [qemu-test flags...]
run() {
	local os="$1" arch="$2" name="$3"
	shift 3
	# ${X[@]+...} guards the empty-array expansion on bash 3.2 (macOS) under set -u.
	local -a cmd=(qemu-test test -os "$os" -arch "$arch" -env "SERIAL_QEMU_SCENARIO=$name" "$@"
		${VM_EXTRA[@]+"${VM_EXTRA[@]}"} -- -tags qemu -count 1 -v ${GO_EXTRA[@]+"${GO_EXTRA[@]}"} "$PKG")
	local label="$os/$arch $name"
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
OSES="${OSES:-linux}"
ARCHES="${ARCHES:-$(go env GOARCH)}"

# linux_scenario ARCH SCENARIO
linux_scenario() {
	local arch="$1" s="$2"
	case "$arch/$s" in
	s390x/uart | s390x/pair)
		RESULTS+=("SKIP  linux/$arch $s (no 8250)")
		return
		;;
	loong64/uart | loong64/pair)
		# The 8250 finds no UART behind pci-serial's I/O BAR, and open fails with EIO.
		RESULTS+=("SKIP  linux/$arch $s (pci-serial doesn't work)")
		return
		;;
	arm/usb | arm/hotplug | riscv64/usb | riscv64/hotplug)
		# The arm and riscv64 bundles use the Debian installer's module set.
		RESULTS+=("SKIP  linux/$arch $s (kernel has no ftdi_sio)")
		return
		;;
	esac
	case "$s" in
	uart)
		udp_loop lb
		run linux "$arch" uart -module 8250_pci \
			-qemu.arg "$chardev" \
			-qemu.device pci-serial,chardev=lb
		;;
	pair)
		udp_pair
		run linux "$arch" pair -module 8250_pci \
			-qemu.arg "$chardev_a" -qemu.arg "$chardev_b" \
			-qemu.device pci-serial-2x,chardev1=ca,chardev2=cb
		;;
	usb)
		udp_loop lb
		run linux "$arch" usb -module xhci_pci -module ftdi_sio \
			-qemu.arg "$chardev" \
			-qemu.device qemu-xhci,id=xhci \
			-qemu.device usb-serial,bus=xhci.0,chardev=lb,always-plugged=on
		;;
	hotplug)
		udp_loop hp
		run linux "$arch" hotplug -module xhci_pci -module ftdi_sio \
			-qemu.arg "$chardev" \
			-qemu.device qemu-xhci,id=xhci
		;;
	esac
}

# freebsd_scenario ARCH SCENARIO
freebsd_scenario() {
	local arch="$1" s="$2"
	case "$arch" in
	amd64 | arm64) ;;
	*)
		RESULTS+=("SKIP  freebsd/$arch $s (no FreeBSD guest)")
		return
		;;
	esac
	case "$arch/$s" in
	arm64/uart | arm64/pair)
		RESULTS+=("SKIP  freebsd/$arch $s (no driver for pci-serial, no ISA bus)")
		return
		;;
	esac
	# The ISA UARTs sit outside the four standard COM addresses: edk2 uses every UART it finds
	# there as a console, and its own output looping back reads as a key press that stops the
	# boot. FreeBSD finds them through ACPI. IRQ 4 is the console's.
	case "$s" in
	uart)
		udp_loop lb
		run freebsd "$arch" uart \
			-qemu.arg "$chardev" \
			-qemu.device isa-serial,chardev=lb,iobase=0x2a0,irq=3
		;;
	pair)
		udp_pair
		run freebsd "$arch" pair \
			-qemu.arg "$chardev_a" -qemu.arg "$chardev_b" \
			-qemu.device isa-serial,chardev=ca,iobase=0x2a0,irq=3 \
			-qemu.device isa-serial,chardev=cb,iobase=0x2a8,irq=5
		;;
	usb)
		udp_loop lb
		run freebsd "$arch" usb -module uftdi \
			-qemu.arg "$chardev" \
			-qemu.device qemu-xhci,id=xhci \
			-qemu.device usb-serial,bus=xhci.0,chardev=lb,always-plugged=on
		;;
	hotplug)
		udp_loop hp
		run freebsd "$arch" hotplug -module uftdi \
			-qemu.arg "$chardev" \
			-qemu.device qemu-xhci,id=xhci
		;;
	esac
}

# openbsd_scenario ARCH SCENARIO
openbsd_scenario() {
	local arch="$1" s="$2"
	case "$arch" in
	amd64 | arm64) ;;
	*)
		RESULTS+=("SKIP  openbsd/$arch $s (no OpenBSD guest)")
		return
		;;
	esac
	case "$arch/$s" in
	arm64/uart | arm64/pair)
		RESULTS+=("SKIP  openbsd/$arch $s (no driver for pci-serial, no ISA bus)")
		return
		;;
	esac
	# The ISA UARTs are placed as on FreeBSD, and OpenBSD also finds them through ACPI.
	case "$s" in
	uart)
		udp_loop lb
		run openbsd "$arch" uart \
			-qemu.arg "$chardev" \
			-qemu.device isa-serial,chardev=lb,iobase=0x2a0,irq=3
		;;
	pair)
		udp_pair
		run openbsd "$arch" pair \
			-qemu.arg "$chardev_a" -qemu.arg "$chardev_b" \
			-qemu.device isa-serial,chardev=ca,iobase=0x2a0,irq=3 \
			-qemu.device isa-serial,chardev=cb,iobase=0x2a8,irq=5
		;;
	usb)
		udp_loop lb
		run openbsd "$arch" usb \
			-qemu.arg "$chardev" \
			-qemu.device qemu-xhci,id=xhci \
			-qemu.device usb-serial,bus=xhci.0,chardev=lb,always-plugged=on
		;;
	hotplug)
		udp_loop hp
		run openbsd "$arch" hotplug \
			-qemu.arg "$chardev" \
			-qemu.device qemu-xhci,id=xhci
		;;
	esac
}

for s in $SCENARIOS; do
	case "$s" in
	uart | pair | usb | hotplug) ;;
	*)
		echo "error: unknown scenario '$s' (valid: uart pair usb hotplug)" >&2
		exit 2
		;;
	esac
done

for os in $OSES; do
	case "$os" in
	linux | freebsd | openbsd) ;;
	*)
		echo "error: unknown OS '$os' (valid: linux freebsd openbsd)" >&2
		exit 2
		;;
	esac
	for arch in $ARCHES; do
		for s in $SCENARIOS; do
			"${os}_scenario" "$arch" "$s"
		done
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
