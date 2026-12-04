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
	var minor uint32
	err = controlFile(m, func(fd int) error {
		if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
			return err
		}
		if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
			return err
		}
		// ptsname uses TIOCPTYGNAME, which needs a buffer x/sys can't pass; the slave's name
		// follows from the master's minor number.
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		minor = unix.Minor(uint64(st.Rdev))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, fmt.Sprintf("/dev/ttys%03d", minor)
}

// IgnoredCflag are the c_cflag bits a pty doesn't keep.
const IgnoredCflag = 0

// HonorsExclusive is false: macOS pty slaves ignore TIOCEXCL. Serial drivers honor it.
const HonorsExclusive = false
