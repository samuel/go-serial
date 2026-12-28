//go:build linux || darwin || freebsd || openbsd

package ptytest

import (
	"errors"
	"os"
	"testing"

	"samuelks.com/serial/internal/pty"
)

// Open opens a pty, closed when the test ends, and returns its primary and the path of its
// secondary. It skips the test if the system has no pty device.
func Open(t testing.TB) (*os.File, string) {
	t.Helper()
	m, path, err := pty.Open()
	if errors.Is(err, pty.ErrUnavailable) {
		t.Skipf("no pty: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() }) //nolint:errcheck // test cleanup
	return m, path
}
