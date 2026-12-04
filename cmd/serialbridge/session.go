package main

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
)

// device is the part of *serial.Port the bridge uses.
type device interface {
	io.ReadWriteCloser
	Name() string
	SetMode(m serial.Mode) error
	SetDTR(on bool) error
	SetRTS(on bool) error
	SetBreak(on bool) error
	Break(d time.Duration) error
	ModemStatus() (serial.ModemStatus, error)
	WaitModemChange(ctx context.Context) (serial.ModemStatus, error)
	ResetInput() error
	ResetOutput() error
}

// openFunc opens the device.
type openFunc func(ctx context.Context, mode serial.Mode, opts *serial.Options) (device, error)

const telnetBreak = 250 * time.Millisecond

// session bridges one client to the device. The device is opened when the session starts and
// reopened if it goes away, with the settings the client chose.
type session struct {
	cfg    *config
	conn   net.Conn
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	telnet telnetParser
	neg    negotiator

	wmu sync.Mutex // serializes writes to conn

	mu        sync.Mutex
	dev       device        // nil while the device is gone
	opened    chan struct{} // closed when dev is set
	mode      serial.Mode
	dtr, rts  bool
	lines     bool // the client set DTR or RTS, so a reopen sets them
	brk       bool
	modemMask byte
	modem     byte          // the last modem state bits sent
	suspended chan struct{} // non-nil while the client has suspended output; closed on resume
}

