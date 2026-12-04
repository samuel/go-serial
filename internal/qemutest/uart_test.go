//go:build qemu && linux

package qemutest

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"samuelks.com/serial"
)

// The uart scenario has one pci-serial UART whose chardev is a UDP socket sending to itself, so
// everything the UART transmits comes back to its receiver. QEMU's 16550 doesn't model the baud
// rate's timing.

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

// tiocmLoop is TIOCM_LOOP, the 8250's internal loopback (MCR bit 4): DTR drives DSR, RTS
// drives CTS, OUT1 drives RI, and OUT2 drives DCD.
const tiocmLoop = 0x8000

func setLoop(t *testing.T, p *serial.Port, on bool) {
	t.Helper()
	rc, err := p.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	req := uint(unix.TIOCMBIC)
	if on {
		req = unix.TIOCMBIS
	}
	var ierr error
	if err := rc.Control(func(fd uintptr) { ierr = unix.IoctlSetPointerInt(int(fd), req, tiocmLoop) }); err != nil {
		t.Fatal(err)
	}
	if ierr != nil {
		t.Fatalf("TIOCM_LOOP: %v", ierr)
	}
}

func TestUARTModemLines(t *testing.T) {
	scenario(t, "uart")
	p := open(t, needPorts(t, 1)[0], serial.Mode{BaudRate: 115200})
	setLoop(t, p, true)
	t.Cleanup(func() { setLoop(t, p, false) })

	for _, s := range []struct{ dtr, rts bool }{{true, true}, {false, true}, {true, false}, {false, false}} {
		if err := p.SetDTR(s.dtr); err != nil {
			t.Fatal(err)
		}
		if err := p.SetRTS(s.rts); err != nil {
			t.Fatal(err)
		}
		st, err := p.ModemStatus()
		if err != nil {
			t.Fatal(err)
		}
		// Linux keeps OUT2 on (it gates the 8250's interrupt), so DCD reads on in loopback.
		if want := (serial.ModemStatus{DSR: s.dtr, CTS: s.rts, DCD: true}); st != want {
			t.Errorf("DTR %v RTS %v: status %+v, want %+v", s.dtr, s.rts, st, want)
		}
	}

	// The port is CLOCAL without flow control, so the 8250 doesn't count transitions and
	// WaitModemChange has to see the lines change.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = p.SetDTR(true) //nolint:errcheck // the wait below fails if it didn't work
	}()
	st, err := p.WaitModemChange(ctx)
	if err != nil {
		t.Fatalf("WaitModemChange: %v", err)
	}
	if !st.DSR {
		t.Errorf("WaitModemChange = %+v, want DSR on", st)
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
	// QEMU's pci-serial has a 1.8432 MHz clock, so 115200 is the fastest rate. Linux falls
	// back to the old rate for faster ones, which the readback catches. (Rates in range are
	// never refused: the 8250 driver reports the rate asked for, not the one its divisor makes.)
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
