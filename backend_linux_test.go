package serial

import (
	"errors"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestLinuxStructSizes(t *testing.T) {
	// Sizes of the C structs in linux/serial.h.
	wantSerial := uintptr(60)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		wantSerial = 72
	}
	tests := []struct {
		name      string
		got, want uintptr
	}{
		{"serial_rs485", unsafe.Sizeof(serialRS485{}), 32},
		{"serial_icounter_struct", unsafe.Sizeof(serialICounter{}), 80},
		{"serial_struct", unsafe.Sizeof(serialStruct{}), wantSerial},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("sizeof(%s) = %d, want %d", tt.name, tt.got, tt.want)
		}
	}
}

func TestLinuxArbitraryBaud(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	tests := []struct {
		rate int
		code uint32
	}{
		{250000, unix.BOTHER}, // DMX
		{31250, unix.BOTHER},  // MIDI
		{12345678, unix.BOTHER},
		{115200, unix.B115200},
		{1000000, unix.B1000000},
	}
	for _, tt := range tests {
		if err := p.SetMode(Mode{BaudRate: tt.rate}); err != nil {
			t.Fatalf("SetMode(%d) = %v", tt.rate, err)
		}
		tio := portTermios(t, p)
		if code := tio.Cflag & unix.CBAUD; code != tt.code {
			t.Errorf("rate %d: speed code %#o, want %#o", tt.rate, code, tt.code)
		}
		if tio.Ospeed != uint32(tt.rate) || tio.Ispeed != uint32(tt.rate) {
			t.Errorf("rate %d: c_ispeed, c_ospeed = %d, %d", tt.rate, tio.Ispeed, tio.Ospeed)
		}
		if got := p.Mode().BaudRate; got != tt.rate {
			t.Errorf("Mode().BaudRate = %d, want %d", got, tt.rate)
		}
	}
}

func TestRS485Conversion(t *testing.T) {
	c := RS485Config{
		Enabled:         true,
		RTSOnSend:       true,
		RXDuringTX:      true,
		TerminateBus:    true,
		DelayBeforeSend: 2 * time.Millisecond,
		DelayAfterSend:  1500 * time.Microsecond,
	}
	r := rs485ToKernel(c)
	want := serialRS485{
		Flags:              serRS485Enabled | serRS485RTSOnSend | serRS485RXDuringTX | serRS485TerminateBus,
		DelayRTSBeforeSend: 2,
		DelayRTSAfterSend:  2, // rounded up
	}
	if r != want {
		t.Fatalf("rs485ToKernel = %+v, want %+v", r, want)
	}
	back := rs485FromKernel(r)
	c.DelayAfterSend = 2 * time.Millisecond
	if back != c {
		t.Fatalf("rs485FromKernel = %+v, want %+v", back, c)
	}
}

func TestDurationToMs(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want uint32
	}{
		{0, 0},
		{time.Nanosecond, 1},
		{time.Millisecond, 1},
		{time.Millisecond + 1, 2},
		{time.Second, 1000},
		{2000 * time.Hour, 1<<32 - 1},
	}
	for _, tt := range tests {
		if got := durationToMs(tt.d); got != tt.want {
			t.Errorf("durationToMs(%v) = %d, want %d", tt.d, got, tt.want)
		}
	}
}

func TestLinuxPtyExtras(t *testing.T) {
	p, _ := openPair(t, Mode{BaudRate: 9600}, nil)
	// A pty has no RS-485 or serial_struct support.
	if err := p.SetRS485(RS485Config{Enabled: true}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("SetRS485 = %v, want ErrUnsupported", err)
	}
	if _, err := p.RS485(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("RS485 = %v, want ErrUnsupported", err)
	}
	if err := p.SetLowLatency(true); err != nil && !errors.Is(err, ErrUnsupported) {
		t.Errorf("SetLowLatency = %v, want nil or ErrUnsupported", err)
	}
}
