package serial

import (
	"reflect"
	"testing"
)

// The registry values are from a Mac with an FT231X, a CP2104, and an nRF52840 sniffer
// attached.
func TestRegistryPortInfo(t *testing.T) {
	tests := []struct {
		name string
		in   registryPort
		want PortInfo
		ok   bool
	}{
		{
			name: "ftdi",
			in: registryPort{
				Callout:   "/dev/cu.usbserial-DN00CTS9",
				Dialin:    "/dev/tty.usbserial-DN00CTS9",
				Driver:    "AppleUSBFTDI",
				Interface: map[string]any{"bInterfaceNumber": int64(0), "kUSBString": "FT231X USB UART"},
				Device: map[string]any{
					"idVendor":          int64(0x0403),
					"idProduct":         int64(0x6015),
					"USB Serial Number": "DN00CTS9",
					"USB Vendor Name":   "FTDI",
					"USB Product Name":  "FT231X USB UART",
					"locationID":        int64(0x20114400),
				},
			},
			want: PortInfo{
				Name:        "cu.usbserial-DN00CTS9",
				Path:        "/dev/cu.usbserial-DN00CTS9",
				Description: "FT231X USB UART",
				Driver:      "AppleUSBFTDI",
				Aliases:     []string{"/dev/tty.usbserial-DN00CTS9"},
				USB: &USBInfo{
					VendorID:     0x0403,
					ProductID:    0x6015,
					SerialNumber: "DN00CTS9",
					Manufacturer: "FTDI",
					Product:      "FT231X USB UART",
					Interface:    0,
					Location:     "0x20114400",
				},
			},
			ok: true,
		},
		{
			// CDC-ACM ports hang off the data interface, and this device has no manufacturer
			// string.
			name: "cdc acm",
			in: registryPort{
				Callout:   "/dev/cu.usbmodem20114203",
				Dialin:    "/dev/tty.usbmodem20114203",
				Driver:    "AppleUSBACMData",
				Interface: map[string]any{"bInterfaceNumber": int64(3)},
				Device: map[string]any{
					"idVendor":          int64(0x1915),
					"idProduct":         int64(0x522a),
					"USB Serial Number": "20CAF0D96F54E92F",
					"USB Product Name":  "nRF Sniffer for Bluetooth LE",
					"locationID":        int64(0x20114200),
				},
			},
			want: PortInfo{
				Name:        "cu.usbmodem20114203",
				Path:        "/dev/cu.usbmodem20114203",
				Description: "nRF Sniffer for Bluetooth LE",
				Driver:      "AppleUSBACMData",
				Aliases:     []string{"/dev/tty.usbmodem20114203"},
				USB: &USBInfo{
					VendorID:     0x1915,
					ProductID:    0x522a,
					SerialNumber: "20CAF0D96F54E92F",
					Product:      "nRF Sniffer for Bluetooth LE",
					Interface:    3,
					Location:     "0x20114200",
				},
			},
			ok: true,
		},
		{
			name: "no interface",
			in: registryPort{
				Callout: "/dev/cu.usbserial-1",
				Device:  map[string]any{"idVendor": int64(1), "idProduct": int64(2)},
			},
			want: PortInfo{
				Name: "cu.usbserial-1",
				Path: "/dev/cu.usbserial-1",
				USB:  &USBInfo{VendorID: 1, ProductID: 2, Interface: -1},
			},
			ok: true,
		},
		{
			name: "built in",
			in: registryPort{
				Callout: "/dev/cu.debug-console",
				Dialin:  "/dev/tty.debug-console",
				Driver:  "AppleSimpleUARTSync",
			},
			want: PortInfo{
				Name:    "cu.debug-console",
				Path:    "/dev/cu.debug-console",
				Driver:  "AppleSimpleUARTSync",
				Aliases: []string{"/dev/tty.debug-console"},
			},
			ok: true,
		},
		{
			name: "no callout",
			in:   registryPort{Dialin: "/dev/tty.x"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := registryPortInfo(tt.in)
			if ok != tt.ok || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v (usb %+v), %v; want %+v (usb %+v), %v", got, got.USB, ok, tt.want, tt.want.USB, tt.ok)
			}
		})
	}
}
