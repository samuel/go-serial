package serial

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The port is opened for overlapped I/O, and each Read, Write, and WaitModemChange waits for its
// operation together with the close event and its deadline's change event. Close, a passed
// deadline, or a canceled context cancels the operation with CancelIoEx, and the wait doesn't
// return until the driver has finished with the buffer.
//
// The handle isn't associated with the runtime's I/O completion port: the comm functions
// (GetCommState and so on) issue their own I/O on it, whose completions the runtime would not
// expect.

// ioBufSize is the size of the buffers reads and writes go through.
const ioBufSize = 64 << 10

// zeroReadPause is how long Read waits before reissuing a read that returned no data at once,
// so a driver that does that can't make it spin.
const zeroReadPause = 10 * time.Millisecond

// GetCommModemStatus bits.
const (
	msCTSOn  = 0x0010
	msDSROn  = 0x0020
	msRingOn = 0x0040
	msRLSDOn = 0x0080
)

// errStopped means an operation's stop event was set.
var errStopped = errors.New("stopped")

type windowsBackend struct {
	h       windows.Handle
	closeEv windows.Handle // manual reset, set by Close

	// mu is held for reading by every use of h and the events, and for writing by Close, so
	// they stay open until those uses end.
	mu     sync.RWMutex
	closed atomic.Bool

	rmu sync.Mutex // serializes reads, which share rop
	rop *overlappedOp
	rdl deadline

	wmu sync.Mutex // serializes writes, which share wop
	wop *overlappedOp
	wdl deadline

	mmu sync.Mutex // serializes WaitModemChange, which uses mop and the event mask
	mop *overlappedOp

	dmu sync.Mutex // serializes changes to the comm state

	charTime atomic.Int64
}

// overlappedOp is an operation's OVERLAPPED and buffer. They are heap allocated and kept in
// the backend, so they stay put while the driver uses them.
type overlappedOp struct {
	ov   windows.Overlapped
	buf  []byte
	mask uint32 // WaitCommEvent's result
}

func newOverlappedOp(bufSize int) (*overlappedOp, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	return &overlappedOp{ov: windows.Overlapped{HEvent: ev}, buf: make([]byte, bufSize)}, nil
}

// deadline is a read or write deadline. ev is an auto-reset event set when it changes, which
// wakes the operation waiting on it.
type deadline struct {
	mu sync.Mutex
	t  time.Time
	ev windows.Handle
}

func (d *deadline) set(t time.Time) error {
	d.mu.Lock()
	d.t = t
	d.mu.Unlock()
	return windows.SetEvent(d.ev)
}

func (d *deadline) get() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.t
}

func (d *deadline) passed() bool {
	t := d.get()
	return !t.IsZero() && !time.Now().Before(t)
}

func openBackend(ctx context.Context, name string, mode Mode, o *Options) (backend, error) {
	if o.Shared {
		return nil, fmt.Errorf("%w: shared access", ErrUnsupported)
	}
	if o.HangupOnClose != nil && !*o.HangupOnClose {
		return nil, fmt.Errorf("%w: keeping DTR and RTS on close", ErrUnsupported)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := windows.UTF16PtrFromString(devicePath(name))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, mapOpenErr(err)
	}
	b, err := setupBackend(h, mode, o)
	if err != nil {
		_ = windows.CloseHandle(h) // the setup error is the one to report
		return nil, err
	}
	return b, nil
}

