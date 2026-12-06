//go:build qemu

package qemutest

import (
	"errors"
	"fmt"
	"testing"

	"golang.org/x/sys/unix"
)

// attached reports whether the device behind a tty node is present: OpenBSD has no devfs, so
// the node exists either way, and opening it fails with ENXIO when nothing is attached.
func attached(t *testing.T, path string) bool {
	t.Helper()
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENXIO) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = unix.Close(fd) //nolint:errcheck // a probe
	return true
}

// uartPorts returns the device paths of the scenario's ISA UARTs (amd64 only), in COM order.
// They sit outside the standard COM addresses, which have units 0-3 (com0 is the console), so
// OpenBSD attaches them through ACPI from com4 on.
func uartPorts(t *testing.T) []string {
	t.Helper()
	var paths []string
	for unit := 4; unit < 8; unit++ {
		if p := fmt.Sprintf("/dev/cua%02x", unit); attached(t, p) {
			paths = append(paths, p)
		}
	}
	return paths
}

// ftdiPath returns the emulated FTDI's path, or "" while it isn't attached. OpenBSD's Ports
// lists every cuaU node, attached or not, so the node is probed instead.
func ftdiPath(t *testing.T) string {
	t.Helper()
	if attached(t, "/dev/cuaU0") {
		return "/dev/cuaU0"
	}
	return ""
}
