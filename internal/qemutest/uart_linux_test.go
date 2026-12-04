//go:build qemu

package qemutest

import (
	"context"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"samuelks.com/serial"
)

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