func newSession(ctx context.Context, cfg *config, conn net.Conn) *session {
	s := &session{
		cfg:       cfg,
		conn:      conn,
		log:       cfg.log.With("client", conn.RemoteAddr().String()),
		done:      make(chan struct{}),
		mode:      cfg.mode,
		dtr:       cfg.dtr == nil || *cfg.dtr,
		rts:       cfg.rts == nil || *cfg.rts,
		modemMask: 0xff,
		opened:    make(chan struct{}),
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.neg.supportUs = func(opt byte) bool { return opt == optBinary || opt == optSGA || opt == optComPort }
	s.neg.supportHim = s.neg.supportUs
	return s
}

func (s *session) run() {
	defer close(s.done)
	defer s.cancel()
	stop := context.AfterFunc(s.ctx, func() {
		_ = s.conn.Close() //nolint:errcheck // unblocks the read loop
	})
	defer stop()

	s.log.Info("client connected")
	if s.cfg.rfc2217 {
		var b []byte
		b = append(b, s.neg.request(tnWILL, optBinary)...)
		b = append(b, s.neg.request(tnDO, optBinary)...)
		b = append(b, s.neg.request(tnWILL, optSGA)...)
		b = append(b, s.neg.request(tnDO, optSGA)...)
		b = append(b, s.neg.request(tnDO, optComPort)...)
		s.send(b)
	}
	var wg sync.WaitGroup
	wg.Go(s.deviceLoop)
	err := s.netLoop()
	s.cancel()
	s.mu.Lock()
	if s.dev != nil {
		_ = s.dev.Close() //nolint:errcheck // the session is over; the device loop sees the close
	}
	s.mu.Unlock()
	wg.Wait()
	_ = s.conn.Close() //nolint:errcheck // already closed if the session was canceled
	s.log.Info("client disconnected", "err", err)
}

// netLoop reads from the client until the connection ends.
func (s *session) netLoop() error {
	buf := make([]byte, 4096)
	for {
		n, err := s.conn.Read(buf)
		if n > 0 {
			if s.cfg.rfc2217 {
				s.telnet.feed(buf[:n], s)
			} else {
				s.writeDevice(buf[:n])
			}
		}
		if err == io.EOF || s.ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// deviceLoop opens the device and copies from it to the client, reopening it when it goes away.
func (s *session) deviceLoop() {
	for {
		dev, err := cli.Retry(s.ctx, s.cfg.retry, s.open, func(err error) {
			s.log.Warn("can't open port", "err", err)
		})
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.ctx.Err() != nil {
			s.mu.Unlock()
			_ = dev.Close() //nolint:errcheck // the session is over
			return
		}
		s.dev = dev
		close(s.opened)
		s.mu.Unlock()
		s.log.Info("port open", "path", dev.Name(), "mode", s.currentMode())

		mctx, mcancel := context.WithCancel(s.ctx)
		var wg sync.WaitGroup
		if s.cfg.rfc2217 {
			wg.Go(func() { s.watchModem(mctx, dev) })
		}
		err = s.pump(dev)
		mcancel()
		wg.Wait()
		s.mu.Lock()
		s.dev = nil
		s.opened = make(chan struct{})
		s.mu.Unlock()
		_ = dev.Close() //nolint:errcheck // already closed or gone
		if s.ctx.Err() != nil || !cli.Lost(err) {
			return
		}
		s.log.Warn("port lost", "err", err)
	}
}

func (s *session) open() (device, error) {
	s.mu.Lock()
	mode, dtr, rts := s.mode, s.dtr, s.rts
	opts := serial.Options{DTR: s.cfg.dtr, RTS: s.cfg.rts}
	if s.lines {
		opts.DTR, opts.RTS = &dtr, &rts
	}
	s.mu.Unlock()
	return s.cfg.open(s.ctx, mode, &opts)
}

func (s *session) currentMode() serial.Mode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

// pump copies from the device to the client until the device fails. It returns nil if the
// client connection fails.
func (s *session) pump(dev device) error {
	buf := make([]byte, 4096)
	for {
		n, err := dev.Read(buf)
		if n > 0 {
			if !s.waitResumed() {
				return nil
			}
			p := buf[:n]
			if s.cfg.rfc2217 {
				p = escapeIAC(make([]byte, 0, n+8), p)
			}
			if !s.send(p) {
				return nil
			}
		}
		if err != nil {
			return err
		}
	}
}

// waitResumed waits while the client has suspended output. It returns false if the session ends.
func (s *session) waitResumed() bool {
	s.mu.Lock()
	ch := s.suspended
	s.mu.Unlock()
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// send writes to the client. On failure it ends the session and returns false.
func (s *session) send(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if _, err := s.conn.Write(p); err != nil {
		s.cancel()
		return false
	}
	return true
}

func (s *session) device() device {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dev
}

// writeDevice writes client data to the device, waiting while the device is gone; the client's
// further data then waits in the connection's buffers. A write error is left for the device
// loop's read to find.
func (s *session) writeDevice(p []byte) {
	for {
		s.mu.Lock()
		dev, opened := s.dev, s.opened
		s.mu.Unlock()
		if dev != nil {
			_, _ = dev.Write(p) //nolint:errcheck // see above
			return
		}
		select {
		case <-opened:
		case <-s.ctx.Done():
			return
		}
	}
}

// watchModem sends NOTIFY-MODEMSTATE when the modem lines change.
func (s *session) watchModem(ctx context.Context, dev device) {
	st, err := dev.ModemStatus()
	if err != nil {
		s.log.Debug("no modem status", "err", err)
		return
	}
	// Report the state on open, without change bits.
	s.mu.Lock()
	s.modem = modemBits(st)
	v := s.modem & s.modemMask
	s.mu.Unlock()
	s.send(comPortReply(cpNotifyModemState, []byte{v}))
	for {
		st, err := dev.WaitModemChange(ctx)
		if err != nil {
			return
		}
		s.notifyModem(modemBits(st))
	}
}

func (s *session) notifyModem(cur byte) {
	s.mu.Lock()
	delta := modemDelta(s.modem, cur)
	s.modem = cur
	mask := s.modemMask
	s.mu.Unlock()
	if delta&mask == 0 {
		return
	}
	s.send(comPortReply(cpNotifyModemState, []byte{(cur | delta) & mask}))
}

// telnetHandler methods, called from netLoop.

func (s *session) data(p []byte) { s.writeDevice(p) }

func (s *session) negotiate(cmd, opt byte) {
	s.log.Debug("telnet option", "cmd", cmd, "opt", opt)
	s.send(s.neg.receive(cmd, opt))
}

func (s *session) command(cmd byte) {
	if cmd != tnBRK {
		return
	}
	if dev := s.device(); dev != nil {
		if err := dev.Break(telnetBreak); err != nil {
			s.log.Warn("break failed", "err", err)
		}
	}
}

func (s *session) subnegotiation(p []byte) {
	if len(p) < 2 || p[0] != optComPort {
		return
	}
	cmd, v := p[1], p[2:]
	var arg byte
	if len(v) > 0 {
		arg = v[0]
	}
	s.log.Debug("com port command", "cmd", cmd, "value", v)
	var reply []byte
	switch cmd {
	case cpSignature:
		if len(v) > 0 {
			s.log.Info("client signature", "signature", string(v))
			return
		}
		reply = []byte("samuelks.com/serial serialbridge")
	case cpSetBaudRate:
		if len(v) != 4 {
			return
		}
		if rate := binary.BigEndian.Uint32(v); rate != 0 {
			s.setMode(func(m *serial.Mode) { m.BaudRate = int(rate) })
		}
		reply = be32(uint32(s.currentMode().BaudRate))
	case cpSetDataSize:
		if arg != 0 {
			s.setMode(func(m *serial.Mode) { m.DataBits = int(arg) })
		}
		reply = []byte{byte(s.currentMode().DataBits)}
	case cpSetParity:
		if p, ok := parityFromCode(arg); ok {
			s.setMode(func(m *serial.Mode) { m.Parity = p })
		}
		reply = []byte{parityCode(s.currentMode().Parity)}
	case cpSetStopSize:
		if sb, ok := stopFromCode(arg); ok {
			s.setMode(func(m *serial.Mode) { m.StopBits = sb })
		}
		reply = []byte{stopCode(s.currentMode().StopBits)}
	case cpSetControl:
		reply = []byte{s.control(arg)}
	case cpNotifyLineState:
		reply = []byte{lineStateIdle}
	case cpNotifyModemState:
		s.mu.Lock()
		reply = []byte{s.modem & s.modemMask}
		s.mu.Unlock()
	case cpFlowSuspend, cpFlowResume:
		s.setSuspended(cmd == cpFlowSuspend)
		return
	case cpSetLineMask:
		reply = []byte{arg}
	case cpSetModemMask:
		s.mu.Lock()
		s.modemMask = arg
		s.mu.Unlock()
		reply = []byte{arg}
	case cpPurgeData:
		s.purge(arg)
		reply = []byte{arg}
	default:
		return
	}
	s.send(comPortReply(cmd, reply))
}

// setMode changes the mode with f. The mode stays as it was if the change is invalid or the
// device rejects it.
func (s *session) setMode(f func(m *serial.Mode)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.mode
	f(&m)
	if m == s.mode {
		return
	}
	if err := m.Validate(); err != nil {
		s.log.Warn("bad mode from client", "err", err)
		return
	}
	if s.dev != nil {
		if err := s.dev.SetMode(m); err != nil {
			s.log.Warn("can't set mode", "mode", m, "err", err)
			return
		}
	}
	s.mode = m
	s.log.Info("mode set", "mode", m)
}

// control handles SET-CONTROL and returns the value to reply with.
func (s *session) control(v byte) byte {
	switch v {
	case ctlFlowQuery:
		return flowCode(s.currentMode().FlowControl, false)
	case ctlInFlowQuery:
		return flowCode(s.currentMode().FlowControl, true)
	case ctlBreakQuery, ctlBreakOn, ctlBreakOff:
		return pick(s.setLine(lineBreak, v-ctlBreakQuery), ctlBreakOn, ctlBreakOff)
	case ctlDTRQuery, ctlDTROn, ctlDTROff:
		return pick(s.setLine(lineDTR, v-ctlDTRQuery), ctlDTROn, ctlDTROff)
	case ctlRTSQuery, ctlRTSOn, ctlRTSOff:
		return pick(s.setLine(lineRTS, v-ctlRTSQuery), ctlRTSOn, ctlRTSOff)
	}
	inbound := v >= ctlInFlowNone && v <= ctlInFlowDTR
	if f, ok := flowFromCode(v); ok {
		s.setMode(func(m *serial.Mode) { m.FlowControl = f })
	}
	return flowCode(s.currentMode().FlowControl, inbound)
}

func pick(on bool, onCode, offCode byte) byte {
	if on {
		return onCode
	}
	return offCode
}

// An output line the client controls.
type line int

const (
	lineBreak line = iota
	lineDTR
	lineRTS
)

var lineNames = [...]string{"break", "DTR", "RTS"}

// setLine queries (op 0), sets (1) or clears (2) a line and returns its state.
func (s *session) setLine(l line, op byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := [...]*bool{&s.brk, &s.dtr, &s.rts}[l]
	on := op == 1
	if op == 0 || on == *state {
		return *state
	}
	if s.dev != nil {
		set := [...]func(bool) error{s.dev.SetBreak, s.dev.SetDTR, s.dev.SetRTS}[l]
		if err := set(on); err != nil {
			s.log.Warn("can't set "+lineNames[l], "on", on, "err", err)
			return *state
		}
	}
	*state = on
	if l != lineBreak {
		s.lines = true
	}
	s.log.Info(lineNames[l], "on", on)
	return on
}

func (s *session) setSuspended(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case on && s.suspended == nil:
		s.suspended = make(chan struct{})
	case !on && s.suspended != nil:
		close(s.suspended)
		s.suspended = nil
	}
}

func (s *session) purge(v byte) {
	dev := s.device()
	if dev == nil {
		return
	}
	if v == purgeReceive || v == purgeBoth {
		if err := dev.ResetInput(); err != nil {
			s.log.Warn("purge failed", "err", err)
		}
	}
	if v == purgeTransmit || v == purgeBoth {
		if err := dev.ResetOutput(); err != nil {
			s.log.Warn("purge failed", "err", err)
		}
	}
}
