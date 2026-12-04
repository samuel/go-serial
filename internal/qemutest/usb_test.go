//go:build qemu && (linux || freebsd)

package qemutest

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
)

// QEMU's usb-serial emulates an FTDI FT232BM (0403:6001), driven by ftdi_sio on Linux and uftdi
// on FreeBSD. In the usb
// scenario its chardev is a UDP socket sending to itself, so data loops back; in the hotplug
// scenario the test adds and removes it over QMP.

var qemuFTDI = cli.Filter{VendorID: 0x0403, ProductID: 0x6001}

// usbPort waits for the emulated FTDI to be listed and returns it.
func usbPort(t *testing.T) serial.PortInfo {
	t.Helper()
	var port serial.PortInfo
	waitFor(t, "the USB serial port", 10*time.Second, func() bool {
		ports, err := serial.Ports()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ports {
			if qemuFTDI.Match(p) {
				port = p
				return true
			}
		}
		return false
	})
	return port
}

func TestUSBPorts(t *testing.T) {
	scenario(t, "usb")
	p := usbPort(t)
	ok := p.Driver == usbDriver && p.USB.Interface == 0 && p.USB.SerialNumber != "" && p.USB.Location != ""
	switch runtime.GOOS {
	case "linux":
		ok = ok && p.USB.Manufacturer == "QEMU" && p.USB.Product == "QEMU USB SERIAL"
	case "freebsd":
		// FreeBSD reports no USB strings but the serial number; the description has them.
		ok = ok && p.Description == "QEMU QEMU USB SERIAL"
	}
	if !ok {
		t.Errorf("port = %+v, USB %+v", p, *p.USB)
	}
}

// TestUSBLoopback opens the port once and changes modes with SetMode: on ppc64 and loong64,
// every second open of the emulated FTDI receives nothing (the same with plain open(2) and
// termios calls), so the USB tests read data only through the first open.
func TestUSBLoopback(t *testing.T) {
	scenario(t, "usb")
	p := open(t, usbPort(t).Path, serial.Mode{BaudRate: 115200})
	for _, m := range []serial.Mode{
		{BaudRate: 115200},
		{BaudRate: 9600, DataBits: 7, Parity: serial.EvenParity},
		{BaudRate: 3000000, StopBits: serial.TwoStopBits},
	} {
		t.Run(m.String(), func(t *testing.T) {
			if err := p.SetMode(m); err != nil {
				t.Fatal(err)
			}
			data := pattern(16384)
			if m.DataBits == 7 {
				for i := range data {
					data[i] &= 0x7f
				}
			}
			roundTrip(t, p, p, data, 30*time.Second)
		})
	}
}

func TestUSBSpeed(t *testing.T) {
	scenario(t, "usb")
	p := open(t, usbPort(t).Path, serial.Mode{BaudRate: 9600})
	for _, rate := range []int{300, 250000, 921600, 1000000, 3000000} {
		if err := p.SetMode(serial.Mode{BaudRate: rate}); err != nil {
			t.Errorf("SetMode(%d): %v", rate, err)
		}
	}
	// The FT232BM's fastest rate is 3 Mbaud. Above it, ftdi_sio falls back to 9600 and uftdi
	// returns ERANGE.
	if err := p.SetMode(serial.Mode{BaudRate: 6000000}); !errors.Is(err, serial.ErrUnsupported) {
		t.Errorf("SetMode(6000000) = %v, want ErrUnsupported", err)
	}
	if got := p.Mode().BaudRate; got != 3000000 {
		t.Errorf("after failed SetMode, rate is %d", got)
	}
}

func TestUSBFeatures(t *testing.T) {
	scenario(t, "usb")
	p := open(t, usbPort(t).Path, serial.Mode{BaudRate: 115200, FlowControl: serial.RTSCTS})
	for _, on := range []bool{false, true} {
		if err := p.SetDTR(on); err != nil {
			t.Errorf("SetDTR(%v): %v", on, err)
		}
	}
	if _, err := p.ModemStatus(); err != nil {
		t.Errorf("ModemStatus: %v", err)
	}
	if err := p.SetLowLatency(true); runtime.GOOS == "linux" && err != nil {
		t.Errorf("SetLowLatency: %v", err)
	} else if runtime.GOOS != "linux" && !errors.Is(err, serial.ErrUnsupported) {
		t.Errorf("SetLowLatency = %v, want ErrUnsupported", err)
	}
	if err := p.Break(50 * time.Millisecond); err != nil {
		t.Errorf("Break: %v", err)
	}
	if runtime.GOOS == "freebsd" {
		// TIOCDRAIN waits while the driver reports the transmitter busy, and QEMU's FTDI
		// status bytes never report it idle.
		return
	}
	if _, err := p.Write(pattern(1000)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := p.Drain(ctx); err != nil {
		t.Errorf("Drain: %v", err)
	}
}
