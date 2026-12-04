package serial

import (
	"errors"
	"io/fs"
)

// Port methods return these inside a *PortError, which adds the "serial:" prefix.
var (
	// ErrUnsupported is returned for a setting or operation the platform or device doesn't
	// support. It matches errors.ErrUnsupported.
	ErrUnsupported error = &sentinel{"not supported", errors.ErrUnsupported}
	// ErrInvalidMode is returned for a Mode that fails Validate.
	ErrInvalidMode = errors.New("invalid mode")
	// ErrBusy is returned when a port is already open elsewhere.
	ErrBusy = errors.New("port busy")
	// ErrNotFound is returned when a port doesn't exist. It matches fs.ErrNotExist.
	ErrNotFound error = &sentinel{"port not found", fs.ErrNotExist}
	// ErrNotSerial is returned when opening something that isn't a serial port.
	ErrNotSerial = errors.New("not a serial port")
	// ErrDisconnected is returned when the device behind an open port goes away.
	ErrDisconnected = errors.New("device disconnected")
)

// sentinel is an error that also matches a standard error.
type sentinel struct {
	msg string
	is  error
}

func (e *sentinel) Error() string        { return e.msg }
func (e *sentinel) Is(target error) bool { return target == e.is }

// PortError records an error from an operation on a port.
type PortError struct {
	Op   string // operation, such as "open", "read" or "set mode"
	Port string // port name; empty for Ports
	Err  error
}

func (e *PortError) Error() string {
	if e.Port == "" {
		return "serial: " + e.Op + ": " + e.Err.Error()
	}
	return "serial: " + e.Op + " " + e.Port + ": " + e.Err.Error()
}

func (e *PortError) Unwrap() error { return e.Err }

// Timeout reports whether the error is a timeout, such as a passed deadline.
func (e *PortError) Timeout() bool {
	var t interface{ Timeout() bool }
	return errors.As(e.Err, &t) && t.Timeout()
}

// wrapErr wraps err in a PortError unless it is nil or already one.
func wrapErr(op, port string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*PortError](err); ok {
		return err
	}
	return &PortError{Op: op, Port: port, Err: err}
}
