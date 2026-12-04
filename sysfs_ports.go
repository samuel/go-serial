package serial

import (
	"errors"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// sysfsPorts lists the ports in sysFS, a view of /sys, with aliases from devFS, a view of /dev
// (nil to skip aliases). Paths in both are relative to their root, without a leading slash.
func sysfsPorts(sysFS, devFS fs.FS) ([]PortInfo, error) {
	entries, err := fs.ReadDir(sysFS, "class/tty")
	if err != nil {
		return nil, err
	}
	aliases := devAliases(devFS)
	var ports []PortInfo
	for _, e := range entries {
		name := e.Name()
		ttyDir, err := resolveLink(sysFS, "class/tty/"+name)
		if err != nil {
			continue
		}
		// Virtual terminals, ptys, and the console have no device.
		devDir, err := resolveLink(sysFS, ttyDir+"/device")
		if err != nil {
			continue
		}
		// serial_core reports type 0 (PORT_UNKNOWN) for a legacy 8250 port with no UART.
		if t, err := readAttr(sysFS, ttyDir+"/type"); err == nil && t == "0" {
			continue
		}
		p := PortInfo{
			Name:    name,
			Path:    "/dev/" + name,
			Aliases: aliases["/dev/"+name],
		}
		p.Driver = sysfsDriver(sysFS, devDir)
		if usb := sysfsUSB(sysFS, devDir); usb != nil {
			p.USB = usb
			p.Description = usb.Product
		}
		ports = append(ports, p)
	}
	return ports, nil
}

// sysfsDriver returns the driver of a port's device. Since Linux 6.5, serial-core ports are
// devices on the serial-base bus, bound to its generic "port" driver, below a "ctrl" device;
// the hardware driver (such as serial8250 or 8250_pci's "serial") is on the device above them.
func sysfsDriver(sysFS fs.FS, devDir string) string {
	d := devDir
	for {
		sub, err := resolveLink(sysFS, d+"/subsystem")
		if err != nil || path.Base(sub) != "serial-base" {
			break
		}
		d = path.Dir(d)
	}
	drv, err := resolveLink(sysFS, d+"/driver")
	if err != nil {
		return ""
	}
	return path.Base(drv)
}

// sysfsUSB walks up from a port's device directory to its USB interface and device. It returns
// nil if the port isn't on USB. A USB serial converter's port sits below its interface
// (1-2:1.0/ttyUSB0); a CDC-ACM port's device is the interface itself.
func sysfsUSB(sysFS fs.FS, devDir string) *USBInfo {
	var ifaceDir, usbDir string
	for d := devDir; d != "." && d != "devices" && d != "/"; d = path.Dir(d) {
		if ifaceDir == "" && exists(sysFS, d+"/bInterfaceNumber") {
			ifaceDir = d
		}
		if exists(sysFS, d+"/idVendor") {
			usbDir = d
			break
		}
	}
	if usbDir == "" {
		return nil
	}
	u := &USBInfo{Interface: -1, Location: path.Base(usbDir)}
	if v, err := readHexAttr(sysFS, usbDir+"/idVendor"); err == nil {
		u.VendorID = v
	}
	if v, err := readHexAttr(sysFS, usbDir+"/idProduct"); err == nil {
		u.ProductID = v
	}
	u.SerialNumber, _ = readAttr(sysFS, usbDir+"/serial")
	u.Manufacturer, _ = readAttr(sysFS, usbDir+"/manufacturer")
	u.Product, _ = readAttr(sysFS, usbDir+"/product")
	if ifaceDir != "" {
		u.Location = path.Base(ifaceDir)
		if n, err := readHexAttr(sysFS, ifaceDir+"/bInterfaceNumber"); err == nil {
			u.Interface = int(n)
		}
	}
	return u
}

// devAliases maps each /dev path to the /dev/serial/by-id and by-path links that point at it.
func devAliases(devFS fs.FS) map[string][]string {
	aliases := map[string][]string{}
	if devFS == nil {
		return aliases
	}
	for _, dir := range []string{"serial/by-id", "serial/by-path"} {
		entries, err := fs.ReadDir(devFS, dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			target, err := resolveLink(devFS, dir+"/"+e.Name())
			if err != nil {
				continue
			}
			dev := "/dev/" + target
			aliases[dev] = append(aliases[dev], "/dev/"+dir+"/"+e.Name())
		}
	}
	return aliases
}

// resolveLink returns the path a symlink points to, relative to the root of fsys. A path that
// isn't a symlink resolves to itself.
func resolveLink(fsys fs.FS, name string) (string, error) {
	target, err := fs.ReadLink(fsys, name)
	if err != nil {
		if _, serr := fs.Stat(fsys, name); serr == nil {
			return name, nil
		}
		return "", err
	}
	if path.IsAbs(target) {
		return "", errors.New("absolute symlink: " + target)
	}
	return path.Join(path.Dir(name), target), nil
}

func exists(fsys fs.FS, name string) bool {
	_, err := fs.Stat(fsys, name)
	return err == nil
}

// readAttr reads a sysfs attribute, without its trailing newline.
func readAttr(fsys fs.FS, name string) (string, error) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}

func readHexAttr(fsys fs.FS, name string) (uint16, error) {
	s, err := readAttr(fsys, name)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseUint(s, 16, 16)
	return uint16(v), err
}
