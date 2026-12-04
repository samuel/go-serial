package serial

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// Ioctls from IOKit/serial/ioss.h. Both are _IOW('T', n, unsigned long).
const (
	iossDataLat = 0x80085400 // receive latency in microseconds
	iossIOSpeed = 0x80085402 // set input and output speed to any rate
)

// darwinSpeeds are the rates TIOCSETA accepts. Others go through IOSSIOSPEED.
var darwinSpeeds = map[int]bool{
	50: true, 75: true, 110: true, 134: true, 150: true, 200: true, 300: true, 600: true,
	1200: true, 1800: true, 2400: true, 4800: true, 7200: true, 9600: true, 14400: true,
	19200: true, 28800: true, 38400: true, 57600: true, 76800: true, 115200: true, 230400: true,
}

// placeholderSpeed is put in the termios for rates TIOCSETA doesn't accept. After IOSSIOSPEED,
// TIOCGETA reports the custom rate, and TIOCSETA rejects a termios holding it, so the
// placeholder is needed on every set, not only the first.
const placeholderSpeed = 9600

func setSpeed(t *unix.Termios, rate int) error {
	if !darwinSpeeds[rate] {
		rate = placeholderSpeed
	}
	setInt(&t.Ispeed, rate)
	setInt(&t.Ospeed, rate)
	return nil
}

// finishSpeed sets a non-standard rate with IOSSIOSPEED after TIOCSETA set the placeholder.
func finishSpeed(fd int, rate int) error {
	if darwinSpeeds[rate] {
		return nil
	}
	return ioctlSetUint64(fd, iossIOSpeed, uint64(rate))
}

// SetLowLatency sets the driver's receive latency (IOSSDATALAT) to 1 µs. The driver's default
// can't be read back, so turning it off isn't supported.
func (b *unixBackend) SetLowLatency(on bool) error {
	if !on {
		return ErrUnsupported
	}
	return b.control(func(fd int) error { return ioctlSetUint64(fd, iossDataLat, 1) })
}

// ioctlSetUint64 runs an ioctl that takes a pointer to an 8-byte integer. x/sys has no helper
// for that, and raw syscalls are deprecated on darwin, so it goes through IoctlSetWinsize, whose
// argument is also 8 bytes; the kernel copies the size encoded in req.
func ioctlSetUint64(fd int, req uint, v uint64) error {
	return unix.IoctlSetWinsize(fd, req, (*unix.Winsize)(unsafe.Pointer(&v)))
}
