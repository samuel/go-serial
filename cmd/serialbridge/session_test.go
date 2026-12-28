package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"samuelks.com/serial"
)

// fakeDev is a device that records what is done to it.
type fakeDev struct {
	read   chan []byte
	modem  chan serial.ModemStatus
	gone   chan struct{}
	closed chan struct{}
	once   sync.Once

	mu        sync.Mutex
	opened    serial.Mode
	opts      serial.Options
	calls     []string
	written   bytes.Buffer
	status    serial.ModemStatus
	statusErr error
}

func newFakeDev() *fakeDev {
	return &fakeDev{
		read:   make(chan []byte),
		modem:  make(chan serial.ModemStatus),
		gone:   make(chan struct{}),
		closed: make(chan struct{}),
	}
}

func (d *fakeDev) record(format string, args ...any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, fmt.Sprintf(format, args...))
	return nil
}

func (d *fakeDev) Read(p []byte) (int, error) {
	select {
	case b := <-d.read:
		return copy(p, b), nil
	case <-d.gone:
		return 0, io.EOF
	case <-d.closed:
		return 0, os.ErrClosed
	}
}

func (d *fakeDev) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.written.Write(p)
}

func (d *fakeDev) Close() error {
	d.once.Do(func() { close(d.closed) })
	return nil
}

func (d *fakeDev) Name() string { return "fake" }

func (d *fakeDev) SetMode(m serial.Mode) error   { return d.record("mode %v", m) }
func (d *fakeDev) SetDTR(on bool) error          { return d.record("dtr %v", on) }
func (d *fakeDev) SetRTS(on bool) error          { return d.record("rts %v", on) }
func (d *fakeDev) SetBreak(on bool) error        { return d.record("break %v", on) }
func (d *fakeDev) Break(dur time.Duration) error { return d.record("break %v", dur) }
func (d *fakeDev) ResetInput() error             { return d.record("reset input") }
func (d *fakeDev) ResetOutput() error            { return d.record("reset output") }

func (d *fakeDev) ModemStatus() (serial.ModemStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status, d.statusErr
}

func (d *fakeDev) WaitModemChange(ctx context.Context) (serial.ModemStatus, error) {
	select {
	case st := <-d.modem:
		return st, nil
	case <-ctx.Done():
		return serial.ModemStatus{}, ctx.Err()
	}
}

func (d *fakeDev) getCalls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

func (d *fakeDev) getWritten() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.written.String()
}

// syncBuffer is a bytes.Buffer safe for concurrent use.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.b.Bytes())
}

type deadlineReader interface {
	io.Reader
	SetReadDeadline(time.Time) error
}

// readFull reads len(want) bytes from r and checks them.
func readFull(t *testing.T, r deadlineReader, want string) {
	t.Helper()
	if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil {
		t.Fatalf("read %q: %v", got, err)
	}
	if string(got) != want {
		t.Fatalf("read %q, want %q", got, want)
	}
}

// eventually waits for cond.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// devices hands out fake devices to the bridge's open function, one per open.
type devices chan *fakeDev

func (ds devices) open(_ context.Context, mode serial.Mode, opts *serial.Options) (device, error) {
	select {
	case d := <-ds:
		d.mu.Lock()
		d.opened, d.opts = mode, *opts
		d.mu.Unlock()
		return d, nil
	default:
		return nil, serial.ErrNotFound
	}
}

