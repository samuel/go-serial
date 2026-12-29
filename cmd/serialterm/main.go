// Command serialterm is a serial terminal.
//
//	serialterm [flags] [port]
//
// The port is a device path, a Windows port name such as COM3, or a USB vid:pid[:serial] such as
// 0403:6001:A12345. With no port, serialterm opens the only USB serial port. Type Ctrl-] then ?
// for the menu.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
)

const (
	breakDuration = 250 * time.Millisecond
	retryInterval = 500 * time.Millisecond
)

type config struct {
	sel    cli.Selector
	mode   serial.Mode
	dtr    *bool // nil leaves the driver's default
	rts    *bool
	echo   bool
	hex    bool
	imap   inMap
	omap   outMap
	escape byte
	rawTTY bool      // the terminal is in raw mode: Enter is CR, and output needs CRLF
	log    io.Writer // received data with timestamps; nil for none
}

var help = cli.Help{
	Name:    "serialterm",
	Summary: "serialterm is a terminal for a serial port.",
	Usage:   []string{"[flags] [port]"},
	Details: `port is a device path (/dev/ttyUSB0, COM3) or a USB vid:pid[:serial] such as 0403:6001; ` +
		`lsserial lists them. With no port, serialterm opens the only USB serial port. If the ` +
		`port goes away, serialterm waits and reopens it when it returns.

Type Ctrl-] then a command key: q quits, b sets the baud rate, d and r toggle DTR and RTS, ` +
		`k sends a break, s shows the port status, e and x toggle local echo and hex display, and ` +
		`h or ? lists them. Type Ctrl-] twice to send it. -escape picks another key.`,
	Examples: []cli.Example{
		{Command: "serialterm", Note: "open the only USB serial port at 115200 baud"},
		{Command: "serialterm -baud 9600 -omap crlf /dev/ttyUSB0", Note: "a device that wants CRLF line endings"},
		{Command: "serialterm -hex -log capture.txt 0403:6001", Note: "show a hex dump and keep a timestamped log"},
	},
	Groups: []cli.FlagGroup{
		{Title: "port", Flags: append(slices.Clone(cli.ModeFlagNames), cli.LineFlagNames...)},
		{Title: "terminal", Flags: []string{"echo", "hex", "imap", "omap", "escape", "log"}},
	},
}

func main() {
	cli.Main("serialterm", func() error { return runMain(os.Args[1:], os.Stdout) })
}

func runMain(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("serialterm", flag.ContinueOnError)
	var mf cli.ModeFlags
	mf.Register(fs)
	var lf cli.LineFlags
	lf.Register(fs)
	var cfg config
	fs.BoolVar(&cfg.echo, "echo", false, "show typed characters")
	fs.BoolVar(&cfg.hex, "hex", false, "show received data as a hex dump")
	imap := fs.String("imap", "lf", "received line `endings`: lf, cr (CR ends a line), or raw (no translation)")
	omap := fs.String("omap", "cr", "line `ending` that Enter sends: cr, lf, or crlf")
	escape := fs.String("escape", "]", "escape `key`: Ctrl and this character; empty for none")
	logPath := fs.String("log", "", "append received data to `file`, with a timestamp on each line")
	if err := help.Parse(fs, args, stdout); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return cli.UsageError("too many arguments")
	}
	var err error
	if cfg.mode, err = mf.Mode(); err != nil {
		return err
	}
	if cfg.imap, err = parseInMap(*imap); err != nil {
		return err
	}
	if cfg.omap, err = parseOutMap(*omap); err != nil {
		return err
	}
	if cfg.escape, err = parseEscape(*escape); err != nil {
		return err
	}
	cfg.sel = cli.ParseSelector(fs.Arg(0))
	cfg.dtr, cfg.rts = lf.DTR.Ptr(), lf.RTS.Ptr()
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
		if err != nil {
			return err
		}
		defer f.Close() //nolint:errcheck // nothing to do on a failed close at exit
		cfg.log = f
	}

	stdin := int(os.Stdin.Fd())
	if term.IsTerminal(stdin) {
		old, err := term.MakeRaw(stdin)
		if err != nil {
			return err
		}
		defer term.Restore(stdin, old) //nolint:errcheck // nothing to do if restoring fails
		cfg.rawTTY = true
	}
	return run(context.Background(), cfg, os.Stdin, os.Stdout)
}

