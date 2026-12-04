//go:build linux && (ppc64 || ppc64le)

package serial

import "golang.org/x/sys/unix"

// powerpc has no termios2; its termios already has c_ispeed and c_ospeed.
const (
	ioctlGetTermios = unix.TCGETS
	ioctlSetTermios = unix.TCSETS
)