// devicePath returns the path to open for a port name: COM3 becomes \\.\COM3, which COM10 and
// above need. Paths already starting with \\ are used as they are.
func devicePath(name string) string {
	if strings.HasPrefix(name, `\\`) {
		return name
	}
	return `\\.\` + name
}

func setupBackend(h windows.Handle, mode Mode, o *Options) (b *windowsBackend, err error) {
	var wd windows.DCB
	wd.DCBlength = uint32(unsafe.Sizeof(wd))
	if err := windows.GetCommState(h, &wd); err != nil {
		if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
			errors.Is(err, windows.ERROR_INVALID_HANDLE) {
			return nil, fmt.Errorf("%w: %w", ErrNotSerial, err)
		}
		return nil, mapCommErr(err)
	}
	d := fromWindowsDCB(&wd)
	makeRawDCB(&d)
	if err := applyModeDCB(&d, mode); err != nil {
		return nil, err
	}
	if o.DTR != nil {
		if err := setDTRControl(&d, *o.DTR); err != nil {
			return nil, err
		}
	}
	if o.RTS != nil {
		if err := setRTSControl(&d, *o.RTS); err != nil {
			return nil, err
		}
	}
	if err := setCommState(h, &wd, d, mode.BaudRate); err != nil {
		return nil, err
	}
	to := portTimeouts()
	if err := windows.SetCommTimeouts(h, &windows.CommTimeouts{
		ReadIntervalTimeout:         to.ReadIntervalTimeout,
		ReadTotalTimeoutMultiplier:  to.ReadTotalTimeoutMultiplier,
		ReadTotalTimeoutConstant:    to.ReadTotalTimeoutConstant,
		WriteTotalTimeoutMultiplier: to.WriteTotalTimeoutMultiplier,
		WriteTotalTimeoutConstant:   to.WriteTotalTimeoutConstant,
	}); err != nil {
		return nil, fmt.Errorf("set timeouts: %w", mapCommErr(err))
	}

	b = &windowsBackend{h: h}
	defer func() {
		if err != nil {
			b.closeEvents()
		}
	}()
	if b.closeEv, err = windows.CreateEvent(nil, 1, 0, nil); err != nil {
		return nil, err
	}
	if b.rdl.ev, err = windows.CreateEvent(nil, 0, 0, nil); err != nil {
		return nil, err
	}
	if b.wdl.ev, err = windows.CreateEvent(nil, 0, 0, nil); err != nil {
		return nil, err
	}
	if b.rop, err = newOverlappedOp(ioBufSize); err != nil {
		return nil, err
	}
	if b.wop, err = newOverlappedOp(ioBufSize); err != nil {
		return nil, err
	}
	if b.mop, err = newOverlappedOp(0); err != nil {
		return nil, err
	}
	b.charTime.Store(int64(charTime(mode)))
	return b, nil
}

// closeEvents closes the event handles that were created.
func (b *windowsBackend) closeEvents() {
	for _, h := range []windows.Handle{b.closeEv, b.rdl.ev, b.wdl.ev} {
		if h != 0 {
			_ = windows.CloseHandle(h) //nolint:errcheck // nothing to do on failure
		}
	}
	for _, op := range []*overlappedOp{b.rop, b.wop, b.mop} {
		if op != nil {
			_ = windows.CloseHandle(op.ov.HEvent) //nolint:errcheck // nothing to do on failure
		}
	}
}

func fromWindowsDCB(wd *windows.DCB) dcb {
	return dcb{
		BaudRate: wd.BaudRate, Flags: wd.Flags, XonLim: wd.XonLim, XoffLim: wd.XoffLim,
		ByteSize: wd.ByteSize, Parity: wd.Parity, StopBits: wd.StopBits,
		XonChar: wd.XonChar, XoffChar: wd.XoffChar,
		ErrorChar: wd.ErrorChar, EofChar: wd.EofChar, EvtChar: wd.EvtChar,
	}
}

// toWindowsDCB copies d into a copy of base, which holds the fields dcb doesn't.
func toWindowsDCB(base *windows.DCB, d dcb) windows.DCB {
	wd := *base
	wd.DCBlength = uint32(unsafe.Sizeof(wd))
	wd.BaudRate, wd.Flags, wd.XonLim, wd.XoffLim = d.BaudRate, d.Flags, d.XonLim, d.XoffLim
	wd.ByteSize, wd.Parity, wd.StopBits = d.ByteSize, d.Parity, d.StopBits
	wd.XonChar, wd.XoffChar = d.XonChar, d.XoffChar
	wd.ErrorChar, wd.EofChar, wd.EvtChar = d.ErrorChar, d.EofChar, d.EvtChar
	return wd
}

// setCommState sets d, with the fields it doesn't hold from old, the current state. If rate
// isn't 0, it then checks the rate the driver reports, as on Linux. On failure it restores old.
func setCommState(h windows.Handle, old *windows.DCB, d dcb, rate int) error {
	wd := toWindowsDCB(old, d)
	if err := windows.SetCommState(h, &wd); err != nil {
		return mapCommErr(err)
	}
	if rate == 0 {
		return nil
	}
	got := windows.DCB{DCBlength: uint32(unsafe.Sizeof(windows.DCB{}))}
	err := windows.GetCommState(h, &got)
	if err == nil {
		err = checkSpeedSet(rate, int64(got.BaudRate))
	}
	if err != nil {
		restore := *old
		_ = windows.SetCommState(h, &restore) //nolint:errcheck // reporting the original error
		return mapCommErr(err)
	}
	return nil
}

// acquire takes a read hold on mu, or fails if the port is closed. The caller releases it with
// b.mu.RUnlock. Holders must not acquire again: a waiting Close would deadlock them.
func (b *windowsBackend) acquire() error {
	b.mu.RLock()
	if b.closed.Load() {
		b.mu.RUnlock()
		return os.ErrClosed
	}
	return nil
}

// control runs f with the handle, holding it open.
func (b *windowsBackend) control(f func(h windows.Handle) error) error {
	if err := b.acquire(); err != nil {
		return err
	}
	defer b.mu.RUnlock()
	return mapCommErr(f(b.h))
}

// await waits for the overlapped operation ov and returns its byte count. It cancels the
// operation when the port is closed (os.ErrClosed), dl passes (os.ErrDeadlineExceeded), or
// stop is set (errStopped). dl and stop are optional. Even then it returns only after the
// operation has finished, with the bytes it transferred.
func (b *windowsBackend) await(ov *windows.Overlapped, dl *deadline, stop windows.Handle) (uint32, error) {
	handles := []windows.Handle{ov.HEvent, b.closeEv}
	if dl != nil {
		handles = append(handles, dl.ev)
	}
	if stop != 0 {
		handles = append(handles, stop)
	}
	var cause error
	for cause == nil {
		timeout := uint32(windows.INFINITE)
		if dl != nil {
			if t := dl.get(); !t.IsZero() {
				d := time.Until(t)
				if d <= 0 {
					cause = os.ErrDeadlineExceeded
					break
				}
				timeout = uint32(min((d+time.Millisecond-1)/time.Millisecond, windows.INFINITE-1))
			}
		}
		r, err := windows.WaitForMultipleObjects(handles, false, timeout)
		switch {
		case err != nil:
			cause = err
		case r == windows.WAIT_OBJECT_0:
			var n uint32
			err := windows.GetOverlappedResult(b.h, ov, &n, false)
			return n, err
		case r == uint32(windows.WAIT_TIMEOUT):
			// The deadline is checked at the top.
		case int(r) >= len(handles):
			cause = fmt.Errorf("WaitForMultipleObjects returned %#x", r)
		case handles[r] == b.closeEv:
			cause = os.ErrClosed
		case handles[r] == stop:
			cause = errStopped
		}
		// Otherwise the deadline changed; recompute the timeout.
	}
	_ = windows.CancelIoEx(b.h, ov) //nolint:errcheck // fails only if the operation already finished
	var n uint32
	err := windows.GetOverlappedResult(b.h, ov, &n, true)
	if err != nil && !errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
		return n, err
	}
	if err == nil {
		// It finished before the cancel took effect.
		return n, nil
	}
	return n, cause
}

func (b *windowsBackend) Read(p []byte) (int, error) {
	if err := b.acquire(); err != nil {
		return 0, err
	}
	defer b.mu.RUnlock()
	b.rmu.Lock()
	defer b.rmu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	op := b.rop
	buf := op.buf[:min(len(p), len(op.buf))]
	for {
		if b.rdl.passed() {
			return 0, os.ErrDeadlineExceeded
		}
		start := time.Now()
		if err := windows.ResetEvent(op.ov.HEvent); err != nil {
			return 0, err
		}
		err := windows.ReadFile(b.h, buf, nil, &op.ov)
		if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
			return 0, mapIOErr(err)
		}
		n, err := b.await(&op.ov, &b.rdl, 0)
		if n > 0 {
			// Data read before a deadline or Close is returned; the next Read reports the error.
			return copy(p, buf[:n]), nil
		}
		if err != nil {
			return 0, mapIOErr(err)
		}
		// No data: the read timeout passed, or the driver returned early. A device that is
		// gone fails the status check.
		var stat windows.ComStat
		if err := windows.ClearCommError(b.h, nil, &stat); err != nil {
			return 0, mapIOErr(err)
		}
		if time.Since(start) < zeroReadPause {
			time.Sleep(zeroReadPause)
		}
	}
}

func (b *windowsBackend) Write(p []byte) (int, error) {
	if err := b.acquire(); err != nil {
		return 0, err
	}
	defer b.mu.RUnlock()
	b.wmu.Lock()
	defer b.wmu.Unlock()
	op := b.wop
	total := 0
	for len(p) > 0 {
		if b.wdl.passed() {
			return total, os.ErrDeadlineExceeded
		}
		chunk := copy(op.buf, p)
		if err := windows.ResetEvent(op.ov.HEvent); err != nil {
			return total, err
		}
		err := windows.WriteFile(b.h, op.buf[:chunk], nil, &op.ov)
		if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
			return total, mapIOErr(err)
		}
		n, err := b.await(&op.ov, &b.wdl, 0)
		total += int(n)
		p = p[n:]
		if err != nil {
			return total, mapIOErr(err)
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (b *windowsBackend) Close() error {
	if !b.closed.CompareAndSwap(false, true) {
		return os.ErrClosed
	}
	// Wake every wait; they cancel their operations and release mu.
	_ = windows.SetEvent(b.closeEv) //nolint:errcheck // the event is valid until closeEvents
	b.mu.Lock()
	defer b.mu.Unlock()
	err := windows.CloseHandle(b.h)
	b.closeEvents()
	return err
}

func (b *windowsBackend) SetReadDeadline(t time.Time) error {
	if err := b.acquire(); err != nil {
		return err
	}
	defer b.mu.RUnlock()
	return b.rdl.set(t)
}

func (b *windowsBackend) SetWriteDeadline(t time.Time) error {
	if err := b.acquire(); err != nil {
		return err
	}
	defer b.mu.RUnlock()
	return b.wdl.set(t)
}

// updateDCB applies f to the current comm state and sets the result. A nonzero rate is
// checked against the rate the driver reports.
func (b *windowsBackend) updateDCB(f func(d *dcb) error, rate int) error {
	b.dmu.Lock()
	defer b.dmu.Unlock()
	return b.control(func(h windows.Handle) error {
		wd := windows.DCB{DCBlength: uint32(unsafe.Sizeof(windows.DCB{}))}
		if err := windows.GetCommState(h, &wd); err != nil {
			return err
		}
		d := fromWindowsDCB(&wd)
		if err := f(&d); err != nil {
			return err
		}
		return setCommState(h, &wd, d, rate)
	})
}

func (b *windowsBackend) SetMode(m Mode) error {
	if err := b.updateDCB(func(d *dcb) error { return applyModeDCB(d, m) }, m.BaudRate); err != nil {
		return err
	}
	b.charTime.Store(int64(charTime(m)))
	return nil
}

// SetDTR and SetRTS go through SetCommState rather than EscapeCommFunction: some USB serial
// drivers don't pass EscapeCommFunction changes on to the device.
func (b *windowsBackend) SetDTR(on bool) error {
	return b.updateDCB(func(d *dcb) error { return setDTRControl(d, on) }, 0)
}

func (b *windowsBackend) SetRTS(on bool) error {
	return b.updateDCB(func(d *dcb) error { return setRTSControl(d, on) }, 0)
}

func (b *windowsBackend) ModemStatus() (ModemStatus, error) {
	var s ModemStatus
	err := b.control(func(h windows.Handle) error {
		var err error
		s, err = modemStatus(h)
		return err
	})
	return s, err
}

func modemStatus(h windows.Handle) (ModemStatus, error) {
	var bits uint32
	if err := windows.GetCommModemStatus(h, &bits); err != nil {
		return ModemStatus{}, err
	}
	return ModemStatus{
		CTS: bits&msCTSOn != 0,
		DSR: bits&msDSROn != 0,
		RI:  bits&msRingOn != 0,
		DCD: bits&msRLSDOn != 0,
	}, nil
}

// WaitModemChange waits with WaitCommEvent, which reports a transition even if the line
// changes back before the wait returns.
func (b *windowsBackend) WaitModemChange(ctx context.Context) (ModemStatus, error) {
	if err := b.acquire(); err != nil {
		return ModemStatus{}, err
	}
	defer b.mu.RUnlock()
	b.mmu.Lock()
	defer b.mmu.Unlock()
	if err := windows.SetCommMask(b.h, windows.EV_CTS|windows.EV_DSR|windows.EV_RLSD|windows.EV_RING); err != nil {
		return ModemStatus{}, mapCommErr(err)
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return ModemStatus{}, err
	}
	// AfterFunc's stop function doesn't wait for a callback that has started, so wait for it
	// with done before closing the event it sets.
	done := make(chan struct{})
	stopAfter := context.AfterFunc(ctx, func() {
		_ = windows.SetEvent(stop)
		close(done)
	})
	defer func() {
		if !stopAfter() {
			<-done
		}
		_ = windows.CloseHandle(stop) //nolint:errcheck // nothing to do on failure
	}()

	op := b.mop
	if err := windows.ResetEvent(op.ov.HEvent); err != nil {
		return ModemStatus{}, err
	}
	err = windows.WaitCommEvent(b.h, &op.mask, &op.ov)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return ModemStatus{}, mapCommErr(err)
	}
	if _, err := b.await(&op.ov, nil, stop); err != nil {
		if errors.Is(err, errStopped) {
			return ModemStatus{}, ctx.Err()
		}
		return ModemStatus{}, mapCommErr(err)
	}
	s, err := modemStatus(b.h)
	return s, mapCommErr(err)
}

func (b *windowsBackend) SetBreak(on bool) error {
	return b.control(func(h windows.Handle) error {
		if on {
			return windows.SetCommBreak(h)
		}
		return windows.ClearCommBreak(h)
	})
}

// Drain polls the output queue so ctx can interrupt it, then waits for the last characters with
// FlushFileBuffers. That can block indefinitely (under flow control, for example), so it runs on
// a duplicate handle: Close isn't held up, and if ctx ends first the flush continues in the
// background with the device open.
func (b *windowsBackend) Drain(ctx context.Context) error {
	for {
		n, err := b.OutputWaiting()
		if err != nil {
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
	var dup windows.Handle
	err := b.control(func(h windows.Handle) error {
		p := windows.CurrentProcess()
		return windows.DuplicateHandle(p, h, p, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS)
	})
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		err := windows.FlushFileBuffers(dup)
		_ = windows.CloseHandle(dup) // the flush result is the one that matters
		done <- mapCommErr(err)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ResetInput and ResetOutput discard queued data without aborting pending reads and writes.
func (b *windowsBackend) ResetInput() error {
	return b.control(func(h windows.Handle) error { return windows.PurgeComm(h, windows.PURGE_RXCLEAR) })
}

func (b *windowsBackend) ResetOutput() error {
	return b.control(func(h windows.Handle) error { return windows.PurgeComm(h, windows.PURGE_TXCLEAR) })
}

func (b *windowsBackend) InputWaiting() (int, error) {
	s, err := b.comStat()
	return int(s.CBInQue), err
}

func (b *windowsBackend) OutputWaiting() (int, error) {
	s, err := b.comStat()
	return int(s.CBOutQue), err
}

func (b *windowsBackend) comStat() (windows.ComStat, error) {
	var s windows.ComStat
	err := b.control(func(h windows.Handle) error { return windows.ClearCommError(h, nil, &s) })
	return s, err
}

func (b *windowsBackend) SyscallConn() (syscall.RawConn, error) {
	return rawConn{b}, nil
}

// rawConn gives the port's handle to Control. Read and Write aren't supported: the handle
// isn't registered with the runtime poller.
type rawConn struct{ b *windowsBackend }

func (c rawConn) Control(f func(fd uintptr)) error {
	if err := c.b.acquire(); err != nil {
		return err
	}
	defer c.b.mu.RUnlock()
	f(uintptr(c.b.h))
	return nil
}

func (rawConn) Read(func(fd uintptr) bool) error  { return ErrUnsupported }
func (rawConn) Write(func(fd uintptr) bool) error { return ErrUnsupported }

func mapOpenErr(err error) error {
	switch {
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND),
		errors.Is(err, windows.ERROR_INVALID_NAME):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case errors.Is(err, windows.ERROR_ACCESS_DENIED), errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return fmt.Errorf("%w: %w", ErrBusy, err)
	}
	return err
}

// mapIOErr maps an error from I/O on an open port. After the device is unplugged, drivers fail
// I/O with one of several errors, including ERROR_ACCESS_DENIED and ERROR_OPERATION_ABORTED (an
// abort this package didn't request).
func mapIOErr(err error) error {
	switch {
	case err == nil, errors.Is(err, os.ErrClosed), errors.Is(err, os.ErrDeadlineExceeded):
		return err
	case isDisconnect(err):
		return fmt.Errorf("%w: %w", ErrDisconnected, err)
	}
	return err
}

// mapCommErr maps an error from a comm function: a setting or function the driver rejects is
// ErrUnsupported.
func mapCommErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, windows.ERROR_INVALID_PARAMETER), errors.Is(err, windows.ERROR_NOT_SUPPORTED),
		errors.Is(err, windows.ERROR_INVALID_FUNCTION):
		return fmt.Errorf("%w: %w", ErrUnsupported, err)
	}
	return mapIOErr(err)
}

func isDisconnect(err error) bool {
	for _, e := range []error{
		windows.ERROR_ACCESS_DENIED, windows.ERROR_BAD_COMMAND, windows.ERROR_GEN_FAILURE,
		windows.ERROR_OPERATION_ABORTED, windows.ERROR_DEVICE_NOT_CONNECTED,
		windows.ERROR_DEVICE_REMOVED, windows.ERROR_DEV_NOT_EXIST, windows.ERROR_NO_SUCH_DEVICE,
		windows.ERROR_FILE_NOT_FOUND,
	} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
