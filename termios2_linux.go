//go:build linux && !ppc64 && !ppc64le

package serial

import "golang.org/x/sys/unix"

// unix.Termios has the termios2 layout, with c_ispeed and c_ospeed, which arbitrary rates need.
const (
	ioctlGetTermios = unix.TCGETS2
	ioctlSetTermios = unix.TCSETS2
)
