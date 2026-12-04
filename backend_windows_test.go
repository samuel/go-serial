package serial

import (
	"errors"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// portSpeed returns the baud rate in the port's DCB.
func portSpeed(t *testing.T, p *Port) int64 {
	t.Helper()
	rc, err := p.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	wd := windows.DCB{DCBlength: uint32(unsafe.Sizeof(windows.DCB{}))}
	var derr error
	if err := rc.Control(func(fd uintptr) { derr = windows.GetCommState(windows.Handle(fd), &wd) }); err != nil {
		t.Fatal(err)
	}
	if derr != nil {
		t.Fatal(derr)
	}
	return int64(wd.BaudRate)
}

func TestDevicePath(t *testing.T) {
	for in, want := range map[string]string{
		"COM3":        `\\.\COM3`,
		"COM12":       `\\.\COM12`,
		`\\.\COM3`:    `\\.\COM3`,
		`\\?\COM3`:    `\\?\COM3`,
		"CNCA0":       `\\.\CNCA0`,
		`\\.\pipe\pp`: `\\.\pipe\pp`,
	} {
		if got := devicePath(in); got != want {
			t.Errorf("devicePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWindowsOpenErrors(t *testing.T) {
	tests := []struct {
		name string
		want error
	}{
		{"COM254", ErrNotFound},
		{"NUL", ErrNotSerial},
	}
	for _, tt := range tests {
		if _, err := Open(tt.name, Mode{BaudRate: 9600}); !errors.Is(err, tt.want) {
			t.Errorf("Open(%s) = %v, want %v", tt.name, err, tt.want)
		}
	}
	if _, err := (&Options{Shared: true}).Open(t.Context(), "COM254", Mode{BaudRate: 9600}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Open(Shared) = %v, want ErrUnsupported", err)
	}
	off := false
	if _, err := (&Options{HangupOnClose: &off}).Open(t.Context(), "COM254", Mode{BaudRate: 9600}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Open(HangupOnClose false) = %v, want ErrUnsupported", err)
	}
}

func TestWindowsErrorMapping(t *testing.T) {
	tests := []struct {
		err  error
		f    func(error) error
		want error
	}{
		{windows.ERROR_FILE_NOT_FOUND, mapOpenErr, ErrNotFound},
		{windows.ERROR_ACCESS_DENIED, mapOpenErr, ErrBusy},
		{windows.ERROR_ACCESS_DENIED, mapIOErr, ErrDisconnected},
		{windows.ERROR_OPERATION_ABORTED, mapIOErr, ErrDisconnected},
		{windows.ERROR_DEVICE_NOT_CONNECTED, mapIOErr, ErrDisconnected},
		{windows.ERROR_INVALID_PARAMETER, mapCommErr, ErrUnsupported},
		{windows.ERROR_GEN_FAILURE, mapCommErr, ErrDisconnected},
	}
	for _, tt := range tests {
		if got := tt.f(tt.err); !errors.Is(got, tt.want) || !errors.Is(got, tt.err) {
			t.Errorf("mapping %v = %v, want %v wrapping it", tt.err, got, tt.want)
		}
	}
}
