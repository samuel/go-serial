package serial

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	// guidPortsClass is the Ports (COM & LPT) device setup class.
	guidPortsClass = windows.GUID{Data1: 0x4d36e978, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}
	// guidComPortInterface is GUID_DEVINTERFACE_COMPORT, which some drivers register without
	// using the Ports class.
	guidComPortInterface = windows.GUID{Data1: 0x86e0d1e0, Data2: 0x8089, Data3: 0x11d0, Data4: [8]byte{0x9c, 0xe4, 0x08, 0x00, 0x3e, 0x30, 0x1f, 0x73}}

	devpkeyParent = windows.DEVPROPKEY{
		FmtID: windows.DEVPROPGUID{Data1: 0x4340a6c5, Data2: 0x93fa, Data3: 0x4706, Data4: [8]byte{0x97, 0x2c, 0x7b, 0x64, 0x80, 0x08, 0xa5, 0xa7}},
		PID:   8,
	}
	devpkeyBusReportedDeviceDesc = windows.DEVPROPKEY{
		FmtID: windows.DEVPROPGUID{Data1: 0x540b947e, Data2: 0x8b40, Data3: 0x45bc, Data4: [8]byte{0xa8, 0xa2, 0x6a, 0x0b, 0x89, 0x4c, 0xbd, 0xa2}},
		PID:   4,
	}
)

func listPorts() ([]PortInfo, error) {
	var found []winDevice
	seen := map[string]bool{}
	collect := func(set windows.DevInfo, d *windows.DevInfoData) {
		dev := readWinDevice(set, d)
		key := strings.ToUpper(dev.InstanceID)
		if dev.InstanceID == "" || seen[key] {
			return
		}
		seen[key] = true
		dev.PortName = portName(set, d)
		found = append(found, dev)
	}
	if err := eachDevice(&guidPortsClass, "", windows.DIGCF_PRESENT, collect); err != nil {
		return nil, err
	}
	if err := eachDevice(&guidComPortInterface, "", windows.DIGCF_PRESENT|windows.DIGCF_DEVICEINTERFACE, collect); err != nil {
		return nil, err
	}

	usbDevices := map[string]winDevice{}
	err := eachDevice(nil, "USB", windows.DIGCF_ALLCLASSES|windows.DIGCF_PRESENT, func(set windows.DevInfo, d *windows.DevInfoData) {
		dev := readWinDevice(set, d)
		usbDevices[strings.ToUpper(dev.InstanceID)] = dev
	})
	if err != nil {
		return nil, err
	}

	var ports []PortInfo
	for _, dev := range found {
		if p, ok := windowsPortInfo(dev, usbDevices); ok {
			ports = append(ports, p)
		}
	}
	return ports, nil
}

// eachDevice calls fn for each device in the set SetupDiGetClassDevsEx returns.
func eachDevice(class *windows.GUID, enumerator string, flags windows.DIGCF, fn func(windows.DevInfo, *windows.DevInfoData)) error {
	set, err := windows.SetupDiGetClassDevsEx(class, enumerator, 0, flags, 0, "")
	if err != nil {
		return err
	}
	defer set.Close() //nolint:errcheck // read-only
	for i := 0; ; i++ {
		d, err := set.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return nil
		}
		if err != nil {
			return err
		}
		fn(set, d)
	}
}

// readWinDevice reads a device's properties. Missing ones are left empty.
func readWinDevice(set windows.DevInfo, d *windows.DevInfoData) winDevice {
	id, _ := set.DeviceInstanceID(d)
	return winDevice{
		InstanceID:   id,
		Parent:       deviceProperty(set, d, &devpkeyParent),
		FriendlyName: registryProperty(set, d, windows.SPDRP_FRIENDLYNAME),
		Service:      registryProperty(set, d, windows.SPDRP_SERVICE),
		Location:     registryProperty(set, d, windows.SPDRP_LOCATION_INFORMATION),
		BusDesc:      deviceProperty(set, d, &devpkeyBusReportedDeviceDesc),
	}
}

func registryProperty(set windows.DevInfo, d *windows.DevInfoData, prop windows.SPDRP) string {
	v, _ := set.DeviceRegistryProperty(d, prop)
	s, _ := v.(string)
	return s
}

func deviceProperty(set windows.DevInfo, d *windows.DevInfoData, key *windows.DEVPROPKEY) string {
	v, _ := windows.SetupDiGetDeviceProperty(set, d, key)
	s, _ := v.(string)
	return s
}

// portName reads the PortName value, such as COM3, from the device's hardware key.
func portName(set windows.DevInfo, d *windows.DevInfoData) string {
	h, err := set.OpenDevRegKey(d, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, windows.KEY_READ)
	if err != nil {
		return ""
	}
	k := registry.Key(h)
	defer k.Close() //nolint:errcheck // read-only
	s, _, _ := k.GetStringValue("PortName")
	return s
}
