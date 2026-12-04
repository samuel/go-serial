//go:build qemu

package qemutest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// usbDriver is the driver of QEMU's usb-serial.
const usbDriver = "uftdi"

// uartPorts returns the device paths of the ISA UARTs after COM1, in COM order. FreeBSD has no
// driver for QEMU's pci-serial, so the scenarios use isa-serial (amd64 only). COM1 is the
// console. Unit numbers don't follow COM order, so the ports are found by their ACPI _UID.
func uartPorts(t *testing.T) []string {
	t.Helper()
	type port struct {
		com  int
		path string
	}
	var ports []port
	for unit := 0; ; unit++ {
		pnp, err := unix.Sysctl(fmt.Sprintf("dev.uart.%d.%%pnpinfo", unit))
		if err != nil {
			break
		}
		var com int
		for f := range strings.FieldsSeq(pnp) {
			if v, ok := strings.CutPrefix(f, "_UID="); ok {
				com, _ = strconv.Atoi(v) //nolint:errcheck // not a COM port if it doesn't parse
			}
		}
		if com > 1 {
			ports = append(ports, port{com, fmt.Sprintf("/dev/cuau%d", unit)})
		}
	}
	slices.SortFunc(ports, func(a, b port) int { return a.com - b.com })
	var paths []string
	for _, p := range ports {
		paths = append(paths, p.path)
	}
	return paths
}
