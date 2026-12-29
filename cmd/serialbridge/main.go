// Command serialbridge shares a serial port over TCP.
//
//	serialbridge [flags] port
//	serialbridge [flags] -pty link
//
// The port is a device path, a Windows port name such as COM3, or a USB vid:pid[:serial] such as
// 0403:6001:A12345. With -protocol raw the connection carries the port's data unchanged; with
// -protocol rfc2217 it is a telnet connection with the RFC 2217 COM-PORT-OPTION, so the client
// can set the baud rate, line settings, flow control, DTR, RTS and break, purge buffers, and see
// the modem lines (for example pyserial's rfc2217:// URLs).
//
// The bridge listens for clients (-listen), or with -connect it connects to a server itself and
// reconnects when the connection ends. A second client is rejected or replaces the first
// (-second reject|replace); then the port is opened per client and closed when it leaves. With
// -second share any number of clients (up to -max) are served at once: what the port sends goes
// to all of them, and the port stays open while the bridge runs.
//
// With -pty, the device is a new pseudo-terminal instead of a port, and link is a symlink to it,
// so a local program that expects a serial port talks to the network instead. The mode flags set
// the pty's initial termios. Connecting it to a remote bridge gives the program the remote port:
//
//	serialbridge -listen :7000 /dev/ttyUSB0                 # on the machine with the port
//	serialbridge -connect host:7000 -pty /tmp/remoteserial  # where the program runs
//
// If the device goes away while it's in use, the bridge reopens it when it returns.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
)

type config struct {
	open     openFunc
	mode     serial.Mode
	dtr, rts *bool // nil leaves the driver's default
	rfc2217  bool
	second   secondPolicy
	max      int // most clients with secondShare; 0 is no limit
	retry    time.Duration
	log      *slog.Logger
}

var help = cli.Help{
	Name: "serialbridge",
	Summary: "serialbridge shares a serial port over TCP, or gives a local program a pty that " +
		"reaches a port on another machine.",
	Usage: []string{
		"[flags] port",
		"[flags] -pty link",
	},
	Details: `port is a device path (/dev/ttyUSB0, COM3) or a USB vid:pid[:serial] such as 0403:6001; ` +
		`lsserial lists them. With -pty, the bridge makes a pseudo-terminal instead and links it ` +
		`from link, so a program that opens link talks to the network.

The bridge listens for clients, or with -connect connects to a server and reconnects when the ` +
		`connection ends. With -protocol raw, the connection carries the port's data unchanged ` +
		`(nc, socat). With rfc2217, the client also sets the baud rate, line settings and modem ` +
		`lines (pyserial's rfc2217:// URLs). If the port goes away, the bridge reopens it when it ` +
		`returns.`,
	Examples: []cli.Example{
		{Command: "serialbridge /dev/ttyUSB0", Note: "serve the port on :7000; connect with: nc host 7000"},
		{Command: "serialbridge -protocol rfc2217 0403:6001", Note: "clients set the baud rate and lines themselves (pyserial: rfc2217://host:7000)"},
		{Command: "serialbridge -second share -max 4 /dev/ttyUSB0", Note: "up to 4 clients at once; all of them see what the port sends"},
		{Command: "serialbridge -connect host:7000 -pty /tmp/remoteserial", Note: "programs that open /tmp/remoteserial use the port served on host"},
	},
	Groups: []cli.FlagGroup{
		{Title: "network", Flags: []string{"listen", "connect", "protocol", "retry"}},
		{Title: "clients", Flags: []string{"second", "max"}},
		{Title: "port (with -pty, the pty's initial settings)", Flags: append(append([]string{"pty"}, cli.ModeFlagNames...), cli.LineFlagNames...)},
		{Title: "other", Flags: []string{"v"}},
	},
}

func main() {
	cli.Main("serialbridge", func() error { return runMain(os.Args[1:], os.Stdout, os.Stderr) })
}

