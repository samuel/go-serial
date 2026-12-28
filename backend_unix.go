//go:build linux || darwin || freebsd || openbsd

package serial

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// unixBackend is a tty opened non-blocking and wrapped in an os.File, so reads and writes go
// through the runtime poller and support deadlines. Ioctls run inside RawConn.Control, which
// holds a reference on the fd so it can't be closed and reused underneath them.
type unixBackend struct {
	f         *os.File
	rc        syscall.RawConn
	exclusive bool
	closed    atomic.Bool
	// charTime is the time to send one character at the current mode, for pacing Drain.
	charTime atomic.Int64
	// rate is the current baud rate. Port serializes SetMode, the only writer.
	rate int

	dmu          sync.Mutex
	readDeadline time.Time // the caller's; used only when hangupPoll is set
}

func openBackend(ctx context.Context, name string, mode Mode, o *Options) (backend, error) {
	for {
		// After a cancel, Open has stopped waiting, so stop retrying.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// O_NONBLOCK keeps open from waiting for DCD, and lets the poller manage the fd.
		fd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.EINTR) {
			continue // see ignoringEINTR
		}
		if err != nil {
			return nil, mapOpenErr(err)
		}
		b, err := setupBackend(fd, name, mode, o)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return b, nil
	}
}

// ignoringEINTR runs f until it fails with something other than EINTR. A USB serial driver's
// open and ioctls can sleep on USB transfers (FreeBSD's ucom does), and the runtime's signals
// interrupt them. The tty ioctls used here are safe to repeat.
func ignoringEINTR(f func() error) error {
	for {
		if err := f(); !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// setupBackend configures an open tty fd and takes ownership of it: the returned backend owns fd,
// and on failure fd is closed.
func setupBackend(fd int, name string, mode Mode, o *Options) (*unixBackend, error) {
	if err := configureTTY(fd, mode, o); err != nil {
		_ = unix.Close(fd) // the setup error is the one to report
		return nil, err
	}

	// os.NewFile registers a non-blocking fd with the poller. From here on, f owns fd.
	f := os.NewFile(uintptr(fd), name)
	if f == nil {
		return nil, errors.New("invalid file descriptor")
	}
	fail := func(err error) (*unixBackend, error) {
		if !o.Shared {
			releaseExclusive(fd)
		}
		_ = f.Close() //nolint:errcheck // reporting the setup error
		return nil, err
	}
	if err := f.SetReadDeadline(time.Time{}); err != nil {
		// The poller rejected the fd, so reads would fail with EAGAIN.
		return fail(fmt.Errorf("poller unavailable for tty: %w", err))
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return fail(err)
	}
	b := &unixBackend{f: f, rc: rc, exclusive: !o.Shared, rate: mode.BaudRate}
	b.charTime.Store(int64(charTime(mode)))
	return b, nil
}

// configureTTY sets exclusive access, raw mode, mode, and the initial modem lines on fd. If a step
// after TIOCEXCL fails, it clears TIOCEXCL again.
func configureTTY(fd int, mode Mode, o *Options) (err error) {
	t, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.ENODEV) {
			return fmt.Errorf("%w: %w", ErrNotSerial, err)
		}
		return err
	}
	if !o.Shared {
		if err := unix.IoctlSetInt(fd, unix.TIOCEXCL, 0); err != nil {
			return fmt.Errorf("exclusive access: %w", err)
		}
		defer func() {
			if err != nil {
				releaseExclusive(fd)
			}
		}()
	}
	makeRaw(t)
	if o.HangupOnClose != nil {
		if *o.HangupOnClose {
			t.Cflag |= unix.HUPCL
		} else {
			t.Cflag &^= unix.HUPCL
		}
	}
	if err := applyMode(t, mode); err != nil {
		return err
	}
	if err := setTermios(fd, t, mode.BaudRate); err != nil {
		return mapIoctlErr(err)
	}
	if o.DTR != nil {
		if err := setModemLine(fd, unix.TIOCM_DTR, *o.DTR); err != nil {
			return fmt.Errorf("set DTR: %w", err)
		}
	}
	if o.RTS != nil {
		if err := setModemLine(fd, unix.TIOCM_RTS, *o.RTS); err != nil {
			return fmt.Errorf("set RTS: %w", err)
		}
	}
	return nil
}

