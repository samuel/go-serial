//go:build freebsd || openbsd

package serial

import "golang.org/x/sys/unix"

// setSpeed sets the speed. BSD termios holds it as a plain number, and the driver rejects rates
// it can't produce.
func setSpeed(t *unix.Termios, rate int) error {
	setInt(&t.Ispeed, rate)
	setInt(&t.Ospeed, rate)
	return nil
}

func finishSpeed(int, int) error { return nil }