func testConfig(t *testing.T, rfc2217 bool, ds devices) *config {
	return &config{
		open:    ds.open,
		mode:    serial.Mode{BaudRate: 115200, DataBits: 8},
		rfc2217: rfc2217,
		retry:   2 * time.Millisecond,
		log:     slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
}

// harness runs a session over a net.Pipe.
type harness struct {
	t      *testing.T
	client net.Conn
	out    syncBuffer // everything the server sent
	sess   *session
}

func startSession(t *testing.T, cfg *config) *harness {
	server, client := net.Pipe()
	h := &harness{t: t, client: client}
	h.sess = newSession(t.Context(), cfg, server)
	go h.sess.run()
	go func() { _, _ = io.Copy(&h.out, client) }() //nolint:errcheck // ends when the pipe closes
	t.Cleanup(func() {
		_ = client.Close() //nolint:errcheck // test cleanup
		<-h.sess.done
	})
	return h
}

func (h *harness) send(s string) {
	h.t.Helper()
	if _, err := h.client.Write([]byte(s)); err != nil {
		h.t.Fatal(err)
	}
}

// expect waits until the server has sent want after what was checked before.
func (h *harness) expect(n *int, want string) {
	h.t.Helper()
	eventually(h.t, fmt.Sprintf("%q", want), func() bool { return len(h.out.Bytes()) >= *n+len(want) })
	if got := string(h.out.Bytes()[*n : *n+len(want)]); got != want {
		h.t.Fatalf("server sent %q, want %q", got, want)
	}
	*n += len(want)
}

func sb(cmd byte, v ...byte) string {
	return string(append(append([]byte{tnIAC, tnSB, optComPort, cmd}, v...), tnIAC, tnSE))
}

// TestRFC2217Session replays what pyserial's rfc2217:// client sends when it opens a port.
func TestRFC2217Session(t *testing.T) {
	dev := newFakeDev()
	dev.statusErr = serial.ErrUnsupported
	ds := make(devices, 1)
	ds <- dev
	h := startSession(t, testConfig(t, true, ds))
	var n int
	h.expect(&n, "\xff\xfb\x00\xff\xfd\x00\xff\xfb\x03\xff\xfd\x03\xff\xfd\x2c")
	eventually(t, "open", func() bool { return len(ds) == 0 && h.sess.device() != nil })

	// DO ECHO, WILL SGA, DO SGA, WILL COM-PORT-OPTION: only ECHO is answered.
	h.send("\xff\xfd\x01\xff\xfb\x03\xff\xfd\x03\xff\xfb\x2c")
	h.expect(&n, "\xff\xfc\x01")

	h.send(sb(cpSetBaudRate, 0, 0, 0x25, 0x80))
	h.expect(&n, sb(cpSetBaudRate+100, 0, 0, 0x25, 0x80))
	h.send(sb(cpSetDataSize, 7))
	h.expect(&n, sb(cpSetDataSize+100, 7))
	h.send(sb(cpSetParity, cpParityEven))
	h.expect(&n, sb(cpSetParity+100, cpParityEven))
	h.send(sb(cpSetStopSize, cpStop2))
	h.expect(&n, sb(cpSetStopSize+100, cpStop2))
	h.send(sb(cpSetControl, ctlFlowHardware))
	h.expect(&n, sb(cpSetControl+100, ctlFlowHardware))
	h.send(sb(cpSetControl, ctlInFlowQuery))
	h.expect(&n, sb(cpSetControl+100, ctlInFlowHardware))
	h.send(sb(cpSetControl, ctlDTROff))
	h.expect(&n, sb(cpSetControl+100, ctlDTROff))
	h.send(sb(cpSetControl, ctlRTSOn)) // already on
	h.expect(&n, sb(cpSetControl+100, ctlRTSOn))
	h.send(sb(cpSetControl, ctlBreakOn) + sb(cpSetControl, ctlBreakOff))
	h.expect(&n, sb(cpSetControl+100, ctlBreakOn)+sb(cpSetControl+100, ctlBreakOff))
	h.send(sb(cpPurgeData, purgeBoth))
	h.expect(&n, sb(cpPurgeData+100, purgeBoth))

	// A rate with an IAC byte (0x0001c2ff = 115455) is escaped both ways.
	h.send(sb(cpSetBaudRate, 0, 1, 0xc2, 0xff, 0xff))
	h.expect(&n, sb(cpSetBaudRate+100, 0, 1, 0xc2, 0xff, 0xff))
	// A query, an invalid data size, and 1.5 stop bits with 7 data bits are answered with the
	// current setting.
	h.send(sb(cpSetBaudRate, 0, 0, 0, 0) + sb(cpSetDataSize, 9) + sb(cpSetStopSize, cpStop15))
	h.expect(&n, sb(cpSetBaudRate+100, 0, 1, 0xc2, 0xff, 0xff)+sb(cpSetDataSize+100, 7)+sb(cpSetStopSize+100, cpStop2))
	h.send(sb(cpSignature))
	h.expect(&n, sb(cpSignature+100, []byte("samuelks.com/serial serialbridge")...))

	// Data: IAC IAC from the client is one 0xff, and 0xff from the device is doubled.
	h.send("a\xff\xffb")
	eventually(t, "device write", func() bool { return dev.getWritten() == "a\xffb" })
	dev.read <- []byte("x\xffy")
	h.expect(&n, "x\xff\xffy")

	want := []string{
		"mode 9600 8N1",
		"mode 9600 7N1",
		"mode 9600 7E1",
		"mode 9600 7E2",
		"mode 9600 7E2 rtscts",
		"dtr false",
		"break true",
		"break false",
		"reset input",
		"reset output",
		"mode 115455 7E2 rtscts",
	}
	if got := dev.getCalls(); !reflect.DeepEqual(got, want) {
		t.Errorf("device calls:\n%q\nwant\n%q", got, want)
	}
}

func TestModemNotify(t *testing.T) {
	dev := newFakeDev()
	dev.status = serial.ModemStatus{CTS: true}
	ds := make(devices, 1)
	ds <- dev
	h := startSession(t, testConfig(t, true, ds))
	var n int
	h.expect(&n, "\xff\xfb\x00\xff\xfd\x00\xff\xfb\x03\xff\xfd\x03\xff\xfd\x2c")
	h.expect(&n, sb(cpNotifyModemState+100, msCTS)) // the state on open

	dev.modem <- serial.ModemStatus{DSR: true}
	h.expect(&n, sb(cpNotifyModemState+100, msDSR|msDeltaCTS|msDeltaDSR))

	h.send(sb(cpSetModemMask, msDSR|msDeltaDSR))
	h.expect(&n, sb(cpSetModemMask+100, msDSR|msDeltaDSR))
	dev.modem <- serial.ModemStatus{DSR: true, RI: true} // no masked change
	dev.modem <- serial.ModemStatus{RI: true}
	h.expect(&n, sb(cpNotifyModemState+100, msDeltaDSR))
	h.send(sb(cpNotifyModemState) + sb(cpNotifyLineState) + sb(cpSetLineMask, 0))
	h.expect(&n, sb(cpNotifyModemState+100, 0)+sb(cpNotifyLineState+100, lineStateIdle)+sb(cpSetLineMask+100, 0))
}

func TestFlowSuspend(t *testing.T) {
	dev := newFakeDev()
	dev.statusErr = serial.ErrUnsupported
	ds := make(devices, 1)
	ds <- dev
	h := startSession(t, testConfig(t, true, ds))
	var n int
	h.expect(&n, "\xff\xfb\x00\xff\xfd\x00\xff\xfb\x03\xff\xfd\x03\xff\xfd\x2c")
	eventually(t, "open", func() bool { return h.sess.device() != nil })

	h.send(sb(cpFlowSuspend))
	eventually(t, "suspend", func() bool {
		h.sess.mu.Lock()
		defer h.sess.mu.Unlock()
		return h.sess.suspended != nil
	})
	dev.read <- []byte("held")
	time.Sleep(20 * time.Millisecond)
	if got := h.out.Bytes()[n:]; len(got) != 0 {
		t.Fatalf("sent %q while suspended", got)
	}
	h.send(sb(cpFlowResume))
	h.expect(&n, "held")
}

func TestReconnect(t *testing.T) {
	dev1, dev2 := newFakeDev(), newFakeDev()
	dev1.statusErr = serial.ErrUnsupported
	dev2.statusErr = serial.ErrUnsupported
	ds := make(devices, 1)
	ds <- dev1
	h := startSession(t, testConfig(t, true, ds))
	var n int
	h.expect(&n, "\xff\xfb\x00\xff\xfd\x00\xff\xfb\x03\xff\xfd\x03\xff\xfd\x2c")
	eventually(t, "open", func() bool { return h.sess.device() != nil })
	if dev1.opts.DTR != nil || dev1.opts.RTS != nil {
		t.Errorf("first open set lines: %+v", dev1.opts)
	}

	h.send(sb(cpSetBaudRate, 0, 0, 0x12, 0xc0) + sb(cpSetControl, ctlDTROff))
	h.expect(&n, sb(cpSetBaudRate+100, 0, 0, 0x12, 0xc0)+sb(cpSetControl+100, ctlDTROff))

	close(dev1.gone)
	eventually(t, "device gone", func() bool { return h.sess.device() == nil })
	// Settings changed while the device is gone apply when it returns.
	h.send(sb(cpSetParity, cpParityOdd))
	h.expect(&n, sb(cpSetParity+100, cpParityOdd))
	h.send("held") // waits for the device
	ds <- dev2
	eventually(t, "reopen", func() bool { return h.sess.device() == device(dev2) })

	dev2.mu.Lock()
	mode, opts := dev2.opened, dev2.opts
	dev2.mu.Unlock()
	if want := (serial.Mode{BaudRate: 4800, DataBits: 8, Parity: serial.OddParity}); mode != want {
		t.Errorf("reopened with %v, want %v", mode, want)
	}
	if opts.DTR == nil || *opts.DTR || opts.RTS == nil || !*opts.RTS {
		t.Errorf("reopened with DTR %v, RTS %v", opts.DTR, opts.RTS)
	}
	h.send("kept")
	eventually(t, "write", func() bool { return dev2.getWritten() == "heldkept" })
	dev2.read <- []byte("back")
	h.expect(&n, "back")
}

func TestRawSession(t *testing.T) {
	dev := newFakeDev()
	ds := make(devices, 1)
	ds <- dev
	h := startSession(t, testConfig(t, false, ds))
	eventually(t, "open", func() bool { return h.sess.device() != nil })
	h.send("\xff\xfd\x01raw")
	eventually(t, "write", func() bool { return dev.getWritten() == "\xff\xfd\x01raw" })
	var n int
	dev.read <- []byte("\xff\xff")
	h.expect(&n, "\xff\xff")

	// The client leaving closes the device.
	if err := h.client.Close(); err != nil {
		t.Fatal(err)
	}
	<-h.sess.done
	select {
	case <-dev.closed:
	default:
		t.Error("device not closed")
	}
}

func TestServe(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprint("replace=", replace), func(t *testing.T) {
			ds := make(devices, 2)
			dev1, dev2 := newFakeDev(), newFakeDev()
			ds <- dev1
			ds <- dev2
			cfg := testConfig(t, false, ds)
			if replace {
				cfg.second = secondReplace
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			served := make(chan error, 1)
			go func() { served <- serve(ctx, cfg, ln, sessionStarter(cfg)) }()

			c1, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c1.Close() //nolint:errcheck // test cleanup
			if _, err := c1.Write([]byte("one")); err != nil {
				t.Fatal(err)
			}
			eventually(t, "first client", func() bool { return dev1.getWritten() == "one" })

			c2, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c2.Close() //nolint:errcheck // test cleanup
			// The rejected or replaced client sees EOF.
			gone := c2
			if replace {
				gone = c1
			}
			if err := gone.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if n, err := gone.Read(make([]byte, 1)); err != io.EOF {
				t.Errorf("closed client read = %d, %v; want EOF", n, err)
			}
			if replace {
				<-dev1.closed
				if _, err := c2.Write([]byte("two")); err != nil {
					t.Fatal(err)
				}
				eventually(t, "second client", func() bool { return dev2.getWritten() == "two" })
			}

			cancel()
			if err := <-served; err != nil {
				t.Errorf("serve = %v", err)
			}
			if replace {
				<-dev2.closed
			} else {
				<-dev1.closed
			}
		})
	}
}
