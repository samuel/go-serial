package serial

import (
	"fmt"
	"path"
)

// registryPort holds the macOS I/O Registry properties a PortInfo is built from.
type registryPort struct {
	Callout string // IOSerialBSDClient's IOCalloutDevice
	Dialin  string // IOSerialBSDClient's IODialinDevice
	Driver  string
	// Interface and Device are the properties of the IOUSBHostInterface and IOUSBHostDevice
	// above the port, or nil for a port not on USB.
	Interface map[string]any
	Device    map[string]any
}

// registryPortInfo builds a PortInfo, or reports false for a client without a callout device.
func registryPortInfo(r registryPort) (PortInfo, bool) {
	if r.Callout == "" {
		return PortInfo{}, false
	}
	p := PortInfo{Name: path.Base(r.Callout), Path: r.Callout, Driver: r.Driver}
	if r.Dialin != "" {
		p.Aliases = []string{r.Dialin}
	}
	if r.Device == nil {
		return p, true
	}
	u := &USBInfo{
		VendorID:     uint16(registryInt(r.Device, "idVendor")),
		ProductID:    uint16(registryInt(r.Device, "idProduct")),
		SerialNumber: registryString(r.Device, "USB Serial Number"),
		Manufacturer: registryString(r.Device, "USB Vendor Name"),
		Product:      registryString(r.Device, "USB Product Name"),
		Interface:    -1,
	}
	if n, ok := r.Interface["bInterfaceNumber"].(int64); ok {
		u.Interface = int(n)
	}
	if loc, ok := r.Device["locationID"].(int64); ok {
		u.Location = fmt.Sprintf("0x%08x", uint32(loc))
	}
	p.USB = u
	p.Description = u.Product
	return p, true
}

func registryInt(props map[string]any, key string) int64 {
	n, _ := props[key].(int64)
	return n
}

func registryString(props map[string]any, key string) string {
	s, _ := props[key].(string)
	return s
}
