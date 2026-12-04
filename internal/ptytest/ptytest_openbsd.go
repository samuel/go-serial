package ptytest

import (
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ptmget is OpenBSD's struct ptmget.
type ptmget struct {
	cfd int32 // master
	sfd int32 // slave
	cn  [16]byte
	sn  [16]byte // slave path
}

// ptmGet is PTMGET, _IOR('t', 1, struct ptmget).
const ptmGet = 0x40000000 | uint(unsafe.Sizeof(ptmget{}))<<16 | 't'<<8 | 1

// Open opens a pty, closed when the test ends, and returns its master and the path of its slave.
func Open(t testing.TB) (*os.File, string) {
	t.Helper()
	ptm, err := unix.Open("/dev/ptm", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer unix.Close(ptm) //nolint:errcheck // only used to allocate the pty
	var p ptmget
	// PTMGET fills a struct x/sys has no helper for. IoctlSetWinsize passes the pointer
	// through; the kernel writes all of p.
	if err := unix.IoctlSetWinsize(ptm, ptmGet, (*unix.Winsize)(unsafe.Pointer(&p))); err != nil {
		t.Fatalf("PTMGET: %v", err)
	}
	// The test opens the slave by path itself.
	_ = unix.Close(int(p.sfd)) //nolint:errcheck // not needed
	if err := unix.SetNonblock(int(p.cfd), true); err != nil {
		t.Fatal(err)
	}
	m := os.NewFile(uintptr(p.cfd), "ptm")
	t.Cleanup(func() { _ = m.Close() }) //nolint:errcheck // test cleanup
	return m, unix.ByteSliceToString(p.sn[:])
}

// IgnoredCflag are the c_cflag bits a pty doesn't keep.
const IgnoredCflag = 0

// HonorsExclusive reports whether a pty slave refuses a second open after TIOCEXCL.
const HonorsExclusive = true