// releaseExclusive clears TIOCEXCL after a failed open. Closing the fd doesn't clear it while
// something else holds the tty open (another shared open, or a pty's primary).
func releaseExclusive(fd int) {
	_ = unix.IoctlSetInt(fd, unix.TIOCNXCL, 0) //nolint:errcheck // the setup error is the one to report
}

func (b *unixBackend) Read(p []byte) (int, error) {
	if hangupPoll == 0 {
		n, err := b.f.Read(p)
		return n, mapIOErr(err)
	}
	// Wake at least every hangupPoll to retry the read, which fails once the device is gone.
	for {
		b.dmu.Lock()
		err := b.f.SetReadDeadline(pollDeadline(b.readDeadline))
		b.dmu.Unlock()
		if err != nil {
			if b.closed.Load() {
				return 0, os.ErrClosed // SetReadDeadline reports the poller's own error
			}
			return 0, unwrapPathErr(err)
		}
		n, err := b.f.Read(p)
		if n > 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
			return n, mapIOErr(err)
		}
		b.dmu.Lock()
		d := b.readDeadline
		b.dmu.Unlock()
		if !d.IsZero() && !time.Now().Before(d) {
			return n, mapIOErr(err)
		}
	}
}

// pollDeadline returns the read deadline to use for the caller's deadline d when polling for
// hangups.
func pollDeadline(d time.Time) time.Time {
	poll := time.Now().Add(hangupPoll)
	if d.IsZero() || d.After(poll) {
		return poll
	}
	return d
}

func (b *unixBackend) Write(p []byte) (int, error) {
	n, err := b.f.Write(p)
	return n, mapIOErr(err)
}

func (b *unixBackend) Close() error {
	b.closed.Store(true)
	if b.exclusive {
		// Linux keeps TIOCEXCL until the tty is released, which for some devices (such as a
		// pty secondary whose primary is still open) outlives this fd.
		_ = b.control(func(fd int) error { return unix.IoctlSetInt(fd, unix.TIOCNXCL, 0) }) //nolint:errcheck // best effort; closing anyway
	}
	return unwrapPathErr(b.f.Close())
}

func (b *unixBackend) SetReadDeadline(t time.Time) error {
	if hangupPoll == 0 {
		return unwrapPathErr(b.f.SetReadDeadline(t))
	}
	b.dmu.Lock()
	defer b.dmu.Unlock()
	b.readDeadline = t
	return unwrapPathErr(b.f.SetReadDeadline(pollDeadline(t)))
}

func (b *unixBackend) SetWriteDeadline(t time.Time) error {
	return unwrapPathErr(b.f.SetWriteDeadline(t))
}

