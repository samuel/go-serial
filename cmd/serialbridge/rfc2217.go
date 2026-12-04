package main

import (
	"encoding/binary"

	"samuelks.com/serial"
)

// COM-PORT-OPTION commands from the client (RFC 2217). The server's replies add serverOffset.
const (
	cpSignature        = 0
	cpSetBaudRate      = 1
	cpSetDataSize      = 2
	cpSetParity        = 3
	cpSetStopSize      = 4
	cpSetControl       = 5
	cpNotifyLineState  = 6
	cpNotifyModemState = 7
	cpFlowSuspend      = 8
	cpFlowResume       = 9
	cpSetLineMask      = 10
	cpSetModemMask     = 11
	cpPurgeData        = 12

	serverOffset = 100
)

// SET-PARITY values.
const (
	cpParityQuery = iota
	cpParityNone
	cpParityOdd
	cpParityEven
	cpParityMark
	cpParitySpace
)

// SET-STOPSIZE values.
const (
	cpStopQuery = iota
	cpStop1
	cpStop2
	cpStop15
)

// SET-CONTROL values.
const (
	ctlFlowQuery      = 0
	ctlFlowNone       = 1
	ctlFlowXONXOFF    = 2
	ctlFlowHardware   = 3
	ctlBreakQuery     = 4
	ctlBreakOn        = 5
	ctlBreakOff       = 6
	ctlDTRQuery       = 7
	ctlDTROn          = 8
	ctlDTROff         = 9
	ctlRTSQuery       = 10
	ctlRTSOn          = 11
	ctlRTSOff         = 12
	ctlInFlowQuery    = 13
	ctlInFlowNone     = 14
	ctlInFlowXONXOFF  = 15
	ctlInFlowHardware = 16
	ctlFlowDCD        = 17 //nolint:unused // part of the SET-CONTROL values
	ctlInFlowDTR      = 18
	ctlFlowDSR        = 19
)

// PURGE-DATA values.
const (
	purgeReceive  = 1 // data received from the device and not yet sent to the client
	purgeTransmit = 2 // data from the client not yet sent to the device
	purgeBoth     = 3
)

// Modem state bits for NOTIFY-MODEMSTATE.
const (
	msDeltaCTS  = 0x01
	msDeltaDSR  = 0x02
	msRIFalling = 0x04
	msDeltaDCD  = 0x08
	msCTS       = 0x10
	msDSR       = 0x20
	msRI        = 0x40
	msDCD       = 0x80
)

// lineStateIdle is the line state reported on request: the transmit holding and shift registers
// are empty. The serial package doesn't report the rest (errors, break, data ready).
const lineStateIdle = 0x60

func modemBits(st serial.ModemStatus) byte {
	var b byte
	if st.CTS {
		b |= msCTS
	}
	if st.DSR {
		b |= msDSR
	}
	if st.RI {
		b |= msRI
	}
	if st.DCD {
		b |= msDCD
	}
	return b
}

// modemDelta returns the change bits for a move from old to cur.
func modemDelta(old, cur byte) byte {
	var d byte
	if (old^cur)&msCTS != 0 {
		d |= msDeltaCTS
	}
	if (old^cur)&msDSR != 0 {
		d |= msDeltaDSR
	}
	if old&msRI != 0 && cur&msRI == 0 {
		d |= msRIFalling
	}
	if (old^cur)&msDCD != 0 {
		d |= msDeltaDCD
	}
	return d
}

func parityCode(p serial.Parity) byte {
	switch p {
	case serial.OddParity:
		return cpParityOdd
	case serial.EvenParity:
		return cpParityEven
	case serial.MarkParity:
		return cpParityMark
	case serial.SpaceParity:
		return cpParitySpace
	}
	return cpParityNone
}

func parityFromCode(c byte) (serial.Parity, bool) {
	switch c {
	case cpParityNone:
		return serial.NoParity, true
	case cpParityOdd:
		return serial.OddParity, true
	case cpParityEven:
		return serial.EvenParity, true
	case cpParityMark:
		return serial.MarkParity, true
	case cpParitySpace:
		return serial.SpaceParity, true
	}
	return 0, false
}

func stopCode(s serial.StopBits) byte {
	switch s {
	case serial.TwoStopBits:
		return cpStop2
	case serial.OnePointFiveStopBits:
		return cpStop15
	}
	return cpStop1
}

func stopFromCode(c byte) (serial.StopBits, bool) {
	switch c {
	case cpStop1:
		return serial.OneStopBit, true
	case cpStop2:
		return serial.TwoStopBits, true
	case cpStop15:
		return serial.OnePointFiveStopBits, true
	}
	return 0, false
}

// flowCode returns the SET-CONTROL value for f, for outbound or inbound flow control.
func flowCode(f serial.FlowControl, inbound bool) byte {
	codes := map[serial.FlowControl][2]byte{
		serial.NoFlowControl: {ctlFlowNone, ctlInFlowNone},
		serial.XONXOFF:       {ctlFlowXONXOFF, ctlInFlowXONXOFF},
		serial.RTSCTS:        {ctlFlowHardware, ctlInFlowHardware},
		serial.DSRDTR:        {ctlFlowDSR, ctlInFlowDTR},
	}[f]
	if inbound {
		return codes[1]
	}
	return codes[0]
}

// flowFromCode maps a SET-CONTROL flow value to a flow control method. The serial package has
// one setting for both directions, so inbound and outbound values set the same thing.
func flowFromCode(c byte) (serial.FlowControl, bool) {
	switch c {
	case ctlFlowNone, ctlInFlowNone:
		return serial.NoFlowControl, true
	case ctlFlowXONXOFF, ctlInFlowXONXOFF:
		return serial.XONXOFF, true
	case ctlFlowHardware, ctlInFlowHardware:
		return serial.RTSCTS, true
	case ctlFlowDSR, ctlInFlowDTR:
		return serial.DSRDTR, true
	}
	return 0, false
}

// comPortReply encodes a server COM-PORT-OPTION subnegotiation.
func comPortReply(cmd byte, value []byte) []byte {
	b := []byte{tnIAC, tnSB, optComPort, cmd + serverOffset}
	b = escapeIAC(b, value)
	return append(b, tnIAC, tnSE)
}

func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
