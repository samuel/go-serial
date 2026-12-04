package serial

import "samuelks.com/iokit"

func listPorts() ([]PortInfo, error) {
	clients, err := iokit.MatchingServices("IOSerialBSDClient", nil)
	if err != nil {
		return nil, err
	}
	ports := make([]PortInfo, 0, len(clients))
	for _, c := range clients {
		if p, ok := registryPortInfo(readRegistryPort(c)); ok {
			ports = append(ports, p)
		}
		c.Release()
	}
	return ports, nil
}

// readRegistryPort reads a serial client's device nodes, its driver, and the USB interface and
// device above it.
func readRegistryPort(client iokit.Object) registryPort {
	r := registryPort{
		Callout: client.StringProperty("IOCalloutDevice"),
		Dialin:  client.StringProperty("IODialinDevice"),
	}
	first := true
	for a := range client.Ancestors(iokit.PlaneService) {
		if first {
			// DriverKit drivers all have class IOUserSerial; IOUserClass names the driver.
			if r.Driver = a.StringProperty("IOUserClass"); r.Driver == "" {
				r.Driver = a.Class()
			}
			first = false
		}
		switch {
		case r.Interface == nil && a.ConformsTo("IOUSBHostInterface"):
			r.Interface = a.Properties()
		case a.ConformsTo("IOUSBHostDevice"):
			r.Device = a.Properties()
			return r
		}
	}
	return r
}
