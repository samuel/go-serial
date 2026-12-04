package serial

import (
	"io/fs"
	"os"
)

func listPorts() ([]PortInfo, error) {
	sys, err := os.OpenRoot("/sys")
	if err != nil {
		return nil, err
	}
	defer sys.Close() //nolint:errcheck // read-only
	var devFS fs.FS
	if dev, err := os.OpenRoot("/dev"); err == nil {
		defer dev.Close() //nolint:errcheck // read-only
		devFS = dev.FS()
	}
	return sysfsPorts(sys.FS(), devFS)
}