// session is a running terminal.
type session struct {
	cfg  config
	keys keyHandler

	mu    sync.Mutex
	port  *serial.Port // nil while the device is gone
	mode  serial.Mode
	dtr   bool // the line's state, assumed on until set
	rts   bool
	lines bool // DTR and RTS have been set, so a reopen sets them
	echo  bool
	hex   bool
	out   *termWriter
	log   *stampWriter
	text  textFilter
	dump  hexDumper
	ended bool
}

// run opens the port and copies between it and in and out until the quit command, the end of in,
// or ctx ends.
func run(ctx context.Context, cfg config, in io.Reader, out io.Writer) error {
	s := &session{
		cfg:  cfg,
		mode: cfg.mode, dtr: cfg.dtr == nil || *cfg.dtr, rts: cfg.rts == nil || *cfg.rts,
		lines: cfg.dtr != nil || cfg.rts != nil,
		echo:  cfg.echo, hex: cfg.hex,
		out:  &termWriter{w: out, crlf: cfg.rawTTY},
		text: textFilter{mode: cfg.imap},
	}
	s.keys = keyHandler{esc: cfg.escape, enter: '\n', nl: cfg.omap.bytes()}
	if cfg.rawTTY {
		s.keys.enter = '\r'
	}
	if cfg.log != nil {
		s.log = &stampWriter{w: cfg.log, now: time.Now}
	}

	p, err := s.open(ctx)
	if err != nil {
		return err
	}
	s.port = p
	msg := fmt.Sprintf("connected to %s at %v", p.Name(), s.mode)
	if cfg.escape != 0 {
		msg += fmt.Sprintf("; %s ? for help", keyName(cfg.escape))
	}
	s.note(msg)

	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { s.readLoop(ctx) })
	err = s.inputLoop(ctx, in)
	cancel()
	s.mu.Lock()
	s.ended = true
	if s.port != nil {
		_ = s.port.Close() //nolint:errcheck // exiting; the read loop sees the close
	}
	s.mu.Unlock()
	wg.Wait()
	s.mu.Lock()
	if s.hex {
		s.showLocked(s.dump.flush(nil))
	}
	s.mu.Unlock()
	return err
}

// open opens the port with the session's current settings.
func (s *session) open(ctx context.Context) (*serial.Port, error) {
	s.mu.Lock()
	mode, dtr, rts := s.mode, s.dtr, s.rts
	opts := serial.Options{DTR: s.cfg.dtr, RTS: s.cfg.rts}
	if s.lines {
		opts.DTR, opts.RTS = &dtr, &rts
	}
	s.mu.Unlock()
	return s.cfg.sel.Open(ctx, mode, &opts)
}

func (s *session) readLoop(ctx context.Context) {
	buf := make([]byte, 4096)
	for {
		s.mu.Lock()
		p := s.port
		s.mu.Unlock()
		n, err := p.Read(buf)
		if n > 0 {
			s.mu.Lock()
			if s.hex {
				s.showLocked(s.dump.apply(nil, buf[:n]))
			} else {
				s.showLocked(s.text.apply(nil, buf[:n]))
			}
			s.mu.Unlock()
		}
		if err == nil {
			continue
		}
		if ctx.Err() != nil || !cli.Lost(err) {
			return
		}
		s.mu.Lock()
		if s.ended {
			s.mu.Unlock()
			return
		}
		_ = p.Close() //nolint:errcheck // the device is already gone
		s.port = nil
		s.mu.Unlock()
		s.note(fmt.Sprintf("%v; waiting for the port", err))
		p, err = cli.Retry(ctx, retryInterval, func() (*serial.Port, error) { return s.open(ctx) }, func(error) {})
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.ended {
			s.mu.Unlock()
			_ = p.Close() //nolint:errcheck // exiting
			return
		}
		s.port = p
		s.mu.Unlock()
		s.note("reconnected to " + p.Name())
	}
}