func runMain(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("serialbridge", flag.ContinueOnError)
	var mf cli.ModeFlags
	mf.Register(fs)
	var lf cli.LineFlags
	lf.Register(fs)
	addr := fs.String("listen", ":7000", "TCP `address` to listen on")
	connect := fs.String("connect", "", "connect to the server at `address` instead of listening; reconnect when the connection ends")
	ptyLink := fs.String("pty", "", "use a new pty linked from `path` instead of a port (raw protocol only)")
	proto := fs.String("protocol", "raw", "`protocol`: raw or rfc2217")
	second := fs.String("second", "reject", "client `policy`: reject (refuse a second client), replace (drop the first), or share (serve all of them; raw protocol only)")
	maxClients := fs.Int("max", 0, "with -second share, allow at most `n` clients at once (default: no limit)")
	retry := fs.Duration("retry", time.Second, "how often to retry opening the port or connecting to the server")
	verbose := fs.Bool("v", false, "log debug messages")
	if len(args) == 0 {
		help.Print(stderr, fs)
		return cli.ErrUsageShown
	}
	if err := help.Parse(fs, args, stdout); err != nil {
		return err
	}
	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	cfg := config{retry: *retry, max: *maxClients, dtr: lf.DTR.Ptr(), rts: lf.RTS.Ptr()}
	var err error
	if cfg.mode, err = mf.Mode(); err != nil {
		return err
	}
	switch *proto {
	case "raw":
	case "rfc2217":
		cfg.rfc2217 = true
	default:
		return cli.UsageError(fmt.Sprintf("unknown -protocol %q", *proto))
	}
	switch *second {
	case "reject":
	case "replace":
		cfg.second = secondReplace
	case "share":
		cfg.second = secondShare
	default:
		return cli.UsageError(fmt.Sprintf("unknown -second %q", *second))
	}
	switch {
	case *ptyLink != "" && fs.NArg() != 0:
		return cli.UsageError("-pty takes no port")
	case *ptyLink == "" && fs.NArg() != 1:
		return cli.UsageError("need one port, or -pty link")
	case *ptyLink != "" && !ptySupported:
		return errors.New("-pty needs a Unix system")
	case *ptyLink != "" && lf.Given():
		return cli.UsageError("-dtr and -rts don't apply to -pty")
	case cfg.rfc2217 && (*ptyLink != "" || cfg.second == secondShare):
		return cli.UsageError("-pty and -second share need -protocol raw")
	case *connect != "" && (set["listen"] || set["second"] || set["max"]):
		return cli.UsageError("-listen, -second and -max don't apply to -connect")
	case set["max"] && cfg.second != secondShare:
		return cli.UsageError("-max needs -second share")
	case cfg.max < 0:
		return cli.UsageError("-max must not be negative")
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The hub keeps one device open for every connection; otherwise each session opens the
	// port itself.
	var h *hub
	switch {
	case *ptyLink != "":
		cfg.log = logger.With("pty", *ptyLink)
		if err := checkLink(*ptyLink); err != nil {
			return err
		}
		mode := cfg.mode
		open := func(ctx context.Context) (stream, error) { return openPTY(ctx, *ptyLink, mode) }
		// Open it now, so a pty or link that can't be made is reported at once.
		dev, err := open(ctx)
		if err != nil {
			return err
		}
		h = newHub(&cfg, open, dev)
	default:
		cfg.log = logger.With("port", fs.Arg(0))
		sel := cli.ParseSelector(fs.Arg(0))
		cfg.open = func(ctx context.Context, mode serial.Mode, opts *serial.Options) (device, error) {
			p, err := sel.Open(ctx, mode, opts)
			if err != nil {
				return nil, err
			}
			return p, nil
		}
		if cfg.second == secondShare {
			h = newHub(&cfg, func(ctx context.Context) (stream, error) {
				return cfg.open(ctx, cfg.mode, &serial.Options{DTR: cfg.dtr, RTS: cfg.rts})
			}, nil)
		}
	}
	start := sessionStarter(&cfg)
	if h != nil {
		start = h.attach
		hctx, cancel := context.WithCancel(ctx)
		go h.run(hctx)
		defer func() {
			cancel()
			<-h.done
		}()
	}

	if *connect != "" {
		cfg.log.Info("connecting", "server", *connect, "protocol", *proto, "mode", cfg.mode)
		var d net.Dialer
		return dialLoop(ctx, &cfg, func(ctx context.Context) (net.Conn, error) {
			return d.DialContext(ctx, "tcp", *connect)
		}, start)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	cfg.log.Info("listening", "addr", ln.Addr().String(), "protocol", *proto, "mode", cfg.mode)
	return serve(ctx, &cfg, ln, start)
}
