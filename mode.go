package serial

import (
	"fmt"
	"strconv"
	"time"
)

// Mode is a port's line settings.
type Mode struct {
	// BaudRate is the line speed in bits per second. It must be positive. Platforms that only
	// accept a fixed set of rates return ErrUnsupported for others.
	BaudRate int
	// DataBits is the number of data bits per character, 5 to 8. Zero means 8.
	DataBits int
	// Parity is the parity bit setting. The zero value is NoParity.
	Parity Parity
	// StopBits is the number of stop bits. The zero value is OneStopBit.
	StopBits StopBits
	// FlowControl is the flow control method. The zero value is NoFlowControl.
	FlowControl FlowControl
}

// Parity is a parity bit setting.
type Parity int

const (
	NoParity Parity = iota
	OddParity
	EvenParity
	// MarkParity always sets the parity bit.
	MarkParity
	// SpaceParity always clears the parity bit.
	SpaceParity
)

func (p Parity) String() string {
	switch p {
	case NoParity:
		return "none"
	case OddParity:
		return "odd"
	case EvenParity:
		return "even"
	case MarkParity:
		return "mark"
	case SpaceParity:
		return "space"
	}
	return "Parity(" + strconv.Itoa(int(p)) + ")"
}

// letter returns the parity's letter in the "8N1" notation.
func (p Parity) letter() string {
	switch p {
	case NoParity:
		return "N"
	case OddParity:
		return "O"
	case EvenParity:
		return "E"
	case MarkParity:
		return "M"
	case SpaceParity:
		return "S"
	}
	return "?"
}

// StopBits is a number of stop bits.
type StopBits int

const (
	OneStopBit StopBits = iota
	// OnePointFiveStopBits is only valid with 5 data bits.
	OnePointFiveStopBits
	TwoStopBits
)

func (s StopBits) String() string {
	switch s {
	case OneStopBit:
		return "1"
	case OnePointFiveStopBits:
		return "1.5"
	case TwoStopBits:
		return "2"
	}
	return "StopBits(" + strconv.Itoa(int(s)) + ")"
}

// FlowControl is a flow control method.
type FlowControl int

const (
	NoFlowControl FlowControl = iota
	// RTSCTS is hardware flow control on the RTS and CTS lines.
	RTSCTS
	// XONXOFF is software flow control with the XON (0x11) and XOFF (0x13) characters.
	XONXOFF
	// DSRDTR is hardware flow control on the DSR and DTR lines. Only Windows supports it.
	DSRDTR
)

func (f FlowControl) String() string {
	switch f {
	case NoFlowControl:
		return "none"
	case RTSCTS:
		return "rtscts"
	case XONXOFF:
		return "xonxoff"
	case DSRDTR:
		return "dsrdtr"
	}
	return "FlowControl(" + strconv.Itoa(int(f)) + ")"
}

// String returns the mode in the usual short form, such as "115200 8N1" or "9600 7E2 rtscts".
func (m Mode) String() string {
	m = m.normalize()
	s := fmt.Sprintf("%d %d%s%s", m.BaudRate, m.DataBits, m.Parity.letter(), m.StopBits)
	if m.FlowControl != NoFlowControl {
		s += " " + m.FlowControl.String()
	}
	return s
}

// Validate reports whether the mode is valid on any platform. The error wraps ErrInvalidMode. A
// valid mode can still be unsupported by a platform or device.
func (m Mode) Validate() error {
	m = m.normalize()
	if m.BaudRate <= 0 {
		return fmt.Errorf("%w: baud rate %d", ErrInvalidMode, m.BaudRate)
	}
	if m.DataBits < 5 || m.DataBits > 8 {
		return fmt.Errorf("%w: %d data bits", ErrInvalidMode, m.DataBits)
	}
	if m.Parity < NoParity || m.Parity > SpaceParity {
		return fmt.Errorf("%w: %v", ErrInvalidMode, m.Parity)
	}
	if m.StopBits < OneStopBit || m.StopBits > TwoStopBits {
		return fmt.Errorf("%w: %v", ErrInvalidMode, m.StopBits)
	}
	if m.StopBits == OnePointFiveStopBits && m.DataBits != 5 {
		return fmt.Errorf("%w: 1.5 stop bits need 5 data bits, not %d", ErrInvalidMode, m.DataBits)
	}
	if m.FlowControl < NoFlowControl || m.FlowControl > DSRDTR {
		return fmt.Errorf("%w: %v", ErrInvalidMode, m.FlowControl)
	}
	return nil
}

// normalize fills in defaults for zero fields.
func (m Mode) normalize() Mode {
	if m.DataBits == 0 {
		m.DataBits = 8
	}
	return m
}

// charTime returns the time to send one character in mode m.
func charTime(m Mode) time.Duration {
	m = m.normalize()
	bits := 1 + m.DataBits + 1 // start, data, one stop
	if m.Parity != NoParity {
		bits++
	}
	if m.StopBits != OneStopBit {
		bits++
	}
	if m.BaudRate <= 0 {
		return 0
	}
	return time.Duration(bits) * time.Second / time.Duration(m.BaudRate)
}

// speedTolerance is how far, in percent, the rate a driver sets may be from the requested rate.
// UART receivers tolerate a few percent of combined error.
const speedTolerance = 3

// checkSpeedSet checks the speed got that a driver set for the requested rate.
func checkSpeedSet(rate int, got int64) error {
	if got == 0 {
		return nil // driver didn't report a speed
	}
	want := int64(rate)
	if diff := got - want; diff*100 > want*speedTolerance || -diff*100 > want*speedTolerance {
		return fmt.Errorf("%w: baud rate %d (driver set %d)", ErrUnsupported, rate, got)
	}
	return nil
}
