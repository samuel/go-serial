//go:build freebsd || openbsd

package serial

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func listPorts() ([]PortInfo, error) {
	entries, err := os.ReadDir("/dev")
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	ports := bsdPorts(names)
	// OpenBSD's hw.ucomnames would say which cuaU nodes are attached, but x/sys can't read
	// it: its sysctl name table doesn't have it, and OpenBSD allows no raw syscalls.
	if runtime.GOOS == "freebsd" {
		describeFreeBSD(ports, unix.Sysctl)
	}
	return ports, nil
}
