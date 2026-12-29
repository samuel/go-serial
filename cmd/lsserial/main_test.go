package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"

	"samuelks.com/serial"
)

var testPorts = []serial.PortInfo{
	{Name: "ttyS0", Path: "/dev/ttyS0", Driver: "serial8250"},
	{
		Name: "ttyUSB0", Path: "/dev/ttyUSB0", Driver: "ftdi_sio", Description: "FT232R USB UART",
		Aliases: []string{"/dev/serial/by-id/usb-FTDI_FT232R_USB_UART_A12345-if00-port0"},
		USB: &serial.USBInfo{
			VendorID: 0x0403, ProductID: 0x6001, SerialNumber: "A12345", Manufacturer: "FTDI",
			Product: "FT232R USB UART", Interface: 0, Location: "1-1:1.0",
		},
	},
	{
		Name: "ttyACM0", Path: "/dev/ttyACM0", Driver: "cdc_acm",
		USB: &serial.USBInfo{VendorID: 0x2e8a, ProductID: 0x000a, Interface: -1},
	},
}

func list() ([]serial.PortInfo, error) { return testPorts, nil }

func TestOutput(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{nil, `PATH          DRIVER      ID         SERIAL  DESCRIPTION
/dev/ttyS0    serial8250
/dev/ttyUSB0  ftdi_sio    0403:6001  A12345  FT232R USB UART
/dev/ttyACM0  cdc_acm     2e8a:000a
`},
		{[]string{"-usb", "-v"}, `/dev/ttyUSB0
  Name:         ttyUSB0
  Description:  FT232R USB UART
  Driver:       ftdi_sio
  Alias:        /dev/serial/by-id/usb-FTDI_FT232R_USB_UART_A12345-if00-port0
  USB ID:       0403:6001
  Serial:       A12345
  Manufacturer: FTDI
  Product:      FT232R USB UART
  Interface:    0
  Location:     1-1:1.0

/dev/ttyACM0
  Name:         ttyACM0
  Driver:       cdc_acm
  USB ID:       2e8a:000a
`},
		{[]string{"-json", "-vid", "2E8A"}, `[
  {
    "name": "ttyACM0",
    "path": "/dev/ttyACM0",
    "driver": "cdc_acm",
    "usb": {
      "vid": "2e8a",
      "pid": "000a"
    }
  }
]
`},
		{[]string{"-json", "-serial", "nope"}, "[]\n"},
		{[]string{"-pid", "6001", "-serial", "A12345"}, `PATH          DRIVER    ID         SERIAL  DESCRIPTION
/dev/ttyUSB0  ftdi_sio  0403:6001  A12345  FT232R USB UART
`},
	}
	for _, tt := range tests {
		var b bytes.Buffer
		if err := run(tt.args, &b, list); err != nil {
			t.Errorf("%v: %v", tt.args, err)
			continue
		}
		if b.String() != tt.want {
			t.Errorf("%v:\n%s\nwant:\n%s", tt.args, b.String(), tt.want)
		}
	}
}

func TestHelp(t *testing.T) {
	var b bytes.Buffer
	if err := run([]string{"-h"}, &b, list); !errors.Is(err, flag.ErrHelp) || !strings.Contains(b.String(), "examples:") {
		t.Errorf("-h: %v\n%s", err, b.String())
	}
}

func TestBadArgs(t *testing.T) {
	for _, args := range [][]string{{"-vid", "xyz"}, {"-pid", "0"}, {"extra"}} {
		var b bytes.Buffer
		if err := run(args, &b, list); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
