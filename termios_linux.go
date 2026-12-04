package serial

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const ioctlInQueue = unix.TIOCINQ

// linuxSpeeds maps the rates with a termios speed code to the code. Other rates use BOTHER.
var linuxSpeeds = map[int]uint32{
	50:      unix.B50,
	75:      unix.B75,
	110:     unix.B110,
	134:     unix.B134,
	150:     unix.B150,
	200:     unix.B200,
	300:     unix.B300,
	600:     unix.B600,
	1200:    unix.B1200,
	1800:    unix.B1800,
	2400:    unix.B2400,
	4800:    unix.B4800,
	9600:    unix.B9600,
	19200:   unix.B19200,
	38400:   unix.B38400,
	57600:   unix.B57600,
	115200:  unix.B115200,
	230400:  unix.B230400,
	460800:  unix.B460800,
	500000:  unix.B500000,
	576000:  unix.B576000,
	921600:  unix.B921600,
	1000000: unix.B1000000,
	1152000: unix.B1152000,
	1500000: unix.B1500000,
	2000000: unix.B2000000,
	2500000: unix.B2500000,
	3000000: unix.B3000000,
	3500000: unix.B3500000,
	4000000: unix.B4000000,
}

// setSpeed sets the input and output speed. Rates without a speed code use BOTHER with the rate
// in c_ispeed/c_ospeed, which needs termios2 (or the powerpc termios, which has those fields).
// Clearing CIBAUD makes the input speed follow the output speed.
func setSpeed(t *unix.Termios, rate int) error {
	if rate > 1<<31-1 {
		return fmt.Errorf("%w: baud rate %d", ErrUnsupported, rate)
	}
	code, ok := linuxSpeeds[rate]
	if !ok {
		code = unix.BOTHER
	}
	t.Cflag &^= unix.CBAUD | unix.CIBAUD
	t.Cflag |= code
	t.Ispeed = uint32(rate)
	t.Ospeed = uint32(rate)
	return nil
}

// finishSpeed checks the speed the driver set. Drivers that can't produce a rate either keep the
// old speed or set the closest one they can, and the kernel reports it in c_ospeed.
func finishSpeed(fd int, rate int) error {
	t, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return err
	}
	return checkSpeedSet(rate, int64(t.Ospeed))
}

func clearMarkSpace(t *unix.Termios) {
	t.Cflag &^= unix.CMSPAR
}

// setMarkSpace sets mark or space parity: with CMSPAR, PARODD selects mark.
func setMarkSpace(t *unix.Termios, mark bool) error {
	t.Cflag |= unix.PARENB | unix.CMSPAR
	if mark {
		t.Cflag |= unix.PARODD
	}
	return nil
}

func drainFD(fd int) error {
	// TCSBRK with a non-zero argument is tcdrain.
	return unix.IoctlSetInt(fd, unix.TCSBRK, 1)
}

func flushFD(fd int, input, output bool) error {
	which := unix.TCIOFLUSH
	switch {
	case input && !output:
		which = unix.TCIFLUSH
	case output && !input:
		which = unix.TCOFLUSH
	}
	return unix.IoctlSetInt(fd, unix.TCFLSH, which)
}

func ioctlGetInt32(fd int, req uint) (int, error) {
	v, err := unix.IoctlGetUint32(fd, req)
	return int(int32(v)), err
}
