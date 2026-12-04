package serial

import (
	"context"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Options holds settings used only when opening a port. The zero value is ready to use.
type Options struct {
	// DTR and RTS set the initial state of the output lines. Nil leaves the driver's default,
	// which on most platforms asserts both on open.
	DTR, RTS *bool
	// Shared allows other processes to open the port at the same time. By default a port is
	// opened for exclusive use (TIOCEXCL on unix). Windows ports are always exclusive, so
	// Shared returns ErrUnsupported there.
	Shared bool
	// HangupOnClose sets whether DTR and RTS drop when the port is closed (HUPCL on unix). Nil
	// leaves the driver's setting. Windows always drops them, so false returns ErrUnsupported
	// there.
	HangupOnClose *bool
}

// ModemStatus is the state of a port's modem input lines.
type ModemStatus struct {
	CTS bool // clear to send
	DSR bool // data set ready
	RI  bool // ring indicator
	DCD bool // data carrier detect
}

// backend is a platform's implementation of an open port. Its methods return unwrapped errors;
// Port adds the PortError.
type backend interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Close() error
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
	SetMode(m Mode) error
	SetDTR(on bool) error
	SetRTS(on bool) error
	ModemStatus() (ModemStatus, error)
	SetBreak(on bool) error
	Drain(ctx context.Context) error
	ResetInput() error
	ResetOutput() error
	InputWaiting() (int, error)
	OutputWaiting() (int, error)
	SyscallConn() (syscall.RawConn, error)
}

// Optional backend features. Port returns ErrUnsupported when the backend lacks one.
type (
	rs485Backend interface {
		SetRS485(c RS485Config) error
		RS485() (RS485Config, error)
	}
	lowLatencyBackend interface {
		SetLowLatency(on bool) error
	}
	modemWaitBackend interface {
		WaitModemChange(ctx context.Context) (ModemStatus, error)
	}
)

// Port is an open serial port.
//
// Read and Write may be called concurrently with each other and with the other methods. Close
// unblocks a pending Read or Write, which then returns an error wrapping os.ErrClosed.
type Port struct {
	name   string
	b      backend
	closed atomic.Bool

	mu   sync.Mutex
	mode Mode
}

// Open opens the named port with the given mode and default Options. The name is a device path
// on unix, such as /dev/ttyUSB0 or /dev/cu.usbserial-1410, and a name such as COM3 on Windows.
func Open(name string, mode Mode) (*Port, error) {
	var o Options
	return o.Open(context.Background(), name, mode)
}

// Open opens the named port with the given mode and these options. Canceling ctx makes Open
// return ctx's error without waiting for an open that is still in progress; if the driver's open
// then completes, the port is closed. Until it does, the port may still be busy. Canceling has no
// effect on the port once Open returns. A nil receiver means the default options.
func (o *Options) Open(ctx context.Context, name string, mode Mode) (*Port, error) {
	if o == nil {
		o = &Options{}
	}
	mode = mode.normalize()
	if err := mode.Validate(); err != nil {
		return nil, wrapErr("open", name, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, wrapErr("open", name, err)
	}
	b, err := openCancelable(ctx, func() (backend, error) { return openBackend(ctx, name, mode, o) })
	if err != nil {
		return nil, wrapErr("open", name, err)
	}
	return newPort(name, mode, b), nil
}

// openCancelable runs open in a goroutine, so ctx can end the wait: a driver's open can block, and
// the system call can't be interrupted. If ctx ends first, the backend open returns later is
// closed.
func openCancelable(ctx context.Context, open func() (backend, error)) (backend, error) {
	if ctx.Done() == nil {
		return open()
	}
	type result struct {
		b   backend
		err error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := open()
		ch <- result{b, err}
	}()
	select {
	case r := <-ch:
		return r.b, r.err
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.err == nil {
				_ = r.b.Close() //nolint:errcheck // nobody is left to report it to
			}
		}()
		return nil, ctx.Err()
	}
}

func newPort(name string, mode Mode, b backend) *Port {
	return &Port{name: name, b: b, mode: mode}
}

// Name returns the name the port was opened with.
func (p *Port) Name() string { return p.name }

// Read reads up to len(b) bytes. It blocks until at least one byte is available, the read
// deadline passes (an error wrapping os.ErrDeadlineExceeded), or the port is closed. It returns
// io.EOF, unwrapped, when the device hangs up.
func (p *Port) Read(b []byte) (int, error) {
	n, err := p.b.Read(b)
	if err == io.EOF {
		return n, err
	}
	return n, wrapErr("read", p.name, err)
}

// Write writes b, blocking until it is all queued for sending, the write deadline passes, or the
// port is closed. Use Drain to wait until it has been sent.
func (p *Port) Write(b []byte) (int, error) {
	n, err := p.b.Write(b)
	return n, wrapErr("write", p.name, err)
}

// Close closes the port. Closing a closed port returns an error wrapping os.ErrClosed.
func (p *Port) Close() error {
	if !p.closed.CompareAndSwap(false, true) {
		return wrapErr("close", p.name, os.ErrClosed)
	}
	return wrapErr("close", p.name, p.b.Close())
}

// SetDeadline sets the read and write deadlines. A zero time means no deadline.
func (p *Port) SetDeadline(t time.Time) error {
	if err := p.SetReadDeadline(t); err != nil {
		return err
	}
	return p.SetWriteDeadline(t)
}

