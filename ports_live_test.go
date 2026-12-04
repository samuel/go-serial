//go:build darwin || freebsd || openbsd

package serial

import (
	"os"
	"testing"
)

// TestPortsLive checks that Ports runs on this machine and that every port it finds exists.
func TestPortsLive(t *testing.T) {
	ports, err := Ports()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ports {
		t.Logf("%+v usb=%+v", p, p.USB)
		if p.Path != "/dev/"+p.Name {
			t.Errorf("port %q has path %q", p.Name, p.Path)
		}
		for _, path := range append([]string{p.Path}, p.Aliases...) {
			if _, err := os.Stat(path); err != nil {
				t.Error(err)
			}
		}
	}
	if want := os.Getenv("SERIAL_TEST_PORT"); want != "" {
		found := false
		for _, p := range ports {
			found = found || p.Path == want
		}
		if !found {
			t.Errorf("SERIAL_TEST_PORT %s not listed", want)
		}
	}
}
