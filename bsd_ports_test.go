package serial

import (
	"errors"
	"reflect"
	"testing"
)

func TestBSDPorts(t *testing.T) {
	dev := []string{
		"cuaU0", "cuaU0.init", "cuaU0.lock", "ttyU0", "ttyU0.init",
		"cuaU1.0", "cuaU1.1", "ttyU1.0",
		"cuau0", "ttyu0", "cua", "null", "ttyv0",
	}
	want := []PortInfo{
		{Name: "cuaU0", Path: "/dev/cuaU0", Aliases: []string{"/dev/ttyU0"}},
		{Name: "cuaU1.0", Path: "/dev/cuaU1.0", Aliases: []string{"/dev/ttyU1.0"}},
		{Name: "cuaU1.1", Path: "/dev/cuaU1.1"},
		{Name: "cuau0", Path: "/dev/cuau0", Aliases: []string{"/dev/ttyu0"}},
	}
	if got := bsdPorts(dev); !reflect.DeepEqual(got, want) {
		t.Errorf("bsdPorts = %+v, want %+v", got, want)
	}
}

func TestDescribeFreeBSD(t *testing.T) {
	sysctls := map[string]string{
		"dev.uart.0.%desc":       "16550 or compatible",
		"dev.uftdi.0.ttyname":    "U0",
		"dev.uftdi.0.%pnpinfo":   `vendor=0x0403 product=0x6015 devclass=0x00 devsubclass=0x00 devproto=0x00 sernum="DN00CTS9" release=0x1000 mode=host intclass=0xff intsubclass=0x00 intprotocol=0x00`,
		"dev.uftdi.0.%location":  "bus=0 hubaddr=1 port=1 devaddr=2 interface=0 ugen=ugen0.2",
		"dev.uftdi.0.%desc":      "FTDI FT231X USB UART, class 0/0, rev 2.00/10.00, addr 2",
		"dev.umodem.0.ttyname":   "U2", // no such port
		"dev.umodem.3.ttyname":   "U1",
		"dev.umodem.3.%pnpinfo":  `vendor=0x1915 product=0x522a devclass=0xef devsubclass=0x02 devproto=0x01 sernum="20CAF0D96F54E92F" release=0x0100 mode=host intclass=0x02 intsubclass=0x02 intprotocol=0x01`,
		"dev.umodem.3.%location": "bus=0 hubaddr=2 port=3 devaddr=4 interface=2 ugen=ugen0.4",
		"dev.umodem.3.%desc":     "Nordic Semiconductor nRF Sniffer for Bluetooth LE, class 239/2, rev 2.00/1.00, addr 4",
		"dev.uslcom.0.ttyname":   "U3",
		"dev.uslcom.0.%pnpinfo":  "garbage",
		"dev.uslcom.0.%location": "",
		"dev.uslcom.0.%desc":     "Silicon Labs CP2104",
		"dev.uplcom.0.ttyname":   "U9", // no such port
	}
	sysctl := func(name string) (string, error) {
		if v, ok := sysctls[name]; ok {
			return v, nil
		}
		return "", errors.New("no such sysctl")
	}
	ports := bsdPorts([]string{"cuaU0", "cuaU1.0", "cuaU1.1", "cuaU3", "cuaU7", "cuau0", "cuau1"})
	describeFreeBSD(ports, sysctl)
	want := []PortInfo{
		{
			Name: "cuaU0", Path: "/dev/cuaU0", Driver: "uftdi", Description: "FTDI FT231X USB UART",
			USB: &USBInfo{VendorID: 0x0403, ProductID: 0x6015, SerialNumber: "DN00CTS9", Interface: 0, Location: "ugen0.2"},
		},
		{
			Name: "cuaU1.0", Path: "/dev/cuaU1.0", Driver: "umodem", Description: "Nordic Semiconductor nRF Sniffer for Bluetooth LE",
			USB: &USBInfo{VendorID: 0x1915, ProductID: 0x522a, SerialNumber: "20CAF0D96F54E92F", Interface: 2, Location: "ugen0.4"},
		},
		{
			Name: "cuaU1.1", Path: "/dev/cuaU1.1", Driver: "umodem", Description: "Nordic Semiconductor nRF Sniffer for Bluetooth LE",
			USB: &USBInfo{VendorID: 0x1915, ProductID: 0x522a, SerialNumber: "20CAF0D96F54E92F", Interface: 2, Location: "ugen0.4"},
		},
		{Name: "cuaU3", Path: "/dev/cuaU3", Driver: "uslcom", Description: "Silicon Labs CP2104"},
		{Name: "cuaU7", Path: "/dev/cuaU7"},
		{Name: "cuau0", Path: "/dev/cuau0", Driver: "uart", Description: "16550 or compatible"},
		{Name: "cuau1", Path: "/dev/cuau1"},
	}
	if !reflect.DeepEqual(ports, want) {
		for i := range max(len(ports), len(want)) {
			if i >= len(ports) || i >= len(want) || !reflect.DeepEqual(ports[i], want[i]) {
				t.Errorf("port %d differs", i)
				if i < len(ports) {
					t.Errorf("  got  %+v usb=%+v", ports[i], ports[i].USB)
				}
				if i < len(want) {
					t.Errorf("  want %+v usb=%+v", want[i], want[i].USB)
				}
			}
		}
	}
}

func TestParseKeyValues(t *testing.T) {
	got := parseKeyValues(`  a=1 b="two words"  flag c="" d=x=y e="unterminated`)
	want := map[string]string{"a": "1", "b": "two words", "c": "", "d": "x=y", "e": "unterminated"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseKeyValues = %v, want %v", got, want)
	}
}
