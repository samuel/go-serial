package main

// Telnet commands (RFC 854).
const (
	tnSE   = 240
	tnNOP  = 241
	tnBRK  = 243
	tnSB   = 250
	tnWILL = 251
	tnWONT = 252
	tnDO   = 253
	tnDONT = 254
	tnIAC  = 255
)

// Telnet options.
const (
	optBinary  = 0  // RFC 856
	optEcho    = 1  // RFC 857
	optSGA     = 3  // suppress go ahead, RFC 858
	optComPort = 44 // RFC 2217
)

// maxSubneg bounds a subnegotiation's length; longer ones are dropped.
const maxSubneg = 512

// telnetHandler receives what telnetParser decodes.
type telnetHandler interface {
	data(p []byte)
	negotiate(cmd, opt byte)
	subnegotiation(p []byte) // the bytes between IAC SB and IAC SE, unescaped
	command(cmd byte)        // any other command, such as BRK
}

type parseState int

const (
	psData parseState = iota
	psIAC
	psOption // after WILL, WONT, DO or DONT
	psSB
	psSBIAC
)

// telnetParser decodes the telnet stream from a client.
type telnetParser struct {
	state    parseState
	cmd      byte
	sb       []byte
	overflow bool
}

func (t *telnetParser) feed(p []byte, h telnetHandler) {
	var data []byte
	flush := func() {
		if len(data) > 0 {
			h.data(data)
			data = nil
		}
	}
	for _, b := range p {
		switch t.state {
		case psData:
			if b == tnIAC {
				t.state = psIAC
			} else {
				data = append(data, b)
			}
		case psIAC:
			t.state = psData
			switch b {
			case tnIAC:
				data = append(data, b)
			case tnWILL, tnWONT, tnDO, tnDONT:
				t.cmd = b
				t.state = psOption
			case tnSB:
				t.sb = t.sb[:0]
				t.overflow = false
				t.state = psSB
			default:
				flush()
				h.command(b)
			}
		case psOption:
			flush()
			h.negotiate(t.cmd, b)
			t.state = psData
		case psSB:
			if b == tnIAC {
				t.state = psSBIAC
			} else {
				t.appendSB(b)
			}
		case psSBIAC:
			switch b {
			case tnIAC:
				t.appendSB(b)
				t.state = psSB
			case tnSE:
				flush()
				if !t.overflow {
					h.subnegotiation(t.sb)
				}
				t.state = psData
			default:
				// A malformed subnegotiation: drop it.
				t.state = psData
			}
		}
	}
	flush()
}

func (t *telnetParser) appendSB(b byte) {
	if len(t.sb) >= maxSubneg {
		t.overflow = true
		return
	}
	t.sb = append(t.sb, b)
}

// escapeIAC appends p to dst with each IAC byte doubled.
func escapeIAC(dst, p []byte) []byte {
	for _, b := range p {
		if b == tnIAC {
			dst = append(dst, tnIAC)
		}
		dst = append(dst, b)
	}
	return dst
}

// optState is the RFC 1143 state of one option on one side, without the queue bits: a request
// we sent is pending until the peer answers, and an answer is never answered.
type optState struct {
	on      bool
	pending bool
}

// negotiator tracks the options for both sides and answers the client's requests.
type negotiator struct {
	us, him [256]optState
	// supported reports whether an option may be enabled on our side (WILL) or the client's (DO).
	supportUs, supportHim func(opt byte) bool
}

// request asks to enable opt: on our side with WILL, on the client's with DO.
func (n *negotiator) request(cmd, opt byte) []byte {
	s := &n.us[opt]
	if cmd == tnDO {
		s = &n.him[opt]
	}
	if s.on || s.pending {
		return nil
	}
	s.pending = true
	return []byte{tnIAC, cmd, opt}
}

// receive handles a WILL, WONT, DO or DONT from the client and returns the reply, if any.
func (n *negotiator) receive(cmd, opt byte) []byte {
	switch cmd {
	case tnDO, tnDONT:
		return answer(&n.us[opt], cmd == tnDO, n.supportUs(opt), opt, tnWILL, tnWONT)
	case tnWILL, tnWONT:
		return answer(&n.him[opt], cmd == tnWILL, n.supportHim(opt), opt, tnDO, tnDONT)
	}
	return nil
}

func answer(s *optState, enable, supported bool, opt, yes, no byte) []byte {
	if s.pending {
		// The answer to our request.
		s.pending = false
		s.on = enable
		return nil
	}
	switch {
	case enable && !s.on && supported:
		s.on = true
		return []byte{tnIAC, yes, opt}
	case enable && !s.on:
		return []byte{tnIAC, no, opt}
	case !enable && s.on:
		s.on = false
		return []byte{tnIAC, no, opt}
	}
	return nil
}
