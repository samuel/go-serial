package ptytest

import (
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

// Open opens a pty, closed when the test ends, and returns its master and the path of its slave.
func Open(t testing.TB) (*os.File, string) {
	t.Helper()
	fd, _, errno := unix.Syscall(unix.SYS_POSIX_OPENPT, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0, 0)
	if errno != 0 {
		t.Skipf("no pty: %v", errno)
	}
	if err := unix.SetNonblock(int(fd), true); err != nil {
		t.Fatal(err)
	}
	m := os.NewFile(fd, "ptmx")
	t.Cleanup(func() { _ = m.Close() }) //nolint:errcheck // test cleanup
	var n int
	err := controlFile(m, func(fd int) error {
		var err error
		n, err = ioctlGetInt32(fd, unix.TIOCGPTN)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, fmt.Sprintf("/dev/pts/%d", n)
}

// IgnoredCflag are the c_cflag bits a pty doesn't keep.
const IgnoredCflag = 0

// HonorsExclusive reports whether a pty slave refuses a second open after TIOCEXCL.
const HonorsExclusive = true

// ioctlGetInt32 runs an ioctl that returns a C int. unix.IoctlGetInt reads it into a Go int,
// which puts it in the wrong half on 64-bit big-endian systems.
func ioctlGetInt32(fd int, req uint) (int, error) {
	v, err := unix.IoctlGetInt(fd, req)
	if strconv.IntSize == 64 && binary.NativeEndian.Uint16([]byte{0, 1}) == 1 {
		v = int(uint64(v) >> 32)
	}
	return int(int32(v)), err
}
