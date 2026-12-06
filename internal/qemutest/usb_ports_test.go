//go:build qemu && (linux || freebsd)

package qemutest

import (
	"runtime"
	"testing"
	"time"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
)

var qemuFTDI = cli.Filter{VendorID: 0x0403, ProductID: 0x6001}

// listedFTDI returns the emulated FTDI from Ports.
func listedFTDI(t *testing.T) (serial.PortInfo, bool) {
	t.Helper()
	ports, err := serial.Ports()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ports {
		if qemuFTDI.Match(p) {
			return p, true
		}
	}
	return serial.PortInfo{}, false
}

// ftdiPath returns the emulated FTDI's path, or "" while Ports doesn't list it.
func ftdiPath(t *testing.T) string {
	t.Helper()
	p, _ := listedFTDI(t)
	return p.Path
}

func TestUSBPorts(t *testing.T) {
	scenario(t, "usb")
	var p serial.PortInfo
	waitFor(t, "the USB serial port", 10*time.Second, func() bool {
		var ok bool
		p, ok = listedFTDI(t)
		return ok
	})
	ok := p.Driver == usbDriver && p.USB.Interface == 0 && p.USB.SerialNumber != "" && p.USB.Location != ""
	if runtime.GOOS == "linux" {
		ok = ok && p.USB.Manufacturer == "QEMU" && p.USB.Product == "QEMU USB SERIAL"
	} else {
		// FreeBSD reports no USB strings but the serial number; the description has them.
		ok = ok && p.Description == "QEMU QEMU USB SERIAL"
	}
	if !ok {
		t.Errorf("port = %+v, USB %+v", p, *p.USB)
	}
}
