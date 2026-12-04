//go:build qemu && (linux || freebsd)

package qemutest

import (
	"errors"
	"io"
	"testing"
	"time"

	"samuelks.com/serial"
)

// The hotplug scenario has an xHCI controller (id xhci) and a UDP loopback chardev (id hp), but
// no USB serial device: the test plugs one in and pulls it out over QMP.

func plugFTDI(t *testing.T) {
	t.Helper()
	qmp(t, "device_add", map[string]any{"driver": "usb-serial", "id": "ftdi", "bus": "xhci.0", "chardev": "hp"})
}

func unplugFTDI(t *testing.T) {
	t.Helper()
	qmp(t, "device_del", map[string]any{"id": "ftdi"})
}

func ftdiListed(t *testing.T) bool {
	t.Helper()
	ports, err := serial.Ports()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ports {
		if qemuFTDI.Match(p) {
			return true
		}
	}
	return false
}

func TestHotplug(t *testing.T) {
	scenario(t, "hotplug")
	if ftdiListed(t) {
		t.Fatal("USB serial port present before it was plugged in")
	}

	for i := range 2 {
		plugFTDI(t)
		p, err := serial.Open(usbPort(t).Path, serial.Mode{BaudRate: 115200})
		if err != nil {
			t.Fatal(err)
		}
		roundTrip(t, p, p, pattern(1024), 10*time.Second)

		errc := make(chan error, 1)
		go func() {
			if err := p.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
				errc <- err
				return
			}
			_, err := p.Read(make([]byte, 16))
			errc <- err
		}()
		time.Sleep(100 * time.Millisecond)
		unplugFTDI(t)
		if err := <-errc; err != io.EOF && !errors.Is(err, serial.ErrDisconnected) {
			t.Fatalf("plug %d: Read after unplug = %v, want io.EOF or ErrDisconnected", i, err)
		}
		if _, err := p.Write([]byte("x")); err == nil {
			t.Errorf("plug %d: Write after unplug succeeded", i)
		}
		if err := p.Close(); err != nil {
			t.Errorf("plug %d: Close after unplug: %v", i, err)
		}
		waitFor(t, "the port to leave the list", 10*time.Second, func() bool { return !ftdiListed(t) })
	}
}
