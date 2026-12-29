// Command lsserial lists serial ports.
//
//	lsserial [-v | -json] [-usb] [-vid 0403] [-pid 6001] [-serial A12345]
//
// The output's path, or vid:pid[:serial] from its ID and SERIAL columns, selects the port in
// serialterm and serialbridge.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
)

var help = cli.Help{
	Name:    "lsserial",
	Summary: "lsserial lists serial ports, with USB details where there are any.",
	Usage:   []string{"[flags]"},
	Details: `The table shows each port's path, driver, USB vendor:product ID, serial number and ` +
		`description. The path, or vid:pid[:serial] from the ID and SERIAL columns, selects the ` +
		`port in serialterm and serialbridge.`,
	Examples: []cli.Example{
		{Command: "lsserial -usb", Note: "only USB ports"},
		{Command: "lsserial -vid 0403 -v", Note: "every field of the FTDI ports"},
		{Command: "lsserial -json", Note: "all ports as JSON, for scripts"},
	},
	Groups: []cli.FlagGroup{
		{Title: "output", Flags: []string{"v", "json"}},
		{Title: "filters", Flags: []string{"usb", "vid", "pid", "serial"}},
	},
}

func main() {
	cli.Main("lsserial", func() error { return run(os.Args[1:], os.Stdout, serial.Ports) })
}

func run(args []string, w io.Writer, list func() ([]serial.PortInfo, error)) error {
	fs := flag.NewFlagSet("lsserial", flag.ContinueOnError)
	verbose := fs.Bool("v", false, "show every field")
	asJSON := fs.Bool("json", false, "print JSON")
	usbOnly := fs.Bool("usb", false, "only USB ports")
	vid := fs.String("vid", "", "only ports with this USB vendor `ID` (hex)")
	pid := fs.String("pid", "", "only ports with this USB product `ID` (hex)")
	sn := fs.String("serial", "", "only ports with this USB serial `number`")
	if err := help.Parse(fs, args, w); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.UsageError(fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
	}
	f := cli.Filter{USBOnly: *usbOnly, Serial: *sn}
	var err error
	if f.VendorID, err = cli.ParseID(*vid); err != nil {
		return err
	}
	if f.ProductID, err = cli.ParseID(*pid); err != nil {
		return err
	}

	all, err := list()
	if err != nil {
		return err
	}
	var ports []serial.PortInfo
	for _, p := range all {
		if f.Match(p) {
			ports = append(ports, p)
		}
	}
	switch {
	case *asJSON:
		return writeJSON(w, ports)
	case *verbose:
		return writeVerbose(w, ports)
	}
	return writeTable(w, ports)
}

func writeTable(w io.Writer, ports []serial.PortInfo) error {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PATH\tDRIVER\tID\tSERIAL\tDESCRIPTION") //nolint:errcheck // Flush reports errors
	for _, p := range ports {
		var id, sn string
		if p.USB != nil {
			id = fmt.Sprintf("%04x:%04x", p.USB.VendorID, p.USB.ProductID)
			sn = p.USB.SerialNumber
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", p.Path, p.Driver, id, sn, p.Description) //nolint:errcheck // Flush reports errors
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	// Empty trailing columns leave padding at the ends of lines.
	var out bytes.Buffer
	for line := range bytes.Lines(buf.Bytes()) {
		out.Write(bytes.TrimRight(line, " \n"))
		out.WriteByte('\n')
	}
	_, err := w.Write(out.Bytes())
	return err
}

func writeVerbose(w io.Writer, ports []serial.PortInfo) error {
	var b strings.Builder
	for i, p := range ports {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s\n", p.Path)
		field := func(name, v string) {
			if v != "" {
				fmt.Fprintf(&b, "  %-13s %s\n", name+":", v)
			}
		}
		field("Name", p.Name)
		field("Description", p.Description)
		field("Driver", p.Driver)
		for _, a := range p.Aliases {
			field("Alias", a)
		}
		if u := p.USB; u != nil {
			field("USB ID", fmt.Sprintf("%04x:%04x", u.VendorID, u.ProductID))
			field("Serial", u.SerialNumber)
			field("Manufacturer", u.Manufacturer)
			field("Product", u.Product)
			if u.Interface >= 0 {
				field("Interface", fmt.Sprint(u.Interface))
			}
			field("Location", u.Location)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

type jsonPort struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Description string   `json:"description,omitempty"`
	Driver      string   `json:"driver,omitempty"`
	Aliases     []string `json:"aliases,omitempty"`
	USB         *jsonUSB `json:"usb,omitempty"`
}

type jsonUSB struct {
	VendorID     string `json:"vid"`
	ProductID    string `json:"pid"`
	SerialNumber string `json:"serial,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Product      string `json:"product,omitempty"`
	Interface    *int   `json:"interface,omitempty"`
	Location     string `json:"location,omitempty"`
}

func writeJSON(w io.Writer, ports []serial.PortInfo) error {
	out := make([]jsonPort, 0, len(ports))
	for _, p := range ports {
		jp := jsonPort{Name: p.Name, Path: p.Path, Description: p.Description, Driver: p.Driver, Aliases: p.Aliases}
		if u := p.USB; u != nil {
			jp.USB = &jsonUSB{
				VendorID:     fmt.Sprintf("%04x", u.VendorID),
				ProductID:    fmt.Sprintf("%04x", u.ProductID),
				SerialNumber: u.SerialNumber,
				Manufacturer: u.Manufacturer,
				Product:      u.Product,
				Location:     u.Location,
			}
			if u.Interface >= 0 {
				jp.USB.Interface = &u.Interface
			}
		}
		out = append(out, jp)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