func (s *session) inputLoop(ctx context.Context, in io.Reader) error {
	buf := make([]byte, 1024)
	for ctx.Err() == nil {
		n, err := in.Read(buf)
		if slices.ContainsFunc(s.keys.feed(buf[:n]), s.handle) {
			return nil
		}
		if err == io.EOF {
			// Input from a pipe or file: send what's queued before exiting.
			if p := s.currentPort(); p != nil {
				dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_ = p.Drain(dctx) //nolint:errcheck // exiting either way
				cancel()
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *session) currentPort() *serial.Port {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

// handle carries out an event. It returns true to quit.
func (s *session) handle(ev event) bool {
	switch {
	case len(ev.send) > 0:
		if p := s.currentPort(); p != nil {
			if _, err := p.Write(ev.send); err != nil && !cli.Lost(err) {
				s.note(err.Error())
			}
		}
		s.mu.Lock()
		if s.echo {
			_ = s.out.writeText(ev.echo) //nolint:errcheck // nowhere to report it
		}
		s.mu.Unlock()
		return false
	case ev.show != "":
		s.mu.Lock()
		_ = s.out.writeText([]byte(ev.show)) //nolint:errcheck // nowhere to report it
		s.mu.Unlock()
		return false
	}
	switch ev.cmd {
	case cmdQuit:
		return true
	case cmdDTR, cmdRTS:
		s.toggleLine(ev.cmd == cmdDTR)
	case cmdBreak:
		if p := s.currentPort(); p != nil {
			if err := p.Break(breakDuration); err != nil {
				s.note(err.Error())
			} else {
				s.note("sent break")
			}
		}
	case cmdStatus:
		s.note(s.status())
	case cmdEcho:
		s.mu.Lock()
		s.echo = !s.echo
		on := s.echo
		s.mu.Unlock()
		s.note("local echo " + onOff(on))
	case cmdHex:
		s.mu.Lock()
		s.hex = !s.hex
		if s.hex {
			s.dump = hexDumper{}
		} else {
			s.showLocked(s.dump.flush(nil))
		}
		on := s.hex
		s.mu.Unlock()
		s.note("hex display " + onOff(on))
	case cmdHelp:
		s.note(strings.TrimSuffix(helpText(s.cfg.escape), "\n"))
	case cmdBaud:
		s.setBaud(ev.baud)
	}
	return false
}

func (s *session) toggleLine(dtr bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name, on := "RTS", !s.rts
	if dtr {
		name, on = "DTR", !s.dtr
	}
	if s.port != nil {
		set := s.port.SetRTS
		if dtr {
			set = s.port.SetDTR
		}
		if err := set(on); err != nil {
			s.noteLocked(err.Error())
			return
		}
	}
	if dtr {
		s.dtr = on
	} else {
		s.rts = on
	}
	s.lines = true
	s.noteLocked(name + " " + onOff(on))
}

func (s *session) setBaud(rate int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.mode
	m.BaudRate = rate
	if s.port != nil {
		if err := s.port.SetMode(m); err != nil {
			s.noteLocked(err.Error())
			return
		}
	} else if err := m.Validate(); err != nil {
		s.noteLocked(err.Error())
		return
	}
	s.mode = m
	s.noteLocked(fmt.Sprintf("mode %v", m))
}

func (s *session) status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	if s.port == nil {
		fmt.Fprintf(&b, "disconnected; %v", s.mode)
	} else {
		fmt.Fprintf(&b, "%s %v", s.port.Name(), s.mode)
	}
	fmt.Fprintf(&b, ", DTR %s, RTS %s", onOff(s.dtr), onOff(s.rts))
	if s.port != nil {
		if ms, err := s.port.ModemStatus(); err == nil {
			fmt.Fprintf(&b, ", CTS %s, DSR %s, RI %s, DCD %s", onOff(ms.CTS), onOff(ms.DSR), onOff(ms.RI), onOff(ms.DCD))
		}
	}
	return b.String()
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// showLocked shows received data and logs it.
func (s *session) showLocked(p []byte) {
	if s.cfg.imap == imapRaw && !s.hex {
		_ = s.out.writeRaw(p) //nolint:errcheck // nowhere to report it
	} else {
		_ = s.out.writeText(p) //nolint:errcheck // nowhere to report it
	}
	if s.log != nil {
		_, _ = s.log.Write(p) //nolint:errcheck // a full disk shouldn't stop the terminal
	}
}

// note shows a status message on a line of its own, on the terminal and in the log.
func (s *session) note(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteLocked(msg)
}

func (s *session) noteLocked(msg string) {
	text := "[" + msg + "]\n"
	if !s.out.atLineStart() {
		_ = s.out.writeText([]byte("\n" + text)) //nolint:errcheck // nowhere to report it
	} else {
		_ = s.out.writeText([]byte(text)) //nolint:errcheck // nowhere to report it
	}
	if s.log != nil {
		if !s.log.atLineStart() {
			text = "\n" + text
		}
		_, _ = s.log.Write([]byte(text)) //nolint:errcheck // a full disk shouldn't stop the terminal
	}
}
