package serial

import (
	"cmp"
	"slices"
	"strings"
)

// PortInfo describes a serial port found by Ports.
type PortInfo struct {
	// Name is the port's short name, such as ttyUSB0, cu.usbserial-1410, or COM3.
	Name string
	// Path is what to pass to Open, such as /dev/ttyUSB0 or COM3.
	Path string
	// Description is a human-readable name: the USB product name, the device's friendly name
	// on Windows, or the device description on FreeBSD. It may be empty.
	Description string
	// Driver is the driver, such as cp210x or ftdi_sio on Linux, AppleUSBFTDI on macOS, usbser
	// on Windows, or uftdi on FreeBSD. It may be empty.
	Driver string
	// Aliases are other paths for the same port: Linux's /dev/serial/by-id and by-path links,
	// or the dial-in device (/dev/tty.*, /dev/tty*) on macOS and the BSDs.
	Aliases []string
	// USB is set for ports on a USB device.
	USB *USBInfo
}

// USBInfo describes the USB device and interface a port belongs to. Strings the device doesn't
// provide, or the platform doesn't report, are empty: Windows reports no manufacturer, and
// FreeBSD only the serial number.
type USBInfo struct {
	VendorID     uint16
	ProductID    uint16
	SerialNumber string
	Manufacturer string
	Product      string
	// Interface is the USB interface number, or -1 if unknown. For a CDC-ACM port it is the
	// control interface on Linux and Windows but the data interface on macOS.
	Interface int
	// Location identifies where the device is attached: the sysfs interface name (such as
	// 1-1.2:1.0) on Linux, the locationID (such as 0x01120000) on macOS, the location
	// information (such as Port_#0002.Hub_#0001) on Windows, and the ugen device (such as
	// ugen0.2) on FreeBSD.
	Location string
}

// Ports returns the serial ports on the system, sorted by path. On Linux, unused legacy 8250
// ports (ttyS* with no UART) are left out. On macOS and the BSDs the callout devices (cu.*,
// cua*) are listed. On OpenBSD only names, paths and aliases are known, and every cua node is
// listed whether or not its hardware is present.
func Ports() ([]PortInfo, error) {
	ports, err := listPorts()
	if err != nil {
		return nil, &PortError{Op: "list ports", Err: err}
	}
	sortPorts(ports)
	return ports, nil
}

func sortPorts(ports []PortInfo) {
	slices.SortFunc(ports, func(a, b PortInfo) int { return naturalCompare(a.Path, b.Path) })
}

// naturalCompare compares strings with runs of digits compared by value, so ttyUSB2 sorts
// before ttyUSB10. Strings that differ only in leading zeros order by the first differing run,
// shorter first.
func naturalCompare(a, b string) int {
	tie := 0
	for a != "" && b != "" {
		da, db := digitPrefix(a), digitPrefix(b)
		if da > 0 && db > 0 {
			na := strings.TrimLeft(a[:da], "0")
			nb := strings.TrimLeft(b[:db], "0")
			if c := cmp.Compare(len(na), len(nb)); c != 0 {
				return c
			}
			if c := strings.Compare(na, nb); c != 0 {
				return c
			}
			if tie == 0 {
				tie = cmp.Compare(da, db)
			}
			a, b = a[da:], b[db:]
			continue
		}
		if c := cmp.Compare(a[0], b[0]); c != 0 {
			return c
		}
		a, b = a[1:], b[1:]
	}
	if c := cmp.Compare(len(a), len(b)); c != 0 {
		return c
	}
	return tie
}

func digitPrefix(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}
