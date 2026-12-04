//go:build qemu

package qemutest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// usbDriver is the driver of QEMU's usb-serial.
const usbDriver = "ftdi_sio"

// QEMU's PCI 16550 devices (vendor 1b36): pci-serial, pci-serial-2x and pci-serial-4x.
var qemuPCISerial = []string{"0x0002", "0x0003", "0x0004"}

// uartPorts returns the device paths of the UARTs on QEMU PCI serial cards, in port order.
// The console UART uses the same driver, so the ports are found by PCI ID.
func uartPorts(t *testing.T) []string {
	t.Helper()
	devs, err := filepath.Glob("/sys/bus/pci/devices/*")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, dev := range devs {
		if readSysfs(dev, "vendor") != "0x1b36" || !slices.Contains(qemuPCISerial, readSysfs(dev, "device")) {
			continue
		}
		// .../0000:00:05.0/0000:00:05.0:0/0000:00:05.0:0.<n>/tty/ttyS<m>
		ttys, err := filepath.Glob(filepath.Join(dev, "*", "*", "tty", "*"))
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(ttys, func(a, b string) int {
			return strings.Compare(filepath.Dir(filepath.Dir(a)), filepath.Dir(filepath.Dir(b)))
		})
		for _, tty := range ttys {
			// Some machines (amd64) reach the same tty through two sysfs paths.
			if p := "/dev/" + filepath.Base(tty); !slices.Contains(paths, p) {
				paths = append(paths, p)
			}
		}
	}
	return paths
}

func readSysfs(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
