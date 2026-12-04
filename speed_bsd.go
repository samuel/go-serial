//go:build freebsd || openbsd

package serial

import (
	"fmt"
	"math"

	"golang.org/x/sys/unix"
)

// setSpeed sets the speed. BSD termios holds it as a plain number (uint32 on FreeBSD, int32 on
// OpenBSD), and the driver rejects rates it can't produce.
func setSpeed(t *unix.Termios, rate int) error {
	if rate > math.MaxInt32 {
		return fmt.Errorf("%w: baud rate %d", ErrUnsupported, rate)
	}
	setInt(&t.Ispeed, rate)
	setInt(&t.Ospeed, rate)
	return nil
}

func finishSpeed(int, int) error { return nil }
