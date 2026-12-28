package pty

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Open opens a pty and returns its primary and the path of its secondary.
func Open() (*os.File, string, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	var minor uint32
	err = controlFile(m, func(fd int) error {
		if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
			return err
		}
		if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
			return err
		}
		// ptsname uses TIOCPTYGNAME, which needs a buffer x/sys can't pass; the secondary's name
		// follows from the primary's minor number.
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		minor = unix.Minor(uint64(st.Rdev))
		return nil
	})
	if err != nil {
		_ = m.Close() //nolint:errcheck // the setup error is the one to report
		return nil, "", err
	}
	return m, fmt.Sprintf("/dev/ttys%03d", minor), nil
}