func (b *unixBackend) SetMode(m Mode) error {
	err := b.control(func(fd int) error {
		t, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
		if err != nil {
			return err
		}
		old := *t
		if err := applyMode(t, m); err != nil {
			return err
		}
		if err := setTermios(fd, t, m.BaudRate); err != nil {
			// Restore through the same path, since on macOS the old termios may hold a custom
			// rate that TIOCSETA rejects.
			if serr := setSpeed(&old, b.rate); serr == nil {
				_ = setTermios(fd, &old, b.rate) //nolint:errcheck // reporting the original error
			}
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.rate = m.BaudRate
	b.charTime.Store(int64(charTime(m)))
	return nil
}

func (b *unixBackend) SetDTR(on bool) error {
	return b.control(func(fd int) error { return setModemLine(fd, unix.TIOCM_DTR, on) })
}

func (b *unixBackend) SetRTS(on bool) error {
	return b.control(func(fd int) error { return setModemLine(fd, unix.TIOCM_RTS, on) })
}

func (b *unixBackend) ModemStatus() (ModemStatus, error) {
	var bits int
	err := b.control(func(fd int) error {
		var err error
		bits, err = ioctlGetInt32(fd, unix.TIOCMGET)
		return err
	})
	if err != nil {
		return ModemStatus{}, err
	}
	return ModemStatus{
		CTS: bits&unix.TIOCM_CTS != 0,
		DSR: bits&unix.TIOCM_DSR != 0,
		RI:  bits&unix.TIOCM_RI != 0,
		DCD: bits&unix.TIOCM_CD != 0,
	}, nil
}

// modemCounters are transition counts of the CTS, DSR, RI, and DCD lines.
type modemCounters [4]int32

// modemPollInterval is how often WaitModemChange checks the modem lines.
const modemPollInterval = 10 * time.Millisecond

// WaitModemChange polls instead of using TIOCMIWAIT: that ioctl can only be interrupted by a
// signal, and while it runs inside Control it would also block Close. Where the driver counts
// transitions, comparing counts still catches pulses shorter than the poll interval.
func (b *unixBackend) WaitModemChange(ctx context.Context) (ModemStatus, error) {
	var counts modemCounters
	err := b.control(func(fd int) error {
		var err error
		counts, err = modemCounts(fd)
		return err
	})
	useCounts := err == nil
	if err != nil && !errors.Is(err, ErrUnsupported) {
		return ModemStatus{}, err
	}
	status, err := b.ModemStatus()
	if err != nil {
		return ModemStatus{}, err
	}
	t := time.NewTicker(modemPollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ModemStatus{}, ctx.Err()
		case <-t.C:
		}
		if useCounts {
			var c modemCounters
			err := b.control(func(fd int) error {
				var err error
				c, err = modemCounts(fd)
				return err
			})
			if err != nil {
				return ModemStatus{}, err
			}
			if c != counts {
				return b.ModemStatus()
			}
			// Drivers don't always count: the 8250 counts only while its modem status
			// interrupt is enabled (RTS/CTS flow control or no CLOCAL), so check the lines too.
		}
		s, err := b.ModemStatus()
		if err != nil {
			return ModemStatus{}, err
		}
		if s != status {
			return s, nil
		}
	}
}

func (b *unixBackend) SetBreak(on bool) error {
	req := uint(unix.TIOCCBRK)
	if on {
		req = unix.TIOCSBRK
	}
	return b.control(func(fd int) error { return unix.IoctlSetInt(fd, req, 0) })
}

// Drain polls the output queue so ctx can interrupt it, then waits for the last characters with
// the drain ioctl. That ioctl can't be interrupted and blocks Close while it runs, so it only
// runs once the queue is empty.
func (b *unixBackend) Drain(ctx context.Context) error {
	for {
		n, err := b.OutputWaiting()
		if errors.Is(err, ErrUnsupported) {
			break
		} else if err != nil {
			return err
		}
		if n == 0 {
			break
		}
		wait := min(max(time.Duration(n)*time.Duration(b.charTime.Load()), time.Millisecond), 100*time.Millisecond)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The drain ioctl can block for a long time, or indefinitely: FreeBSD's waits while the
	// driver reports the transmitter busy, which a device held off by flow control (or QEMU's
	// FTDI, which never reports idle) does. Inside Control it would also block Close, so it runs
	// on a duplicate fd instead. If ctx ends first, the drain continues in the background and
	// the device stays open until it finishes.
	var dup int
	err := b.control(func(fd int) error {
		var err error
		dup, err = unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
		return err
	})
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		err := drainFD(dup)
		_ = unix.Close(dup) // the drain result is the one that matters
		done <- mapIoctlErr(err)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *unixBackend) ResetInput() error {
	return b.control(func(fd int) error { return flushFD(fd, true, false) })
}

func (b *unixBackend) ResetOutput() error {
	return b.control(func(fd int) error { return flushFD(fd, false, true) })
}

func (b *unixBackend) InputWaiting() (int, error) {
	var n int
	err := b.control(func(fd int) error {
		var err error
		n, err = ioctlGetInt32(fd, ioctlInQueue)
		return err
	})
	return n, err
}

func (b *unixBackend) OutputWaiting() (int, error) {
	var n int
	err := b.control(func(fd int) error {
		var err error
		n, err = ioctlGetInt32(fd, unix.TIOCOUTQ)
		return err
	})
	return n, err
}

func (b *unixBackend) SyscallConn() (syscall.RawConn, error) {
	return b.rc, nil
}

// control runs f with the fd and maps its error.
func (b *unixBackend) control(f func(fd int) error) error {
	var ferr error
	err := b.rc.Control(func(fd uintptr) { ferr = ignoringEINTR(func() error { return f(int(fd)) }) })
	if err != nil {
		if b.closed.Load() {
			return os.ErrClosed
		}
		return err
	}
	return mapIoctlErr(ferr)
}

// setTermios sets t, whose speed setSpeed set for rate, then finishes the speed: on Linux it
// checks the rate the driver set, and on macOS it sets a non-standard rate with IOSSIOSPEED.
// EINVAL and ERANGE mean the driver rejected the mode, such as a rate it can't produce (the BSDs
// check rates in TIOCSETA), and become ErrUnsupported.
func setTermios(fd int, t *unix.Termios, rate int) error {
	err := unix.IoctlSetTermios(fd, ioctlSetTermios, t)
	if err == nil {
		err = finishSpeed(fd, rate)
	}
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ERANGE) {
		return fmt.Errorf("%w: %w", ErrUnsupported, err)
	}
	return err
}

// makeRaw sets t for raw byte transfer, as cfmakeraw does, and ignores the modem control lines
// so reads don't wait for DCD. Parity errors aren't checked.
func makeRaw(t *unix.Termios) {
	// IMAXBEL off: FreeBSD otherwise writes a BEL to the output when the input queue fills,
	// even in raw mode.
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR |
		unix.ICRNL | unix.IXON | unix.IXOFF | unix.IXANY | unix.INPCK | unix.IMAXBEL
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag |= unix.CLOCAL | unix.CREAD
	t.Cc[unix.VMIN] = 1
	t.Cc[unix.VTIME] = 0
}

// applyMode sets the speed, character format, and flow control in t from m, a validated mode.
// t is left unchanged on error.
func applyMode(t *unix.Termios, m Mode) error {
	m = m.normalize()
	nt := *t
	if err := setSpeed(&nt, m.BaudRate); err != nil {
		return err
	}

	nt.Cflag &^= unix.CSIZE
	switch m.DataBits {
	case 5:
		nt.Cflag |= unix.CS5
	case 6:
		nt.Cflag |= unix.CS6
	case 7:
		nt.Cflag |= unix.CS7
	default:
		nt.Cflag |= unix.CS8
	}

	nt.Cflag &^= unix.PARENB | unix.PARODD
	clearMarkSpace(&nt)
	switch m.Parity {
	case OddParity:
		nt.Cflag |= unix.PARENB | unix.PARODD
	case EvenParity:
		nt.Cflag |= unix.PARENB
	case MarkParity, SpaceParity:
		if err := setMarkSpace(&nt, m.Parity == MarkParity); err != nil {
			return err
		}
	}

	// With 5 data bits, CSTOPB gives 1.5 stop bits.
	if m.StopBits == OneStopBit {
		nt.Cflag &^= unix.CSTOPB
	} else {
		nt.Cflag |= unix.CSTOPB
	}

	nt.Cflag &^= unix.CRTSCTS
	nt.Iflag &^= unix.IXON | unix.IXOFF | unix.IXANY
	switch m.FlowControl {
	case RTSCTS:
		nt.Cflag |= unix.CRTSCTS
	case XONXOFF:
		nt.Iflag |= unix.IXON | unix.IXOFF
	case DSRDTR:
		return fmt.Errorf("%w: DSR/DTR flow control", ErrUnsupported)
	}

	*t = nt
	return nil
}

func setModemLine(fd int, line int, on bool) error {
	req := uint(unix.TIOCMBIC)
	if on {
		req = unix.TIOCMBIS
	}
	return unix.IoctlSetPointerInt(fd, req, line)
}

func mapOpenErr(err error) error {
	switch {
	case errors.Is(err, unix.ENOENT):
		return ErrNotFound
	case errors.Is(err, unix.EBUSY):
		return ErrBusy
	}
	return err
}

// mapIOErr maps a read or write error from the os.File.
func mapIOErr(err error) error {
	if err == nil || err == io.EOF {
		return err
	}
	err = unwrapPathErr(err)
	if isDisconnect(err) {
		return fmt.Errorf("%w: %w", ErrDisconnected, err)
	}
	return err
}

func mapIoctlErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.ENOTTY), errors.Is(err, unix.EOPNOTSUPP), errors.Is(err, unix.ENOSYS):
		return fmt.Errorf("%w: %w", ErrUnsupported, err)
	case isDisconnect(err):
		return fmt.Errorf("%w: %w", ErrDisconnected, err)
	}
	return err
}

// isDisconnect reports whether err means the device went away.
func isDisconnect(err error) bool {
	return errors.Is(err, unix.EIO) || errors.Is(err, unix.ENXIO) || errors.Is(err, unix.ENODEV)
}

// unwrapPathErr drops the *fs.PathError from an os.File error; PortError adds the port name.
func unwrapPathErr(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}
	return err
}
