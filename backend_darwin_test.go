package serial

import (
	"errors"
	"testing"
)

func TestDarwinCustomRateOnPty(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 115200}, nil)
	// A pty has no IOSSIOSPEED, so a custom rate fails and the old settings stay.
	if err := p.SetMode(Mode{BaudRate: 460800, FlowControl: RTSCTS}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetMode(460800) = %v, want ErrUnsupported", err)
	}
	if got := p.Mode(); got != (Mode{BaudRate: 115200, DataBits: 8}) {
		t.Fatalf("Mode() = %v after failed SetMode", got)
	}
	tio := portTermios(t, p)
	if tio.Ospeed != 115200 || tio.Ispeed != 115200 {
		t.Fatalf("termios speed = %d/%d, want 115200 restored", tio.Ispeed, tio.Ospeed)
	}

	// The placeholder is what goes into the termios for a custom rate.
	var want = *tio
	if err := applyMode(&want, Mode{BaudRate: 460800}); err != nil {
		t.Fatal(err)
	}
	if want.Ospeed != placeholderSpeed {
		t.Fatalf("termios speed for 460800 = %d, want placeholder %d", want.Ospeed, placeholderSpeed)
	}
}
