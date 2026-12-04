package serial

import (
	"reflect"
	"testing"
)

func TestParseInstanceID(t *testing.T) {
	tests := []struct {
		in   string
		want instanceID
		ok   bool
	}{
		{`USB\VID_10C4&PID_EA60\017B99D5`, instanceID{vid: 0x10c4, pid: 0xea60, iface: -1, device: true, serial: "017B99D5"}, true},
		{`USB\VID_1915&PID_522A\20CAF0D96F54E92F`, instanceID{vid: 0x1915, pid: 0x522a, iface: -1, device: true, serial: "20CAF0D96F54E92F"}, true},
		{`USB\VID_1915&PID_522A&MI_02\6&2B1F4C3&0&0002`, instanceID{vid: 0x1915, pid: 0x522a, iface: 2}, true},
		{`usb\vid_1915&pid_522a&mi_0a\6&2b1f4c3&0&000a`, instanceID{vid: 0x1915, pid: 0x522a, iface: 10}, true},
		// No serial number: Windows generates the last part.
		{`USB\VID_1A86&PID_7523\5&1A2B3C4D&0&3`, instanceID{vid: 0x1a86, pid: 0x7523, iface: -1, device: true}, true},
		{`FTDIBUS\VID_0403+PID_6015+DN00CTS9A\0000`, instanceID{vid: 0x0403, pid: 0x6015, iface: -1}, true},
		{`ACPI\PNP0501\1`, instanceID{}, false},
		{`USB\VID_10C4\X`, instanceID{}, false},
		{`USB\VID_10C4&PID_EA60`, instanceID{}, false},
		{``, instanceID{}, false},
	}
	for _, tt := range tests {
		got, ok := parseInstanceID(tt.in)
		if ok != tt.ok || got != tt.want {
			t.Errorf("parseInstanceID(%q) = %+v, %v; want %+v, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestIsCOMName(t *testing.T) {
	for name, want := range map[string]bool{
		"COM1": true, "COM256": true, "com3": true,
		"COM": false, "LPT1": false, "COMX": false, "": false, "COM-1": false,
	} {
		if got := isCOMName(name); got != want {
			t.Errorf("isCOMName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestWindowsPortInfo(t *testing.T) {
	usbDevices := map[string]winDevice{
		`USB\VID_1915&PID_522A\20CAF0D96F54E92F`: {
			InstanceID: `USB\VID_1915&PID_522A\20CAF0D96F54E92F`,
			Location:   "Port_#0003.Hub_#0002",
			BusDesc:    "nRF Sniffer for Bluetooth LE",
		},
		`USB\VID_0403&PID_6015\DN00CTS9`: {
			InstanceID: `USB\VID_0403&PID_6015\DN00CTS9`,
			Location:   "Port_#0001.Hub_#0002",
			BusDesc:    "FT231X USB UART",
		},
	}
	tests := []struct {
		name string
		in   winDevice
		want PortInfo
		ok   bool
	}{
		{
			name: "composite interface",
			in: winDevice{
				InstanceID:   `USB\VID_1915&PID_522A&MI_00\6&2B1F4C3&0&0000`,
				Parent:       `USB\VID_1915&PID_522A\20CAF0D96F54E92F`,
				PortName:     "COM5",
				FriendlyName: "USB Serial Device (COM5)",
				Service:      "usbser",
				Location:     "0000.0014.0000.003.000.000.000.000.000",
				BusDesc:      "nRF Sniffer for Bluetooth LE",
			},
			want: PortInfo{
				Name:        "COM5",
				Path:        "COM5",
				Description: "USB Serial Device (COM5)",
				Driver:      "usbser",
				USB: &USBInfo{
					VendorID:     0x1915,
					ProductID:    0x522a,
					SerialNumber: "20CAF0D96F54E92F",
					Product:      "nRF Sniffer for Bluetooth LE",
					Interface:    0,
					Location:     "Port_#0003.Hub_#0002",
				},
			},
			ok: true,
		},
		{
			name: "ftdi bus",
			in: winDevice{
				InstanceID:   `FTDIBUS\VID_0403+PID_6015+DN00CTS9A\0000`,
				Parent:       `USB\VID_0403&PID_6015\DN00CTS9`,
				PortName:     "COM7",
				FriendlyName: "USB Serial Port (COM7)",
				Service:      "FTSER2K",
			},
			want: PortInfo{
				Name:        "COM7",
				Path:        "COM7",
				Description: "USB Serial Port (COM7)",
				Driver:      "FTSER2K",
				USB: &USBInfo{
					VendorID:     0x0403,
					ProductID:    0x6015,
					SerialNumber: "DN00CTS9",
					Product:      "FT231X USB UART",
					Interface:    -1,
					Location:     "Port_#0001.Hub_#0002",
				},
			},
			ok: true,
		},
		{
			name: "usb device",
			in: winDevice{
				InstanceID:   `USB\VID_10C4&PID_EA60\017B99D5`,
				Parent:       `USB\ROOT_HUB30\4&1234&0&0`,
				PortName:     "COM4",
				FriendlyName: "Silicon Labs CP210x USB to UART Bridge (COM4)",
				Service:      "silabser",
				Location:     "Port_#0002.Hub_#0001",
				BusDesc:      "CP2104 USB to UART Bridge Controller",
			},
			want: PortInfo{
				Name:        "COM4",
				Path:        "COM4",
				Description: "Silicon Labs CP210x USB to UART Bridge (COM4)",
				Driver:      "silabser",
				USB: &USBInfo{
					VendorID:     0x10c4,
					ProductID:    0xea60,
					SerialNumber: "017B99D5",
					Product:      "CP2104 USB to UART Bridge Controller",
					Interface:    -1,
					Location:     "Port_#0002.Hub_#0001",
				},
			},
			ok: true,
		},
		{
			// The parent isn't present, so only the interface's own IDs are known.
			name: "missing parent",
			in: winDevice{
				InstanceID: `USB\VID_1915&PID_522A&MI_02\6&2B1F4C3&0&0002`,
				Parent:     `USB\VID_1915&PID_522A\GONE`,
				PortName:   "COM6",
			},
			want: PortInfo{
				Name: "COM6",
				Path: "COM6",
				USB:  &USBInfo{VendorID: 0x1915, ProductID: 0x522a, Interface: 2},
			},
			ok: true,
		},
		{
			name: "motherboard",
			in: winDevice{
				InstanceID:   `ACPI\PNP0501\1`,
				PortName:     "COM1",
				FriendlyName: "Communications Port (COM1)",
				Service:      "Serial",
			},
			want: PortInfo{Name: "COM1", Path: "COM1", Description: "Communications Port (COM1)", Driver: "Serial"},
			ok:   true,
		},
		{
			name: "printer port",
			in:   winDevice{InstanceID: `ACPI\PNP0400\1`, PortName: "LPT1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := windowsPortInfo(tt.in, usbDevices)
			if ok != tt.ok || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v (usb %+v), %v; want %+v (usb %+v), %v", got, got.USB, ok, tt.want, tt.want.USB, tt.ok)
			}
		})
	}
}
