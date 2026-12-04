//go:build linux || darwin || freebsd || openbsd

package serial

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"samuelks.com/serial/internal/ptytest"
)

// openPair opens the slave side of a pty as a Port.
func openPair(t *testing.T, mode Mode, o *Options) (*Port, *os.File) {
	t.Helper()
	m, name := ptytest.Open(t)
	p, err := o.Open(context.Background(), name, mode)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() }) //nolint:errcheck // test cleanup; may already be closed
	return p, m
}

// portSpeed returns the output speed in the port's termios.
func portSpeed(t *testing.T, p *Port) int64 {
	t.Helper()
	return int64(portTermios(t, p).Ospeed)
}

func portTermios(t *testing.T, p *Port) *unix.Termios {
	t.Helper()
	rc, err := p.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var tio *unix.Termios
	var terr error
	if err := rc.Control(func(fd uintptr) { tio, terr = unix.IoctlGetTermios(int(fd), ioctlGetTermios) }); err != nil {
		t.Fatal(err)
	}
	if terr != nil {
		t.Fatal(terr)
	}
	return tio
}

// readFull reads len(want) bytes from r within a few seconds and compares them.
func readFull(t *testing.T, r interface {
	io.Reader
	SetReadDeadline(time.Time) error
}, want []byte) {
	t.Helper()
	if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil {
		t.Fatalf("read: %v (got %q)", err, got)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("read %q, want %q", got, want)
	}
}

func TestUnixReadWrite(t *testing.T) {
	p, m := openPair(t, Mode{BaudRate: 115200}, nil)

	// Raw mode: CR, LF, and control characters pass through unchanged.
	out := []byte("hello\r\n\x03\x04\x11\x13\x00\xff")
	if _, err := p.Write(out); err != nil {
		t.Fatal(err)
	}
	readFull(t, m, out)

	in := []byte("world\r\x7f\x1a\n")
	if _, err := m.Write(in); err != nil {
		t.Fatal(err)
	}
	readFull(t, p, in)
}

func TestUnixReadDeadline(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	if err := p.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	n, err := p.Read(make([]byte, 10))
	if n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read = %d, %v; want os.ErrDeadlineExceeded", n, err)
	}
	if pe, ok := errors.AsType[*PortError](err); !ok || !pe.Timeout() {
		t.Fatalf("Read error %#v isn't a timeout *PortError", err)
	}
	if d := time.Since(start); d < 40*time.Millisecond {
		t.Fatalf("Read returned after %v, before the deadline", d)
	}
}

func TestUnixCloseUnblocksRead(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	errc := make(chan error, 1)
	go func() {
		_, err := p.Read(make([]byte, 10))
		errc <- err
	}()
	time.Sleep(50 * time.Millisecond)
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

// fillOutput writes until the pty's buffers are full and a write times out.
func fillOutput(t *testing.T, p *Port) {
	t.Helper()
	if err := p.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	for range 10000 {
		if _, err := p.Write(buf); err != nil {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("Write = %v, want os.ErrDeadlineExceeded", err)
			}
			return
		}
	}
	t.Fatal("output never filled up")
}

func TestUnixWriteDeadlineAndClose(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	fillOutput(t, p)

	if err := p.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := p.Write(make([]byte, 4096))
		errc <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("Write = %v, want os.ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Write didn't return after Close")
	}
}

