package serial

import (
	"errors"
	"io/fs"
	"testing"
)

// TestSysfsLive checks that Ports runs on this machine and finds nothing it can't describe.
func TestSysfsLive(t *testing.T) {
	ports, err := Ports()
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no sysfs")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ports {
		t.Logf("%+v usb=%+v", p, p.USB)
		if p.Path != "/dev/"+p.Name {
			t.Errorf("port %q has path %q", p.Name, p.Path)
		}
	}
}
