// Command serialbridge shares a serial port over TCP.
//
//	serialbridge [flags] port
//
// The port is a device path, a Windows port name such as COM3, or a USB vid:pid[:serial] such as
// 0403:6001:A12345. One client is served at a time. With -protocol raw the connection carries
// the port's data unchanged; with -protocol rfc2217 it is a telnet connection with the RFC 2217
// COM-PORT-OPTION, so the client can set the baud rate, line settings, flow control, DTR, RTS
// and break, purge buffers, and see the modem lines (for example pyserial's rfc2217:// URLs).
//
// The port is opened when a client connects and closed when it leaves. If the device goes away
// during a session, the bridge keeps the client and reopens the port when the device returns.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
	replace  bool // a second client replaces the first instead of being rejected
	retry    time.Duration
	log      *slog.Logger
}

func main() {
	if err := runMain(); err != nil {
		fmt.Fprintln(os.Stderr, "serialbridge:", err)
		os.Exit(1)
	}
}

func runMain() error {
	fs := flag.NewFlagSet("serialbridge", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: serialbridge [flags] path | vid:pid[:serial]") //nolint:errcheck // usage text
		fs.PrintDefaults()
	}
	var mf cli.ModeFlags
	mf.Register(fs)
	addr := fs.String("listen", ":7000", "TCP `address` to listen on")
	proto := fs.String("protocol", "raw", "`protocol`: raw or rfc2217")
	second := fs.String("second", "reject", "what to do when a second client connects: reject or replace")
	dtr := fs.Bool("dtr", true, "assert DTR on open (default: the driver's setting, usually on)")
	rts := fs.Bool("rts", true, "assert RTS on open (default: the driver's setting, usually on)")
	retry := fs.Duration("retry", time.Second, "how often to try opening a missing port")
	verbose := fs.Bool("v", false, "log debug messages")
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("need one port")
	}
	cfg := config{retry: *retry}
	var err error
	if cfg.mode, err = mf.Mode(); err != nil {
		return err
	}
	switch *proto {
	case "raw":
	case "rfc2217":
		cfg.rfc2217 = true
	default:
		return fmt.Errorf("unknown -protocol %q", *proto)
	}
	switch *second {
	case "reject":
	case "replace":
		cfg.replace = true
	default:
		return fmt.Errorf("unknown -second %q", *second)
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "dtr":
			cfg.dtr = dtr
		case "rts":
			cfg.rts = rts
		}
	})
	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	sel := cli.ParseSelector(fs.Arg(0))
	cfg.log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})).With("port", fs.Arg(0))
	cfg.open = func(ctx context.Context, mode serial.Mode, opts *serial.Options) (device, error) {
		p, err := sel.Open(ctx, mode, opts)
		if err != nil {
			return nil, err
		}
		return p, nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	cfg.log.Info("listening", "addr", ln.Addr().String(), "protocol", *proto, "mode", cfg.mode)
	return serve(ctx, &cfg, ln)
}

// serve accepts clients on ln until ctx ends, then closes ln and waits for the session.
func serve(ctx context.Context, cfg *config, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() {
		_ = ln.Close() //nolint:errcheck // unblocks Accept
	})
	defer stop()
	var active *session
	defer func() {
		if active != nil {
			active.cancel()
			<-active.done
		}
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		if old := active; old != nil {
			select {
			case <-old.done:
			default:
				if !cfg.replace {
					cfg.log.Warn("rejected client: port in use", "client", conn.RemoteAddr().String())
					_ = conn.Close() //nolint:errcheck // rejecting it
					continue
				}
				cfg.log.Info("replacing client", "client", conn.RemoteAddr().String())
				old.cancel()
				<-old.done
			}
		}
		active = newSession(ctx, cfg, conn)
		go active.run()
	}
}
