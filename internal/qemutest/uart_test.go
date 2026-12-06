//go:build qemu && (linux || freebsd || openbsd)

package qemutest

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"
	"time"

	"samuelks.com/serial"
)

// The uart scenario has one 16550 UART (pci-serial on Linux, isa-serial on the BSDs) whose chardev
// is a UDP socket sending to itself, so everything the UART transmits comes back to its receiver.
// QEMU's 16550 doesn't model the baud rate's timing.

func TestUARTLoopback(t *testing.T) {
	scenario(t, "uart")
	path := needPorts(t, 1)[0]
	for _, m := range []serial.Mode{
		{BaudRate: 115200},
		{BaudRate: 9600},
		{BaudRate: 57600, Parity: serial.EvenParity, StopBits: serial.TwoStopBits},
		{BaudRate: 1200, DataBits: 7, Parity: serial.OddParity},
	} {
		t.Run(m.String(), func(t *testing.T) {
			p := open(t, path, m)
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

func TestUARTSpeed(t *testing.T) {
	scenario(t, "uart")
	p := open(t, needPorts(t, 1)[0], serial.Mode{BaudRate: 9600})
	for _, rate := range []int{50, 1200, 38400, 115200} {
		if err := p.SetMode(serial.Mode{BaudRate: rate}); err != nil {
			t.Errorf("SetMode(%d): %v", rate, err)
		}
	}
	// QEMU's 16550 has a 1.8432 MHz clock, so 115200 is the fastest rate. Linux falls back to
	// the old rate for faster ones, which the readback catches, and the BSDs return EINVAL.
	// (Rates in range are never refused: the 8250 driver reports the rate asked for, not the
	// one its divisor makes.)
	for _, rate := range []int{230400, 1000000} {
		if err := p.SetMode(serial.Mode{BaudRate: rate}); !errors.Is(err, serial.ErrUnsupported) {
			t.Errorf("SetMode(%d) = %v, want ErrUnsupported", rate, err)
		}
		if got := p.Mode().BaudRate; got != 115200 {
			t.Errorf("after failed SetMode(%d), rate is %d", rate, got)
		}
	}
	roundTrip(t, p, p, pattern(256), 10*time.Second)
}

func TestUARTQueues(t *testing.T) {
	scenario(t, "uart")
	p := open(t, needPorts(t, 1)[0], serial.Mode{BaudRate: 115200})
	const n = 2000
	if _, err := p.Write(pattern(n)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := p.Drain(ctx); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if q, err := p.OutputWaiting(); err != nil || q != 0 {
		t.Errorf("OutputWaiting after Drain = %d, %v", q, err)
	}
	waitFor(t, "the data to loop back", 5*time.Second, func() bool {
		q, err := p.InputWaiting()
		return err == nil && q == n
	})
	if err := p.ResetInput(); err != nil {
		t.Fatal(err)
	}
	if q, err := p.InputWaiting(); err != nil || q != 0 {
		t.Errorf("InputWaiting after ResetInput = %d, %v", q, err)
	}
	expectQuiet(t, p, 100*time.Millisecond)
}

func TestUARTFeatures(t *testing.T) {
	scenario(t, "uart")
	p := open(t, needPorts(t, 1)[0], serial.Mode{BaudRate: 115200})
	if err := p.Break(50 * time.Millisecond); err != nil {
		t.Errorf("Break: %v", err)
	}
	if runtime.GOOS != "linux" {
		// Low latency and RS-485 are Linux features.
		if err := p.SetLowLatency(true); !errors.Is(err, serial.ErrUnsupported) {
			t.Errorf("SetLowLatency = %v, want ErrUnsupported", err)
		}
		if _, err := p.RS485(); !errors.Is(err, serial.ErrUnsupported) {
			t.Errorf("RS485 = %v, want ErrUnsupported", err)
		}
		return
	}
	if err := p.SetLowLatency(true); err != nil {
		t.Errorf("SetLowLatency: %v", err)
	}
	if c, err := p.RS485(); err != nil || c.Enabled {
		t.Errorf("RS485 = %+v, %v", c, err)
	}
	// The generic 8250 has no RS-485 support.
	if err := p.SetRS485(serial.RS485Config{Enabled: true}); !errors.Is(err, serial.ErrUnsupported) {
		t.Errorf("SetRS485 = %v, want ErrUnsupported", err)
	}
}

func TestUARTCloseUnblocksRead(t *testing.T) {
	scenario(t, "uart")
	p, err := serial.Open(needPorts(t, 1)[0], serial.Mode{BaudRate: 115200})
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := p.Read(make([]byte, 16))
		errc <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, os.ErrClosed) {
			t.Errorf("Read = %v, want os.ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close didn't unblock Read")
	}
}
