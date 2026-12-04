// Package serial reads and writes serial ports on Linux, macOS, Windows, FreeBSD, and OpenBSD
// without cgo.
//
// Open a port with a Mode, then use it as an io.ReadWriteCloser:
//
//	p, err := serial.Open("/dev/ttyUSB0", serial.Mode{BaudRate: 115200})
//	if err != nil {
//		return err
//	}
//	defer p.Close()
//
// A Read blocks until data arrives. Use SetReadDeadline to bound it; a Read past the deadline
// returns an error wrapping os.ErrDeadlineExceeded. Close unblocks a pending Read from another
// goroutine. When the device hangs up or is unplugged, Read returns io.EOF or an error wrapping
// ErrDisconnected.
//
// Use Options to control exclusive access and the initial DTR and RTS state, and to pass a
// context to the open.
//
// Errors from a Port are *PortError values wrapping the underlying cause, so errors.Is works
// with the sentinel errors here and with os.ErrClosed and os.ErrDeadlineExceeded.
package serial
