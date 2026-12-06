//go:build freebsd || openbsd

package serial

import (
	"errors"
	"math"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBSDSpeedRange(t *testing.T) {
	var tio unix.Termios
	if err := setSpeed(&tio, math.MaxInt32); err != nil {
		t.Fatalf("setSpeed(MaxInt32) = %v", err)
	}
	if tio.Ispeed != math.MaxInt32 || tio.Ospeed != math.MaxInt32 {
		t.Errorf("speeds = %d, %d; want %d", tio.Ispeed, tio.Ospeed, math.MaxInt32)
	}
	if math.MaxInt == math.MaxInt32 {
		return // no larger int to try
	}
	// MaxUint32+9601 would truncate to 9600 in a uint32.
	for _, r := range []int64{math.MaxInt32 + 1, math.MaxUint32 + 9601} {
		rate := int(r)
		before := tio
		if err := setSpeed(&tio, rate); !errors.Is(err, ErrUnsupported) {
			t.Errorf("setSpeed(%d) = %v, want ErrUnsupported", rate, err)
		}
		if tio != before {
			t.Errorf("setSpeed(%d) changed the termios", rate)
		}
	}
}
