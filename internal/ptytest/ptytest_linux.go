package ptytest

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// Open opens a pty, closed when the test ends, and returns its master and the path of its slave.
func Open(t testing.TB) (*os.File, string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() }) //nolint:errcheck // test cleanup
	var n uint32
	err = controlFile(m, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return err
		}
		var err error
		n, err = unix.IoctlGetUint32(fd, unix.TIOCGPTN)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, fmt.Sprintf("/dev/pts/%d", n)
}

// IgnoredCflag are the c_cflag bits a pty doesn't keep: Linux forces CS8 and clears PARENB.
const IgnoredCflag = unix.CSIZE | unix.PARENB

// HonorsExclusive reports whether a pty slave refuses a second open after TIOCEXCL.
const HonorsExclusive = true