// SetReadDeadline sets the deadline for pending and future Read calls. A zero time means no
// deadline.
func (p *Port) SetReadDeadline(t time.Time) error {
	return wrapErr("set read deadline", p.name, p.b.SetReadDeadline(t))
}

// SetWriteDeadline sets the deadline for pending and future Write calls. A zero time means no
// deadline.
func (p *Port) SetWriteDeadline(t time.Time) error {
	return wrapErr("set write deadline", p.name, p.b.SetWriteDeadline(t))
}

// Mode returns the port's current mode, with defaults filled in.
func (p *Port) Mode() Mode {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mode
}

// SetMode changes the port's line settings. On error the previous mode stays in effect.
func (p *Port) SetMode(m Mode) error {
	m = m.normalize()
	if err := m.Validate(); err != nil {
		return wrapErr("set mode", p.name, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.b.SetMode(m); err != nil {
		return wrapErr("set mode", p.name, err)
	}
	p.mode = m
	return nil
}

// SetDTR sets the DTR (data terminal ready) output line.
func (p *Port) SetDTR(on bool) error {
	return wrapErr("set DTR", p.name, p.b.SetDTR(on))
}

// SetRTS sets the RTS (request to send) output line. With RTSCTS flow control the driver
// controls RTS, and the result is platform-dependent.
func (p *Port) SetRTS(on bool) error {
	return wrapErr("set RTS", p.name, p.b.SetRTS(on))
}

// ModemStatus returns the state of the modem input lines.
func (p *Port) ModemStatus() (ModemStatus, error) {
	s, err := p.b.ModemStatus()
	return s, wrapErr("modem status", p.name, err)
}

// Break sends a break condition for duration d.
func (p *Port) Break(d time.Duration) error {
	if err := p.SetBreak(true); err != nil {
		return err
	}
	time.Sleep(d)
	return p.SetBreak(false)
}

// SetBreak starts or stops sending a break condition.
func (p *Port) SetBreak(on bool) error {
	return wrapErr("set break", p.name, p.b.SetBreak(on))
}

// Drain waits until all written data has been sent, or ctx is done. If ctx ends first, the
// wait for the last bytes still in the driver continues in the background, and the device
// stays open, so reopening it can fail with ErrBusy, until they are sent or the driver gives
// up.
func (p *Port) Drain(ctx context.Context) error {
	return wrapErr("drain", p.name, p.b.Drain(ctx))
}

// ResetInput discards data received but not yet read.
func (p *Port) ResetInput() error {
	return wrapErr("reset input", p.name, p.b.ResetInput())
}

// ResetOutput discards data written but not yet sent.
func (p *Port) ResetOutput() error {
	return wrapErr("reset output", p.name, p.b.ResetOutput())
}

// InputWaiting returns the number of bytes received but not yet read.
func (p *Port) InputWaiting() (int, error) {
	n, err := p.b.InputWaiting()
	return n, wrapErr("input waiting", p.name, err)
}

// OutputWaiting returns the number of bytes written but not yet sent.
func (p *Port) OutputWaiting() (int, error) {
	n, err := p.b.OutputWaiting()
	return n, wrapErr("output waiting", p.name, err)
}

// SyscallConn returns the underlying handle, for platform calls the package doesn't cover.
func (p *Port) SyscallConn() (syscall.RawConn, error) {
	c, err := p.b.SyscallConn()
	return c, wrapErr("syscall conn", p.name, err)
}

// WaitModemChange waits until one of the modem input lines (CTS, DSR, RI, DCD) changes, or ctx
// is done, and returns the new state. On unix the lines are checked every 10 ms, so a shorter
// pulse can be missed, except on Linux when the driver counts transitions (TIOCGICOUNT; the 8250
// counts only with RTS/CTS flow control or CLOCAL off). Windows waits with WaitCommEvent.
func (p *Port) WaitModemChange(ctx context.Context) (ModemStatus, error) {
	b, ok := p.b.(modemWaitBackend)
	if !ok {
		return ModemStatus{}, wrapErr("wait modem change", p.name, ErrUnsupported)
	}
	s, err := b.WaitModemChange(ctx)
	return s, wrapErr("wait modem change", p.name, err)
}

// SetRS485 sets the RS-485 mode. It is supported only on Linux, by drivers with RS-485 support.
func (p *Port) SetRS485(c RS485Config) error {
	if err := c.validate(); err != nil {
		return wrapErr("set RS-485", p.name, err)
	}
	b, ok := p.b.(rs485Backend)
	if !ok {
		return wrapErr("set RS-485", p.name, ErrUnsupported)
	}
	return wrapErr("set RS-485", p.name, b.SetRS485(c))
}

// RS485 returns the RS-485 mode, as the driver adjusted it.
func (p *Port) RS485() (RS485Config, error) {
	b, ok := p.b.(rs485Backend)
	if !ok {
		return RS485Config{}, wrapErr("RS-485", p.name, ErrUnsupported)
	}
	c, err := b.RS485()
	return c, wrapErr("RS-485", p.name, err)
}

// SetLowLatency asks the driver to deliver received data with as little delay as possible, at
// the cost of more CPU and USB traffic. On Linux it sets ASYNC_LOW_LATENCY, which for example
// sets an FTDI adapter's latency timer to 1 ms.
func (p *Port) SetLowLatency(on bool) error {
	b, ok := p.b.(lowLatencyBackend)
	if !ok {
		return wrapErr("set low latency", p.name, ErrUnsupported)
	}
	return wrapErr("set low latency", p.name, b.SetLowLatency(on))
}
