package pty

import (
	"encoding/binary"
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// Open opens a pty and returns its primary and the path of its secondary.
func Open() (*os.File, string, error) {
	fd, _, errno := unix.Syscall(unix.SYS_POSIX_OPENPT, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0, 0)
	if errno != 0 {
		return nil, "", fmt.Errorf("%w: posix_openpt: %w", ErrUnavailable, errno)
	}
	if err := unix.SetNonblock(int(fd), true); err != nil {
		_ = unix.Close(int(fd)) //nolint:errcheck // the setup error is the one to report
		return nil, "", err
	}
	m := os.NewFile(fd, "ptmx")
	var n int
	err := controlFile(m, func(fd int) error {
		var err error
		n, err = ioctlGetInt32(fd, unix.TIOCGPTN)
		return err
	})
	if err != nil {
		_ = m.Close() //nolint:errcheck // the setup error is the one to report
		return nil, "", err
	}
	return m, fmt.Sprintf("/dev/pts/%d", n), nil
}

// ioctlGetInt32 runs an ioctl that returns a C int. unix.IoctlGetInt reads it into a Go int,
// which puts it in the wrong half on 64-bit big-endian systems.
func ioctlGetInt32(fd int, req uint) (int, error) {
	v, err := unix.IoctlGetInt(fd, req)
	if strconv.IntSize == 64 && binary.NativeEndian.Uint16([]byte{0, 1}) == 1 {
		v = int(uint64(v) >> 32)
	}
	return int(int32(v)), err
}