func TestUnixConcurrentReadWrite(t *testing.T) {
	p, m := openPair(t, Mode{BaudRate: 115200}, nil)
	const size = 64 << 10
	out := bytes.Repeat([]byte("0123456789abcdef"), size/16)

	var wg sync.WaitGroup
	// Port → master.
	wg.Go(func() {
		if _, err := p.Write(out); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() { readFull(t, m, out) })
	// Master → port.
	wg.Go(func() {
		if _, err := m.Write(out); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() { readFull(t, p, out) })
	wg.Wait()
}

func TestUnixHangup(t *testing.T) {
	p, m := openPair(t, Mode{BaudRate: 9600}, nil)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err := p.Read(make([]byte, 10))
	if err != io.EOF && !errors.Is(err, ErrDisconnected) {
		t.Fatalf("Read after hangup = %v, want io.EOF or ErrDisconnected", err)
	}
}

func TestUnixHangupWhileReading(t *testing.T) {
	if runtime.GOOS == "openbsd" {
		t.Skip("OpenBSD doesn't wake a pty slave's reader when the master closes")
	}
	p, m := openPair(t, Mode{BaudRate: 9600}, nil)
	if err := p.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := p.Read(make([]byte, 10))
		errc <- err
	}()
	time.Sleep(50 * time.Millisecond) // let the read block
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != io.EOF && !errors.Is(err, ErrDisconnected) {
		t.Fatalf("Read during hangup = %v, want io.EOF or ErrDisconnected", err)
	}
}

func TestUnixExclusive(t *testing.T) {
	_, name := ptytest.Open(t)
	p, err := Open(name, Mode{BaudRate: 9600})
	if err != nil {
		t.Fatal(err)
	}
	if ptytest.HonorsExclusive && os.Geteuid() != 0 { // root bypasses TIOCEXCL
		if p2, err := Open(name, Mode{BaudRate: 9600}); !errors.Is(err, ErrBusy) {
			if p2 != nil {
				_ = p2.Close() //nolint:errcheck // test cleanup
			}
			t.Fatalf("second Open = %v, want ErrBusy", err)
		}
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	// Closing releases the port.
	shared := &Options{Shared: true}
	p, err = shared.Open(context.Background(), name, Mode{BaudRate: 9600})
	if err != nil {
		t.Fatalf("Open after Close = %v", err)
	}
	defer p.Close() //nolint:errcheck // test cleanup
	p2, err := shared.Open(context.Background(), name, Mode{BaudRate: 9600})
	if err != nil {
		t.Fatalf("second shared Open = %v", err)
	}
	if err := p2.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUnixOpenErrors(t *testing.T) {
	_, err := Open("/dev/serial-test-does-not-exist", Mode{BaudRate: 9600})
	if !errors.Is(err, ErrNotFound) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open(missing) = %v, want ErrNotFound", err)
	}
	if got, want := err.Error(), "serial: open /dev/serial-test-does-not-exist: port not found"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	_, err = Open("/dev/null", Mode{BaudRate: 9600})
	if !errors.Is(err, ErrNotSerial) {
		t.Fatalf("Open(/dev/null) = %v, want ErrNotSerial", err)
	}
}

func TestUnixUseAfterClose(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Read = %v, want os.ErrClosed", err)
	}
	if err := p.SetMode(Mode{BaudRate: 300}); !errors.Is(err, os.ErrClosed) {
		t.Errorf("SetMode = %v, want os.ErrClosed", err)
	}
	if _, err := p.InputWaiting(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("InputWaiting = %v, want os.ErrClosed", err)
	}
}

func TestUnixModeRoundTrip(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	modes := []Mode{
		{BaudRate: 115200},
		{BaudRate: 9600, DataBits: 7, Parity: EvenParity, StopBits: TwoStopBits},
		{BaudRate: 19200, DataBits: 6, Parity: OddParity},
		{BaudRate: 300, DataBits: 5, StopBits: OnePointFiveStopBits},
		{BaudRate: 57600, FlowControl: RTSCTS},
		{BaudRate: 2400, FlowControl: XONXOFF},
		{BaudRate: 1200, Parity: MarkParity},
		{BaudRate: 1200, Parity: SpaceParity},
	}
	for _, m := range modes {
		t.Run(m.String(), func(t *testing.T) {
			before := portTermios(t, p)
			want := *before
			wantErr := applyMode(&want, m)
			err := p.SetMode(m)
			if wantErr != nil {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("SetMode = %v, want ErrUnsupported", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Mode(); got != m.normalize() {
				t.Fatalf("Mode() = %v, want %v", got, m)
			}
			got := portTermios(t, p)
			if got.Cflag&^ptytest.IgnoredCflag != want.Cflag&^ptytest.IgnoredCflag {
				t.Errorf("cflag = %#x, want %#x", got.Cflag, want.Cflag)
			}
			if got.Iflag != want.Iflag {
				t.Errorf("iflag = %#x, want %#x", got.Iflag, want.Iflag)
			}
		})
	}
	if err := p.SetMode(Mode{BaudRate: 9600, FlowControl: DSRDTR}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetMode(DSRDTR) = %v, want ErrUnsupported", err)
	}
}

func TestUnixRawMode(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	tio := portTermios(t, p)
	if tio.Lflag&(unix.ICANON|unix.ECHO|unix.ISIG|unix.IEXTEN) != 0 {
		t.Errorf("lflag = %#x, want canonical mode, echo, and signals off", tio.Lflag)
	}
	if tio.Oflag&unix.OPOST != 0 {
		t.Errorf("oflag = %#x, want OPOST off", tio.Oflag)
	}
	if tio.Iflag&(unix.ICRNL|unix.IXON|unix.ISTRIP|unix.IMAXBEL) != 0 {
		t.Errorf("iflag = %#x, want ICRNL, IXON, ISTRIP, IMAXBEL off", tio.Iflag)
	}
	if tio.Cflag&(unix.CLOCAL|unix.CREAD) != unix.CLOCAL|unix.CREAD {
		t.Errorf("cflag = %#x, want CLOCAL and CREAD", tio.Cflag)
	}
	if tio.Cc[unix.VMIN] != 1 || tio.Cc[unix.VTIME] != 0 {
		t.Errorf("VMIN, VTIME = %d, %d; want 1, 0", tio.Cc[unix.VMIN], tio.Cc[unix.VTIME])
	}
}

func TestUnixHangupOnClose(t *testing.T) {
	for _, on := range []bool{true, false} {
		p, _ := openPair(t, Mode{BaudRate: 9600}, &Options{HangupOnClose: &on})
		if got := portTermios(t, p).Cflag&unix.HUPCL != 0; got != on {
			t.Errorf("HangupOnClose %v: HUPCL = %v", on, got)
		}
	}
}

func TestUnixInputWaitingAndReset(t *testing.T) {
	p, m := openPair(t, Mode{BaudRate: 9600}, nil)
	if _, err := m.Write([]byte("12345")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		n, err := p.InputWaiting()
		if err != nil {
			t.Fatal(err)
		}
		return n == 5
	})
	if err := p.ResetInput(); err != nil {
		t.Fatal(err)
	}
	if n, err := p.InputWaiting(); err != nil || n != 0 {
		t.Fatalf("InputWaiting after reset = %d, %v", n, err)
	}
	if err := p.ResetOutput(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.OutputWaiting(); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for condition")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUnixDrain(t *testing.T) {
	p, m := openPair(t, Mode{BaudRate: 115200}, nil)
	out := bytes.Repeat([]byte("x"), 1000)
	var wg sync.WaitGroup
	wg.Go(func() { readFull(t, m, out) })
	if _, err := p.Write(out); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if err := p.Drain(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Drain(canceled) = %v, want context.Canceled", err)
	}
}

func TestUnixModemLinesAndBreak(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	// ptys may not have modem lines; either way the error must be ErrUnsupported.
	check := func(name string, err error) {
		t.Helper()
		if err != nil && !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s = %v, want nil or ErrUnsupported", name, err)
		}
	}
	check("SetDTR", p.SetDTR(true))
	check("SetRTS", p.SetRTS(false))
	_, err := p.ModemStatus()
	check("ModemStatus", err)
	check("Break", p.Break(time.Millisecond))
}

func TestApplyMode(t *testing.T) {
	var tio unix.Termios
	if err := applyMode(&tio, Mode{BaudRate: 9600, DataBits: 7, Parity: OddParity, StopBits: TwoStopBits, FlowControl: RTSCTS}); err != nil {
		t.Fatal(err)
	}
	if tio.Cflag&unix.CSIZE != unix.CS7 {
		t.Errorf("CSIZE = %#x, want CS7", tio.Cflag&unix.CSIZE)
	}
	if tio.Cflag&(unix.PARENB|unix.PARODD) != unix.PARENB|unix.PARODD {
		t.Error("want PARENB|PARODD")
	}
	if tio.Cflag&unix.CSTOPB == 0 || tio.Cflag&unix.CRTSCTS == 0 {
		t.Error("want CSTOPB and CRTSCTS")
	}

	// Changing back clears what the earlier mode set.
	if err := applyMode(&tio, Mode{BaudRate: 9600, FlowControl: XONXOFF}); err != nil {
		t.Fatal(err)
	}
	if tio.Cflag&unix.CSIZE != unix.CS8 || tio.Cflag&(unix.PARENB|unix.PARODD|unix.CSTOPB|unix.CRTSCTS) != 0 {
		t.Errorf("cflag = %#x, want 8N1 without CRTSCTS", tio.Cflag)
	}
	if tio.Iflag&(unix.IXON|unix.IXOFF) != unix.IXON|unix.IXOFF {
		t.Errorf("iflag = %#x, want IXON|IXOFF", tio.Iflag)
	}

	// A failed apply leaves the termios unchanged.
	before := tio
	if err := applyMode(&tio, Mode{BaudRate: 9600, Parity: EvenParity, FlowControl: DSRDTR}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("applyMode(DSRDTR) = %v", err)
	}
	if tio != before {
		t.Error("failed applyMode changed the termios")
	}
}

func TestUnixWaitModemChange(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// A pty has no modem lines, so this either fails as unsupported or waits until ctx is done.
	_, err := p.WaitModemChange(ctx)
	if !errors.Is(err, ErrUnsupported) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitModemChange = %v, want ErrUnsupported or context.DeadlineExceeded", err)
	}
}
