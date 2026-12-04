//go:build !linux && !darwin && !freebsd && !openbsd && !windows

package serial

import (
	"errors"
	"testing"
)

func TestOpenUnsupported(t *testing.T) {
	if _, err := Open("/dev/null", Mode{BaudRate: 9600}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Open = %v, want ErrUnsupported", err)
	}
}
