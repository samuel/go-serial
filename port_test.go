package serial

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"
)

// fakeBackend records calls and returns errors set by the test.
type fakeBackend struct {
	calls   []string
	err     error // returned by every method except Read
	readErr error
	status  ModemStatus
}

func (f *fakeBackend) call(name string) error {
	f.calls = append(f.calls, name)
	return f.err
}

func (f *fakeBackend) Read(p []byte) (int, error) {
	f.calls = append(f.calls, "Read")
	return 0, f.readErr
}
func (f *fakeBackend) Write(p []byte) (int, error) {
	if err := f.call("Write"); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (f *fakeBackend) Close() error                      { return f.call("Close") }
func (f *fakeBackend) SetReadDeadline(time.Time) error   { return f.call("SetReadDeadline") }
func (f *fakeBackend) SetWriteDeadline(time.Time) error  { return f.call("SetWriteDeadline") }
func (f *fakeBackend) SetMode(Mode) error                { return f.call("SetMode") }
func (f *fakeBackend) SetDTR(bool) error                 { return f.call("SetDTR") }
func (f *fakeBackend) SetRTS(bool) error                 { return f.call("SetRTS") }
func (f *fakeBackend) ModemStatus() (ModemStatus, error) { return f.status, f.call("ModemStatus") }
func (f *fakeBackend) SetBreak(on bool) error {
	if on {
		return f.call("SetBreak(true)")
	}
	return f.call("SetBreak(false)")
}
func (f *fakeBackend) Drain(context.Context) error { return f.call("Drain") }
func (f *fakeBackend) ResetInput() error           { return f.call("ResetInput") }
func (f *fakeBackend) ResetOutput() error          { return f.call("ResetOutput") }
func (f *fakeBackend) InputWaiting() (int, error)  { return 3, f.call("InputWaiting") }
func (f *fakeBackend) OutputWaiting() (int, error) { return 4, f.call("OutputWaiting") }
func (f *fakeBackend) SyscallConn() (syscall.RawConn, error) {
	return nil, f.call("SyscallConn")
}

func newFakePort(f *fakeBackend) *Port {
	return newPort("fake0", Mode{BaudRate: 9600}.normalize(), f)
}

func TestPortSetMode(t *testing.T) {
	f := &fakeBackend{}
	p := newFakePort(f)

	if err := p.SetMode(Mode{BaudRate: 0}); !errors.Is(err, ErrInvalidMode) {
		t.Fatalf("SetMode(invalid) = %v, want ErrInvalidMode", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("invalid mode reached the backend: %v", f.calls)
	}

	want := Mode{BaudRate: 115200, DataBits: 8, FlowControl: RTSCTS}
	if err := p.SetMode(Mode{BaudRate: 115200, FlowControl: RTSCTS}); err != nil {
		t.Fatal(err)
	}
	if got := p.Mode(); got != want {
		t.Fatalf("Mode() = %v, want %v", got, want)
	}

	f.err = ErrUnsupported
	if err := p.SetMode(Mode{BaudRate: 300}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetMode = %v, want ErrUnsupported", err)
	}
	if got := p.Mode(); got != want {
		t.Fatalf("Mode() after failed SetMode = %v, want %v", got, want)
	}
}

func TestPortClose(t *testing.T) {
	f := &fakeBackend{}
	p := newFakePort(f)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("second Close = %v, want os.ErrClosed", err)
	}
	if want := []string{"Close"}; !slices.Equal(f.calls, want) {
		t.Fatalf("calls = %v, want %v", f.calls, want)
	}
}

func TestPortReadErrors(t *testing.T) {
	f := &fakeBackend{readErr: io.EOF}
	p := newFakePort(f)
	if _, err := p.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("Read = %v, want unwrapped io.EOF", err)
	}

	f.readErr = os.ErrDeadlineExceeded
	_, err := p.Read(make([]byte, 1))
	pe, ok := errors.AsType[*PortError](err)
	if !ok {
		t.Fatalf("Read = %#v, want *PortError", err)
	}
	if pe.Op != "read" || pe.Port != "fake0" {
		t.Fatalf("PortError = %+v", pe)
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) || !pe.Timeout() {
		t.Fatalf("Read = %v, want a timeout wrapping os.ErrDeadlineExceeded", err)
	}
	if got, want := err.Error(), "serial: read fake0: i/o timeout"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestPortDelegation(t *testing.T) {
	f := &fakeBackend{status: ModemStatus{CTS: true, DCD: true}}
	p := newFakePort(f)

	if p.Name() != "fake0" {
		t.Fatalf("Name() = %q", p.Name())
	}
	if n, err := p.Write([]byte("abc")); n != 3 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if err := p.SetDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := p.SetDTR(true); err != nil {
		t.Fatal(err)
	}
	if err := p.SetRTS(false); err != nil {
		t.Fatal(err)
	}
	if s, err := p.ModemStatus(); err != nil || s != f.status {
		t.Fatalf("ModemStatus = %+v, %v", s, err)
	}
	if err := p.Break(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.ResetInput(); err != nil {
		t.Fatal(err)
	}
	if err := p.ResetOutput(); err != nil {
		t.Fatal(err)
	}
	if n, err := p.InputWaiting(); n != 3 || err != nil {
		t.Fatalf("InputWaiting = %d, %v", n, err)
	}
	if n, err := p.OutputWaiting(); n != 4 || err != nil {
		t.Fatalf("OutputWaiting = %d, %v", n, err)
	}
	if _, err := p.SyscallConn(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"Write", "SetReadDeadline", "SetWriteDeadline", "SetDTR", "SetRTS", "ModemStatus",
		"SetBreak(true)", "SetBreak(false)", "Drain", "ResetInput", "ResetOutput",
		"InputWaiting", "OutputWaiting", "SyscallConn",
	}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls =\n%v\nwant\n%v", f.calls, want)
	}
}

func TestPortErrorsWrapped(t *testing.T) {
	f := &fakeBackend{err: syscall.EIO}
	p := newFakePort(f)
	errs := map[string]error{
		"set DTR":     p.SetDTR(true),
		"reset input": p.ResetInput(),
		"drain":       p.Drain(context.Background()),
	}
	for op, err := range errs {
		pe, ok := errors.AsType[*PortError](err)
		if !ok || pe.Op != op || !errors.Is(err, syscall.EIO) {
			t.Errorf("%s: got %#v, want *PortError wrapping EIO", op, err)
		}
	}
	// A break that fails to start doesn't try to stop.
	f.calls = nil
	if err := p.Break(time.Millisecond); !errors.Is(err, syscall.EIO) {
		t.Fatalf("Break = %v", err)
	}
	if want := []string{"SetBreak(true)"}; !slices.Equal(f.calls, want) {
		t.Fatalf("calls = %v, want %v", f.calls, want)
	}
}

func TestOpenInvalid(t *testing.T) {
	_, err := Open("fake0", Mode{})
	if !errors.Is(err, ErrInvalidMode) {
		t.Fatalf("Open = %v, want ErrInvalidMode", err)
	}
	if pe, ok := errors.AsType[*PortError](err); !ok || pe.Op != "open" {
		t.Fatalf("Open = %#v, want *PortError for open", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var o *Options
	if _, err := o.Open(ctx, "fake0", Mode{BaudRate: 9600}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Open with canceled ctx = %v, want context.Canceled", err)
	}
}

func TestErrNotFound(t *testing.T) {
	if !errors.Is(ErrNotFound, fs.ErrNotExist) {
		t.Fatal("ErrNotFound doesn't wrap fs.ErrNotExist")
	}
	if !errors.Is(ErrUnsupported, errors.ErrUnsupported) {
		t.Fatal("ErrUnsupported doesn't wrap errors.ErrUnsupported")
	}
}

func TestPortOptionalFeatures(t *testing.T) {
	p := newFakePort(&fakeBackend{})
	if err := p.SetRS485(RS485Config{Enabled: true}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("SetRS485 = %v, want ErrUnsupported", err)
	}
	if _, err := p.RS485(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("RS485 = %v, want ErrUnsupported", err)
	}
	if err := p.SetLowLatency(true); !errors.Is(err, ErrUnsupported) {
		t.Errorf("SetLowLatency = %v, want ErrUnsupported", err)
	}
	if _, err := p.WaitModemChange(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("WaitModemChange = %v, want ErrUnsupported", err)
	}
	if err := p.SetRS485(RS485Config{DelayAfterSend: -1}); err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("SetRS485(negative delay) = %v, want a validation error", err)
	}
}

func TestOpenCancelable(t *testing.T) {
	// A completed open is returned as is.
	f := &fakeBackend{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := openCancelable(ctx, func() (backend, error) { return f, nil })
	if err != nil || b != f {
		t.Fatalf("openCancelable = %v, %v", b, err)
	}

	// Canceling ends the wait for a blocked open, and the port it opens later is closed.
	release := make(chan struct{})
	closed := make(chan struct{})
	ctx, cancel = context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := openCancelable(ctx, func() (backend, error) {
			<-release
			return &closeNotifier{closed: closed}, nil
		})
		errc <- err
	}()
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("openCancelable after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel didn't end the wait for a blocked open")
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned open's port wasn't closed")
	}
}

// closeNotifier is a backend that reports Close on a channel.
type closeNotifier struct {
	fakeBackend
	closed chan struct{}
}

func (c *closeNotifier) Close() error {
	close(c.closed)
	return nil
}
