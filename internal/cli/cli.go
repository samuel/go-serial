// Package cli has the flag parsing and port selection shared by the commands.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"samuelks.com/serial"
)

// ModeFlags holds the line-setting flags.
type ModeFlags struct {
	Baud     int
	DataBits int
	Parity   string
	StopBits string
	Flow     string
}

// Register adds -baud, -data, -parity, -stop and -flow to fs.
func (f *ModeFlags) Register(fs *flag.FlagSet) {
	fs.IntVar(&f.Baud, "baud", 115200, "baud `rate`")
	fs.IntVar(&f.DataBits, "data", 8, "data `bits` (5-8)")
	fs.StringVar(&f.Parity, "parity", "none", "`parity`: none, odd, even, mark or space")
	fs.StringVar(&f.StopBits, "stop", "1", "stop `bits`: 1, 1.5 or 2")
	fs.StringVar(&f.Flow, "flow", "none", "flow `control`: none, rtscts, xonxoff or dsrdtr")
}

// Mode returns the mode the flags describe.
func (f *ModeFlags) Mode() (serial.Mode, error) {
	m := serial.Mode{BaudRate: f.Baud, DataBits: f.DataBits}
	var err error
	if m.Parity, err = ParseParity(f.Parity); err != nil {
		return m, err
	}
	if m.StopBits, err = ParseStopBits(f.StopBits); err != nil {
		return m, err
	}
	if m.FlowControl, err = ParseFlowControl(f.Flow); err != nil {
		return m, err
	}
	return m, m.Validate()
}

// ParseParity parses a parity name or its first letter.
func ParseParity(s string) (serial.Parity, error) {
	switch strings.ToLower(s) {
	case "none", "n":
		return serial.NoParity, nil
	case "odd", "o":
		return serial.OddParity, nil
	case "even", "e":
		return serial.EvenParity, nil
	case "mark", "m":
		return serial.MarkParity, nil
	case "space", "s":
		return serial.SpaceParity, nil
	}
	return 0, fmt.Errorf("unknown parity %q", s)
}

// ParseStopBits parses 1, 1.5 or 2.
func ParseStopBits(s string) (serial.StopBits, error) {
	switch s {
	case "1":
		return serial.OneStopBit, nil
	case "1.5":
		return serial.OnePointFiveStopBits, nil
	case "2":
		return serial.TwoStopBits, nil
	}
	return 0, fmt.Errorf("unknown stop bits %q", s)
}

// ParseFlowControl parses a flow control name.
func ParseFlowControl(s string) (serial.FlowControl, error) {
	switch strings.ToLower(s) {
	case "none", "":
		return serial.NoFlowControl, nil
	case "rtscts", "hw", "hardware":
		return serial.RTSCTS, nil
	case "xonxoff", "sw", "software":
		return serial.XONXOFF, nil
	case "dsrdtr":
		return serial.DSRDTR, nil
	}
	return 0, fmt.Errorf("unknown flow control %q", s)
}

// Filter matches ports by USB attributes. The zero value matches every port.
type Filter struct {
	USBOnly   bool
	VendorID  uint16 // 0 for any
	ProductID uint16 // 0 for any
	Serial    string // empty for any
}

// Match reports whether p passes the filter.
func (f Filter) Match(p serial.PortInfo) bool {
	if f == (Filter{}) {
		return true
	}
	if p.USB == nil {
		return false
	}
	return (f.VendorID == 0 || p.USB.VendorID == f.VendorID) &&
		(f.ProductID == 0 || p.USB.ProductID == f.ProductID) &&
		(f.Serial == "" || p.USB.SerialNumber == f.Serial)
}

// ParseID parses a hex USB vendor or product ID, such as 0403. An empty string is 0.
func ParseID(s string) (uint16, error) {
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, 16)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("bad USB ID %q", s)
	}
	return uint16(v), nil
}

// Selector picks a port by path or by USB vendor, product, and serial number.
type Selector struct {
	Path   string // set when selecting by path
	Filter Filter
}

var usbSpec = regexp.MustCompile(`^([0-9a-fA-F]{4}):([0-9a-fA-F]{4})(?::(.+))?$`)

// ParseSelector parses a port path or a vid:pid[:serial] USB spec, such as 0403:6001:A12345.
// An empty spec selects the only USB serial port.
func ParseSelector(s string) Selector {
	if s == "" {
		return Selector{Filter: Filter{USBOnly: true}}
	}
	m := usbSpec.FindStringSubmatch(s)
	if m == nil {
		return Selector{Path: s}
	}
	if _, err := os.Stat(s); err == nil {
		return Selector{Path: s} // a file that happens to look like a spec
	}
	vid, _ := strconv.ParseUint(m[1], 16, 16) //nolint:errcheck // the pattern allows only hex
	pid, _ := strconv.ParseUint(m[2], 16, 16) //nolint:errcheck // the pattern allows only hex
	return Selector{Filter: Filter{USBOnly: true, VendorID: uint16(vid), ProductID: uint16(pid), Serial: m[3]}}
}

// ErrNoPort is returned by Resolve when no port matches.
var ErrNoPort = errors.New("no matching port")

// Resolve returns the path of the selected port. It fails if a USB spec matches no port or more
// than one.
func (s Selector) Resolve() (string, error) {
	if s.Path != "" {
		return s.Path, nil
	}
	ports, err := serial.Ports()
	if err != nil {
		return "", err
	}
	var paths []string
	for _, p := range ports {
		if s.Filter.Match(p) {
			paths = append(paths, p.Path)
		}
	}
	switch len(paths) {
	case 0:
		return "", ErrNoPort
	case 1:
		return paths[0], nil
	}
	return "", fmt.Errorf("%d ports match: %s", len(paths), strings.Join(paths, ", "))
}

// Open resolves the selector and opens the port.
func (s Selector) Open(ctx context.Context, mode serial.Mode, opts *serial.Options) (*serial.Port, error) {
	path, err := s.Resolve()
	if err != nil {
		return nil, err
	}
	return opts.Open(ctx, path, mode)
}

// Retry calls open every interval until it succeeds or ctx ends. report is called with each
// error that differs from the previous one, so a persistent error is reported once.
func Retry[T any](ctx context.Context, interval time.Duration, open func() (T, error), report func(error)) (T, error) {
	var last string
	for {
		v, err := open()
		if err == nil {
			return v, nil
		}
		if msg := err.Error(); msg != last {
			last = msg
			report(err)
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return v, ctx.Err()
		case <-t.C:
		}
	}
}

// Lost reports whether a read or write error means the port is unusable for a reason other than
// this process closing it: an unplugged device (io.EOF, serial.ErrDisconnected) or an I/O error.
func Lost(err error) bool {
	return err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, os.ErrDeadlineExceeded)
}
