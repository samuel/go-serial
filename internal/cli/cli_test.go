package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"samuelks.com/serial"
)

func TestModeFlags(t *testing.T) {
	var f ModeFlags
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	f.Register(fs)
	if err := fs.Parse([]string{"-baud", "9600", "-data", "7", "-parity", "E", "-stop", "2", "-flow", "rtscts"}); err != nil {
		t.Fatal(err)
	}
	m, err := f.Mode()
	if err != nil {
		t.Fatal(err)
	}
	want := serial.Mode{BaudRate: 9600, DataBits: 7, Parity: serial.EvenParity, StopBits: serial.TwoStopBits, FlowControl: serial.RTSCTS}
	if m != want {
		t.Errorf("Mode = %v, want %v", m, want)
	}

	for _, args := range [][]string{
		{"-parity", "x"}, {"-stop", "3"}, {"-flow", "x"}, {"-baud", "0"}, {"-stop", "1.5"},
	} {
		var f ModeFlags
		fs := flag.NewFlagSet("", flag.ContinueOnError)
		f.Register(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Mode(); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

func TestParseSelector(t *testing.T) {
	tests := []struct {
		in   string
		want Selector
	}{
		{"/dev/ttyUSB0", Selector{Path: "/dev/ttyUSB0"}},
		{"COM3", Selector{Path: "COM3"}},
		{"", Selector{Filter: Filter{USBOnly: true}}},
		{"0403:6001", Selector{Filter: Filter{USBOnly: true, VendorID: 0x0403, ProductID: 0x6001}}},
		{"10C4:EA60:0001:x", Selector{Filter: Filter{USBOnly: true, VendorID: 0x10c4, ProductID: 0xea60, Serial: "0001:x"}}},
		{"0403:60011", Selector{Path: "0403:60011"}},
	}
	for _, tt := range tests {
		if got := ParseSelector(tt.in); got != tt.want {
			t.Errorf("ParseSelector(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestFilter(t *testing.T) {
	ftdi := serial.PortInfo{Path: "a", USB: &serial.USBInfo{VendorID: 0x0403, ProductID: 0x6001, SerialNumber: "A1"}}
	uart := serial.PortInfo{Path: "b"}
	tests := []struct {
		f          Filter
		ftdi, uart bool
	}{
		{Filter{}, true, true},
		{Filter{USBOnly: true}, true, false},
		{Filter{VendorID: 0x0403}, true, false},
		{Filter{VendorID: 0x0403, ProductID: 0x6015}, false, false},
		{Filter{ProductID: 0x6001, Serial: "A1"}, true, false},
		{Filter{Serial: "A2"}, false, false},
	}
	for _, tt := range tests {
		if got := tt.f.Match(ftdi); got != tt.ftdi {
			t.Errorf("%+v.Match(ftdi) = %v", tt.f, got)
		}
		if got := tt.f.Match(uart); got != tt.uart {
			t.Errorf("%+v.Match(uart) = %v", tt.f, got)
		}
	}
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]uint16{"": 0, "0403": 0x0403, "0x10C4": 0x10c4, "1": 1} {
		if got, err := ParseID(in); err != nil || got != want {
			t.Errorf("ParseID(%q) = %#x, %v; want %#x", in, got, err, want)
		}
	}
	for _, in := range []string{"0", "10000", "xyz"} {
		if _, err := ParseID(in); err == nil {
			t.Errorf("ParseID(%q): no error", in)
		}
	}
}

func TestRetry(t *testing.T) {
	var reports []string
	n := 0
	v, err := Retry(t.Context(), time.Millisecond, func() (int, error) {
		n++
		switch {
		case n < 3:
			return 0, errors.New("a")
		case n < 5:
			return 0, errors.New("b")
		}
		return n, nil
	}, func(err error) { reports = append(reports, err.Error()) })
	if err != nil || v != 5 {
		t.Errorf("Retry = %d, %v", v, err)
	}
	if fmt.Sprint(reports) != "[a b]" {
		t.Errorf("reports = %v", reports)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Retry(ctx, time.Hour, func() (int, error) { return 0, io.EOF }, func(error) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Retry = %v", err)
	}
}

func TestLost(t *testing.T) {
	for err, want := range map[error]bool{
		nil:                            false,
		io.EOF:                         true,
		serial.ErrDisconnected:         true,
		os.ErrClosed:                   false,
		os.ErrDeadlineExceeded:         false,
		&serial.PortError{Err: io.EOF}: true,
	} {
		if got := Lost(err); got != want {
			t.Errorf("Lost(%v) = %v", err, got)
		}
	}
}
