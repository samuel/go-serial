//go:build darwin || freebsd || openbsd

package serial

import (
	"encoding/binary"
	"fmt"
	"strconv"

	"golang.org/x/sys/unix"
)

const (
	ioctlGetTermios = unix.TIOCGETA
	ioctlSetTermios = unix.TIOCSETA
	// ioctlInQueue is FIONREAD, _IOR('f', 127, int), which x/sys doesn't define for these.
	ioctlInQueue = 0x4004667f

	// Flags for TIOCFLUSH from sys/fcntl.h.
	fREAD  = 0x1
	fWRITE = 0x2
)

// modemCounts is unsupported; WaitModemChange polls the line state instead.
func modemCounts(int) (modemCounters, error) { return modemCounters{}, unix.ENOTTY }

// setInt sets a termios field whose integer type differs between platforms.
func setInt[T ~int32 | ~uint32 | ~uint64](p *T, v int) {
	*p = T(v)
}

func clearMarkSpace(*unix.Termios) {}

func setMarkSpace(*unix.Termios, bool) error {
	return fmt.Errorf("%w: mark and space parity", ErrUnsupported)
}

func drainFD(fd int) error {
	return unix.IoctlSetInt(fd, unix.TIOCDRAIN, 0)
}

func flushFD(fd int, input, output bool) error {
	var which int
	if input {
		which |= fREAD
	}
	if output {
		which |= fWRITE
	}
	return unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, which)
}

// ioctlGetInt32 runs an ioctl that stores a C int. unix.IoctlGetInt passes a Go int, so on a
// 64-bit big-endian platform the value lands in the high half.
func ioctlGetInt32(fd int, req uint) (int, error) {
	v, err := unix.IoctlGetInt(fd, req)
	if strconv.IntSize == 64 && binary.NativeEndian.Uint16([]byte{0, 1}) == 1 {
		v = int(uint64(v) >> 32)
	}
	return int(int32(v)), err
}
