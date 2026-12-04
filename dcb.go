package serial

import (
	"fmt"
	"math"
)

// dcb holds the fields of a Windows DCB that the Windows backend sets. It mirrors
// windows.DCB so the settings can be built and tested on any platform.
type dcb struct {
	BaudRate          uint32
	Flags             uint32
	XonLim, XoffLim   uint16
	ByteSize          byte
	Parity            byte
	StopBits          byte
	XonChar, XoffChar byte
	ErrorChar         byte
	EofChar           byte
	EvtChar           byte
}

// DCB flag bits (the DCB bitfields from winbase.h).
const (
	dcbBinary              = 0x0001
	dcbParity              = 0x0002
	dcbOutxCtsFlow         = 0x0004
	dcbOutxDsrFlow         = 0x0008
	dcbDtrControlMask      = 0x0030
	dcbDtrControlDisable   = 0x0000
	dcbDtrControlEnable    = 0x0010
	dcbDtrControlHandshake = 0x0020
	dcbDsrSensitivity      = 0x0040
	dcbTXContinueOnXoff    = 0x0080
	dcbOutX                = 0x0100
	dcbInX                 = 0x0200
	dcbErrorChar           = 0x0400
	dcbNull                = 0x0800
	dcbRtsControlMask      = 0x3000
	dcbRtsControlDisable   = 0x0000
	dcbRtsControlEnable    = 0x1000
	dcbRtsControlHandshake = 0x2000
	dcbRtsControlToggle    = 0x3000 //nolint:unused // part of the fRtsControl values
	dcbAbortOnError        = 0x4000
)

// DCB Parity and StopBits values.
const (
	dcbNoParity    = 0
	dcbOddParity   = 1
	dcbEvenParity  = 2
	dcbMarkParity  = 3
	dcbSpaceParity = 4

	dcbOneStopBit   = 0
	dcbOne5StopBits = 1
	dcbTwoStopBits  = 2
)

// XON/XOFF flow control characters and input buffer limits: XOFF is sent when fewer than
// xoffLimit bytes are free, and XON once no more than xonLimit bytes are queued.
const (
	xonChar   = 0x11
	xoffChar  = 0x13
	xonLimit  = 2048
	xoffLimit = 512
)

// makeRawDCB sets binary transfer with no character substitution, parity checking, or abort on
// errors: the Windows counterpart of makeRaw. The XON and XOFF characters are always set, since
// SetCommState rejects a DCB where they are equal.
func makeRawDCB(d *dcb) {
	d.Flags |= dcbBinary | dcbTXContinueOnXoff
	d.Flags &^= dcbParity | dcbDsrSensitivity | dcbErrorChar | dcbNull | dcbAbortOnError
	d.XonChar, d.XoffChar = xonChar, xoffChar
	d.ErrorChar, d.EofChar, d.EvtChar = 0, 0, 0
}

// applyModeDCB sets the speed, character format, and flow control in d from m, a validated
// mode. d is left unchanged on error.
func applyModeDCB(d *dcb, m Mode) error {
	m = m.normalize()
	if uint64(m.BaudRate) > math.MaxUint32 {
		return fmt.Errorf("%w: baud rate %d", ErrUnsupported, m.BaudRate)
	}
	nd := *d
	nd.BaudRate = uint32(m.BaudRate)
	nd.ByteSize = byte(m.DataBits)
	switch m.Parity {
	case NoParity:
		nd.Parity = dcbNoParity
	case OddParity:
		nd.Parity = dcbOddParity
	case EvenParity:
		nd.Parity = dcbEvenParity
	case MarkParity:
		nd.Parity = dcbMarkParity
	case SpaceParity:
		nd.Parity = dcbSpaceParity
	}
	switch m.StopBits {
	case OneStopBit:
		nd.StopBits = dcbOneStopBit
	case OnePointFiveStopBits:
		nd.StopBits = dcbOne5StopBits
	case TwoStopBits:
		nd.StopBits = dcbTwoStopBits
	}

	nd.Flags &^= dcbOutxCtsFlow | dcbOutxDsrFlow | dcbOutX | dcbInX
	// A line that flow control drove goes back to asserted.
	if nd.Flags&dcbRtsControlMask == dcbRtsControlHandshake {
		nd.Flags = nd.Flags&^dcbRtsControlMask | dcbRtsControlEnable
	}
	if nd.Flags&dcbDtrControlMask == dcbDtrControlHandshake {
		nd.Flags = nd.Flags&^dcbDtrControlMask | dcbDtrControlEnable
	}
	switch m.FlowControl {
	case RTSCTS:
		nd.Flags = nd.Flags&^dcbRtsControlMask | dcbOutxCtsFlow | dcbRtsControlHandshake
	case XONXOFF:
		nd.Flags |= dcbOutX | dcbInX
		nd.XonLim, nd.XoffLim = xonLimit, xoffLimit
	case DSRDTR:
		nd.Flags = nd.Flags&^dcbDtrControlMask | dcbOutxDsrFlow | dcbDtrControlHandshake
	}
	*d = nd
	return nil
}

// setDTRControl asserts or clears DTR. It fails while DSR/DTR flow control drives DTR.
func setDTRControl(d *dcb, on bool) error {
	if d.Flags&dcbDtrControlMask == dcbDtrControlHandshake {
		return fmt.Errorf("%w: DTR is driven by DSR/DTR flow control", ErrUnsupported)
	}
	c := uint32(dcbDtrControlDisable)
	if on {
		c = dcbDtrControlEnable
	}
	d.Flags = d.Flags&^dcbDtrControlMask | c
	return nil
}

// setRTSControl asserts or clears RTS. It fails while RTS/CTS flow control drives RTS.
func setRTSControl(d *dcb, on bool) error {
	if d.Flags&dcbRtsControlMask == dcbRtsControlHandshake {
		return fmt.Errorf("%w: RTS is driven by RTS/CTS flow control", ErrUnsupported)
	}
	c := uint32(dcbRtsControlDisable)
	if on {
		c = dcbRtsControlEnable
	}
	d.Flags = d.Flags&^dcbRtsControlMask | c
	return nil
}

// commTimeouts mirrors windows.CommTimeouts.
type commTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

// readTimeoutConstant is the longest a read waits with no data before returning 0 bytes, about
// 24 days. Its top bit is clear: CH340 drivers treat larger values as a zero timeout and return
// at once.
const readTimeoutConstant = 0x7ffffffe

// portTimeouts makes ReadFile return as soon as at least one byte has arrived (MAXDWORD
// interval and multiplier) and lets writes take as long as they need. Deadlines cancel the
// I/O instead.
func portTimeouts() commTimeouts {
	return commTimeouts{
		ReadIntervalTimeout:        math.MaxUint32,
		ReadTotalTimeoutMultiplier: math.MaxUint32,
		ReadTotalTimeoutConstant:   readTimeoutConstant,
	}
}
