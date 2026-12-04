package main

import (
	"fmt"
	"strconv"
)

// command is an escape-menu action.
type command int

const (
	cmdQuit command = iota
	cmdDTR
	cmdRTS
	cmdBreak
	cmdStatus
	cmdEcho
	cmdHex
	cmdHelp
	cmdBaud
)

// menuKeys maps the key typed after the escape key to its command.
var menuKeys = map[byte]command{
	'q': cmdQuit, 'Q': cmdQuit,
	'd': cmdDTR,
	'r': cmdRTS,
	'k': cmdBreak,
	's': cmdStatus,
	'e': cmdEcho,
	'x': cmdHex,
	'h': cmdHelp, '?': cmdHelp,
}

// event is something the key handler asks the terminal to do.
type event struct {
	send []byte  // bytes to write to the port
	echo []byte  // with send: the text to show if local echo is on
	show string  // text to show on the terminal, such as a prompt
	cmd  command // when send and show are empty
	baud int     // with cmdBaud
}

type keyState int

const (
	stateNormal keyState = iota
	stateEscaped
	stateBaud // reading a baud rate
)

// keyHandler turns typed bytes into events: data for the port, and escape-menu commands.
type keyHandler struct {
	esc   byte   // the escape key; 0 for none
	enter byte   // what the Enter key produces: CR on a raw terminal, LF from a pipe
	nl    []byte // what Enter sends
	state keyState
	line  []byte // the baud rate being typed
}

func (k *keyHandler) feed(p []byte) []event {
	var evs []event
	var send, echo []byte
	flush := func() {
		if len(send) > 0 {
			evs = append(evs, event{send: send, echo: echo})
			send, echo = nil, nil
		}
	}
	for _, b := range p {
		switch k.state {
		case stateNormal:
			switch {
			case k.esc != 0 && b == k.esc:
				flush()
				k.state = stateEscaped
			case b == k.enter:
				send = append(send, k.nl...)
				echo = append(echo, '\n')
			default:
				send = append(send, b)
				echo = append(echo, b)
			}
		case stateEscaped:
			k.state = stateNormal
			if b == k.esc {
				send = append(send, b)
				echo = append(echo, b)
				continue
			}
			if b == 'b' {
				k.state = stateBaud
				k.line = k.line[:0]
				evs = append(evs, event{show: "baud rate: "})
				continue
			}
			c, ok := menuKeys[b]
			if !ok {
				c = cmdHelp
			}
			evs = append(evs, event{cmd: c})
		case stateBaud:
			evs = k.baudKey(evs, b)
		}
	}
	flush()
	return evs
}

func (k *keyHandler) baudKey(evs []event, b byte) []event {
	switch {
	case b >= '0' && b <= '9':
		k.line = append(k.line, b)
		return append(evs, event{show: string(b)})
	case b == 0x7f || b == '\b':
		if len(k.line) > 0 {
			k.line = k.line[:len(k.line)-1]
			return append(evs, event{show: "\b \b"})
		}
	case b == '\r' || b == '\n':
		k.state = stateNormal
		if len(k.line) == 0 {
			return append(evs, event{show: "\n"})
		}
		n, err := strconv.Atoi(string(k.line))
		if err != nil || n <= 0 {
			return append(evs, event{show: fmt.Sprintf("\nbad baud rate %q\n", k.line)})
		}
		return append(evs, event{show: "\n"}, event{cmd: cmdBaud, baud: n})
	case b == 0x03 || b == 0x1b: // Ctrl-C, Esc
		k.state = stateNormal
		return append(evs, event{show: " canceled\n"})
	}
	return evs
}

// parseEscape parses the -escape flag: a character c means Ctrl-c, and an empty string means no
// escape key.
func parseEscape(s string) (byte, error) {
	if s == "" {
		return 0, nil
	}
	if len(s) == 1 {
		c := s[0]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c >= 'A' && c <= '_' {
			return c & 0x1f, nil
		}
	}
	return 0, fmt.Errorf("bad -escape %q: want one of A-Z[\\]^_", s)
}

// keyName names a control character, such as Ctrl-].
func keyName(c byte) string {
	if c < 0x20 {
		return "Ctrl-" + string(c|0x40)
	}
	return strconv.QuoteRune(rune(c))
}

func helpText(esc byte) string {
	e := keyName(esc)
	return fmt.Sprintf(`Commands: %s then
  q  quit                 b  set baud rate
  d  toggle DTR           r  toggle RTS
  k  send a break         s  show port status
  e  toggle local echo    x  toggle hex display
  h  this help
Type %s twice to send it.
`, e, e)
}
