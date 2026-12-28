package pty

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ptmget is OpenBSD's struct ptmget.
type ptmget struct {
	cfd int32 // primary
	sfd int32 // secondary
	cn  [16]byte
	sn  [16]byte // secondary path
}

// ptmGet is PTMGET, _IOR('t', 1, struct ptmget).
const ptmGet = 0x40000000 | uint(unsafe.Sizeof(ptmget{}))<<16 | 't'<<8 | 1

// Open opens a pty and returns its primary and the path of its secondary.
func Open() (*os.File, string, error) {
	ptm, err := unix.Open("/dev/ptm", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", fmt.Errorf("%w: open /dev/ptm: %w", ErrUnavailable, err)
	}
	defer unix.Close(ptm) //nolint:errcheck // only used to allocate the pty
	var p ptmget
	// PTMGET fills a struct x/sys has no helper for. IoctlSetWinsize passes the pointer
	// through; the kernel writes all of p.
	if err := unix.IoctlSetWinsize(ptm, ptmGet, (*unix.Winsize)(unsafe.Pointer(&p))); err != nil {
		return nil, "", fmt.Errorf("PTMGET: %w", err)
	}
	// Callers open the secondary by path.
	_ = unix.Close(int(p.sfd)) //nolint:errcheck // not needed
	if err := unix.SetNonblock(int(p.cfd), true); err != nil {
		_ = unix.Close(int(p.cfd)) //nolint:errcheck // the setup error is the one to report
		return nil, "", err
	}
	return os.NewFile(uintptr(p.cfd), "ptm"), unix.ByteSliceToString(p.sn[:]), nil
}
