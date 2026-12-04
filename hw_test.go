//go:build serialhw && (linux || darwin || freebsd || openbsd || windows)

package serial

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// Hardware tests run against a real port named by SERIAL_TEST_PORT:
//
//	SERIAL_TEST_PORT=/dev/cu.usbserial-1410 go test -tags serialhw -run HW .
//	SERIAL_TEST_PORT=COM3 go test -tags serialhw -run HW .
//
// They only read from the port, so they are safe with any device attached.

func hwPort(t *testing.T) string {
	t.Helper()
	name := os.Getenv("SERIAL_TEST_PORT")
	if name == "" {
		t.Skip("SERIAL_TEST_PORT not set")
	}
	return name
}

func TestHWRates(t *testing.T) {
	name := hwPort(t)
	p, err := Open(name, Mode{BaudRate: 9600})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close() //nolint:errcheck // test cleanup
	for _, rate := range []int{9600, 115200, 230400, 250000, 460800, 921600, 1000000, 31250, 115200} {
		for _, fc := range []FlowControl{NoFlowControl, RTSCTS} {
			m := Mode{BaudRate: rate, FlowControl: fc}
			if err := p.SetMode(m); err != nil {
				if errors.Is(err, ErrUnsupported) {
					t.Logf("%v: %v", m, err)
					continue
				}
				t.Fatalf("SetMode(%v) = %v", m, err)
			}
			if got := portSpeed(t, p); got != int64(rate) {
				t.Errorf("%v: driver speed %d", m, got)
			}
		}
	}
}

func TestHWExclusive(t *testing.T) {
	name := hwPort(t)
	p, err := Open(name, Mode{BaudRate: 115200})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close() //nolint:errcheck // test cleanup
	if os.Geteuid() == 0 {
		t.Skip("root bypasses TIOCEXCL")
	}
	if p2, err := Open(name, Mode{BaudRate: 115200}); !errors.Is(err, ErrBusy) {
		if p2 != nil {
			_ = p2.Close() //nolint:errcheck // test cleanup
		}
		t.Fatalf("second Open = %v, want ErrBusy", err)
	}
}

func TestHWCloseUnblocksRead(t *testing.T) {
	name := hwPort(t)
	p, err := Open(name, Mode{BaudRate: 115200})
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		buf := make([]byte, 256)
		for {
			if _, err := p.Read(buf); err != nil {
				errc <- err
				return
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("Read = %v, want os.ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Read didn't return after Close")
	}
}

func TestHWControlLines(t *testing.T) {
	name := hwPort(t)
	p, err := Open(name, Mode{BaudRate: 115200})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close() //nolint:errcheck // test cleanup
	if _, err := p.ModemStatus(); err != nil {
		t.Errorf("ModemStatus = %v", err)
	}
	for _, on := range []bool{false, true} {
		if err := p.SetDTR(on); err != nil {
			t.Errorf("SetDTR(%v) = %v", on, err)
		}
		if err := p.SetRTS(on); err != nil {
			t.Errorf("SetRTS(%v) = %v", on, err)
		}
	}
	if err := p.SetLowLatency(true); err != nil && !errors.Is(err, ErrUnsupported) {
		t.Errorf("SetLowLatency = %v", err)
	}
	if err := p.ResetInput(); err != nil {
		t.Errorf("ResetInput = %v", err)
	}
	if _, err := p.InputWaiting(); err != nil {
		t.Errorf("InputWaiting = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.Drain(ctx); err != nil {
		t.Errorf("Drain = %v", err)
	}
}
