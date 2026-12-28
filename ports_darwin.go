package serial

import (
	"errors"
	"fmt"

	"samuelks.com/iokit"
)

// registryAttempts bounds how often a registry walk is restarted because the registry changed.
const registryAttempts = 5

func listPorts() ([]PortInfo, error) {
	clients, err := retryRegistry(func() ([]iokit.Object, error) {
		return iokit.MatchingServices("IOSerialBSDClient", nil)
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, c := range clients {
			c.Release()
		}
	}()
	ports := make([]PortInfo, 0, len(clients))
	for _, c := range clients {
		r, err := retryRegistry(func() (registryPort, error) { return readRegistryPort(c) })
		if err != nil {
			return nil, fmt.Errorf("serial: read port %s: %w", c.StringProperty("IOCalloutDevice"), err)
		}
		if p, ok := registryPortInfo(r); ok {
			ports = append(ports, p)
		}
	}
	return ports, nil
}

// retryRegistry calls read again while it fails because the registry changed.
func retryRegistry[T any](read func() (T, error)) (T, error) {
	var v T
	var err error
	for range registryAttempts {
		if v, err = read(); !errors.Is(err, iokit.ErrIteratorInvalid) {
			break
		}
	}
	return v, err
}

// readRegistryPort reads a serial client's device nodes, its driver, and the USB interface and
// device above it.
func readRegistryPort(client iokit.Object) (registryPort, error) {
	r := registryPort{
		Callout: client.StringProperty("IOCalloutDevice"),
		Dialin:  client.StringProperty("IODialinDevice"),
	}
	first := true
	for a, err := range client.Ancestors(iokit.PlaneService) {
		if err != nil {
			return registryPort{}, err
		}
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
			return r, nil
		}
	}
	return r, nil
}
