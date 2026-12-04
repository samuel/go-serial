package serial

import (
	"fmt"
	"strconv"
	"strings"
)

// bsdPorts returns the callout devices among the names in /dev, such as cuaU0, cuaU0.1, and
// cuau0 on FreeBSD or cua00 and cuaU0 on OpenBSD, with the matching dial-in tty as an alias.
// FreeBSD's .init and .lock nodes are left out.
func bsdPorts(dev []string) []PortInfo {
	present := map[string]bool{}
	for _, n := range dev {
		present[n] = true
	}
	var ports []PortInfo
	for _, n := range dev {
		rest, ok := strings.CutPrefix(n, "cua")
		if !ok || rest == "" || strings.HasSuffix(n, ".init") || strings.HasSuffix(n, ".lock") {
			continue
		}
		p := PortInfo{Name: n, Path: "/dev/" + n}
		if present["tty"+rest] {
			p.Aliases = []string{"/dev/tty" + rest}
		}
		ports = append(ports, p)
	}
	return ports
}

// freebsdUCOMDrivers are the FreeBSD USB serial drivers, which create cuaU* devices.
var freebsdUCOMDrivers = []string{
	"u3g", "uark", "ubsa", "ubser", "uchcom", "ucycom", "ufoma", "uftdi", "ugensa", "uipaq",
	"umcs", "umct", "umodem", "umoscom", "uplcom", "uslcom", "uvisor", "uvscom",
}

// freebsdMaxUnit bounds the driver units probed. FreeBSD gives a new device the lowest free
// unit, so units stay small.
const freebsdMaxUnit = 64

// describeFreeBSD fills in the driver, description and USB information of FreeBSD ports from
// the device sysctls: cuaU<n> and cuaU<n>.<m> through a ucom driver's ttyname, and cuau<n>
// through uart.<n>.
func describeFreeBSD(ports []PortInfo, sysctl func(name string) (string, error)) {
	usbPorts := map[string][]*PortInfo{} // by ttyname, such as U0
	for i := range ports {
		p := &ports[i]
		if rest, ok := strings.CutPrefix(p.Name, "cuaU"); ok {
			unit, _, _ := strings.Cut(rest, ".")
			usbPorts["U"+unit] = append(usbPorts["U"+unit], p)
		} else if unit, ok := strings.CutPrefix(p.Name, "cuau"); ok {
			if desc, err := sysctl("dev.uart." + unit + ".%desc"); err == nil {
				p.Driver = "uart"
				p.Description = desc
			}
		}
	}
	for _, drv := range freebsdUCOMDrivers {
		for unit := range freebsdMaxUnit {
			if len(usbPorts) == 0 {
				return
			}
			node := fmt.Sprintf("dev.%s.%d.", drv, unit)
			tty, err := sysctl(node + "ttyname")
			if err != nil {
				continue
			}
			matched := usbPorts[tty]
			if len(matched) == 0 {
				continue
			}
			delete(usbPorts, tty)
			pnp, _ := sysctl(node + "%pnpinfo")
			loc, _ := sysctl(node + "%location")
			desc, _ := sysctl(node + "%desc")
			for _, p := range matched {
				p.Driver = drv
				p.Description = freebsdDesc(desc)
				p.USB = freebsdUSB(pnp, loc)
			}
		}
	}
}

// freebsdDesc trims the class, revision and address from a USB device's %desc, such as
// "FTDI FT231X USB UART, class 0/0, rev 2.00/10.00, addr 2", leaving the vendor and product.
func freebsdDesc(desc string) string {
	s, _, _ := strings.Cut(desc, ", class ")
	return s
}

// freebsdUSB builds USBInfo from a ucom device's %pnpinfo, such as
// `vendor=0x0403 product=0x6015 ... sernum="DN00CTS9" ...`, and %location, such as
// "bus=0 hubaddr=1 port=1 devaddr=2 interface=0 ugen=ugen0.2".
func freebsdUSB(pnpinfo, location string) *USBInfo {
	pnp, loc := parseKeyValues(pnpinfo), parseKeyValues(location)
	vid, err1 := strconv.ParseUint(pnp["vendor"], 0, 16)
	pid, err2 := strconv.ParseUint(pnp["product"], 0, 16)
	if err1 != nil || err2 != nil {
		return nil
	}
	u := &USBInfo{
		VendorID:     uint16(vid),
		ProductID:    uint16(pid),
		SerialNumber: pnp["sernum"],
		Interface:    -1,
		Location:     loc["ugen"],
	}
	if n, err := strconv.Atoi(loc["interface"]); err == nil {
		u.Interface = n
	}
	return u
}

// parseKeyValues parses space-separated key=value pairs, where a value may be double-quoted.
func parseKeyValues(s string) map[string]string {
	m := map[string]string{}
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		key, rest, ok := strings.Cut(s, "=")
		if !ok || strings.ContainsRune(key, ' ') {
			// A word without a value.
			_, s, _ = strings.Cut(s, " ")
			continue
		}
		var val string
		if v, ok := strings.CutPrefix(rest, `"`); ok {
			val, s, _ = strings.Cut(v, `"`)
		} else {
			val, s, _ = strings.Cut(rest, " ")
		}
		m[key] = val
	}
	return m
}
