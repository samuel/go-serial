package serial

import (
	"strconv"
	"strings"
)

// winDevice holds the Windows device properties a PortInfo is built from.
type winDevice struct {
	InstanceID   string // such as USB\VID_0403&PID_6015\DN00CTS9
	Parent       string // the parent's instance ID
	PortName     string // such as COM3
	FriendlyName string
	Service      string
	Location     string
	BusDesc      string // the product string the device reported
}

// windowsPortInfo builds a PortInfo, or reports false for a device that isn't a COM port, such
// as a parallel port in the Ports class. usbDevices holds the USB device nodes by upper-case
// instance ID.
func windowsPortInfo(port winDevice, usbDevices map[string]winDevice) (PortInfo, bool) {
	if !isCOMName(port.PortName) {
		return PortInfo{}, false
	}
	return PortInfo{
		Name:        port.PortName,
		Path:        port.PortName,
		Description: port.FriendlyName,
		Driver:      port.Service,
		USB:         windowsUSB(port, usbDevices),
	}, true
}

func isCOMName(name string) bool {
	n, ok := strings.CutPrefix(strings.ToUpper(name), "COM")
	if !ok || n == "" {
		return false
	}
	_, err := strconv.ParseUint(n, 10, 16)
	return err == nil
}

// windowsUSB returns the USB information for a port. Serial number, location and product come
// from the USB device node: the port itself, or its parent when the port is an interface of a
// composite device (MI_xx) or belongs to a vendor bus driver such as FTDIBUS.
func windowsUSB(port winDevice, usbDevices map[string]winDevice) *USBInfo {
	self, ok := parseInstanceID(port.InstanceID)
	if !ok {
		return nil
	}
	u := &USBInfo{VendorID: self.vid, ProductID: self.pid, Interface: self.iface}
	dev, devID := port, self
	if !self.device {
		if p, ok := usbDevices[strings.ToUpper(port.Parent)]; ok {
			if id, ok := parseInstanceID(p.InstanceID); ok && id.device {
				dev, devID = p, id
			}
		}
	}
	if devID.device {
		u.SerialNumber = devID.serial
		u.Location = dev.Location
		u.Product = dev.BusDesc
	}
	return u
}

// instanceID is what a device instance ID says about a USB device or interface.
type instanceID struct {
	vid, pid uint16
	iface    int // MI_xx, or -1
	// device is set for a USB device node (USB\VID_xxxx&PID_xxxx\...), as opposed to an
	// interface or a vendor bus driver's child.
	device bool
	// serial is the USB serial number. Windows uses the serial number as the last part of the
	// instance ID when the device has one; otherwise that part is generated and contains '&'.
	serial string
}

// parseInstanceID parses instance IDs such as USB\VID_0403&PID_6015\DN00CTS9,
// USB\VID_1915&PID_522A&MI_00\6&2B1F4C3&0&0000, and FTDIBUS\VID_0403+PID_6015+DN00CTS9A\0000.
// It reports false for one without a vendor and product ID.
func parseInstanceID(s string) (instanceID, bool) {
	parts := strings.Split(s, `\`)
	if len(parts) != 3 {
		return instanceID{}, false
	}
	id := instanceID{iface: -1}
	var haveVID, havePID bool
	for f := range strings.FieldsFuncSeq(strings.ToUpper(parts[1]), func(c rune) bool { return c == '&' || c == '+' }) {
		key, val, _ := strings.Cut(f, "_")
		n, err := strconv.ParseUint(val, 16, 16)
		if err != nil {
			continue
		}
		switch key {
		case "VID":
			id.vid, haveVID = uint16(n), true
		case "PID":
			id.pid, havePID = uint16(n), true
		case "MI":
			id.iface = int(n)
		}
	}
	if !haveVID || !havePID {
		return instanceID{}, false
	}
	id.device = strings.EqualFold(parts[0], "USB") && id.iface < 0
	if id.device && !strings.Contains(parts[2], "&") {
		id.serial = parts[2]
	}
	return id, true
}
