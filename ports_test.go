package serial

import (
	"errors"
	"slices"
	"testing"
)

func TestSortPorts(t *testing.T) {
	paths := []string{
		"/dev/ttyUSB10", "/dev/ttyS1", "/dev/ttyUSB2", "/dev/ttyACM0", "COM10", "COM9", "COM1",
		"/dev/cuaU0.10", "/dev/cuaU0.2", "/dev/ttyUSB02", "/dev/ttyUSB",
	}
	ports := make([]PortInfo, len(paths))
	for i, p := range paths {
		ports[i].Path = p
	}
	sortPorts(ports)
	var got []string
	for _, p := range ports {
		got = append(got, p.Path)
	}
	want := []string{
		"/dev/cuaU0.2", "/dev/cuaU0.10", "/dev/ttyACM0", "/dev/ttyS1", "/dev/ttyUSB",
		"/dev/ttyUSB2", "/dev/ttyUSB02", "/dev/ttyUSB10", "COM1", "COM9", "COM10",
	}
	if !slices.Equal(got, want) {
		t.Errorf("sorted = %q\nwant     %q", got, want)
	}
}

func TestNaturalCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"a", "", 1},
		{"ttyUSB2", "ttyUSB10", -1},
		{"ttyUSB10", "ttyUSB2", 1},
		{"ttyUSB2", "ttyUSB2", 0},
		{"ttyUSB2", "ttyUSB02", -1}, // equal values: the shorter run first, so the order is total
		{"a01b", "a1c", -1},
		{"a01b", "a1b", 1},
		{"x9y", "x10a", -1},
		{"a1b2", "a1b10", -1},
		{"COM3", "cua0", -1}, // bytes compare as they are
	}
	for _, tt := range tests {
		if got := naturalCompare(tt.a, tt.b); got != tt.want {
			t.Errorf("naturalCompare(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestPortErrorWithoutPort(t *testing.T) {
	err := error(&PortError{Op: "list ports", Err: ErrUnsupported})
	if got, want := err.Error(), "serial: list ports: not supported"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		t.Error("errors.Is(err, errors.ErrUnsupported) = false")
	}
}
