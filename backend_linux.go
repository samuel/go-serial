package serial

import (
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// serialRS485 is struct serial_rs485 from linux/serial.h.
type serialRS485 struct {
	Flags              uint32
	DelayRTSBeforeSend uint32 // ms
	DelayRTSAfterSend  uint32 // ms
	Padding            [5]uint32
}

// serial_rs485 flags.
const (
	serRS485Enabled      = 1 << 0
	serRS485RTSOnSend    = 1 << 1
	serRS485RTSAfterSend = 1 << 2
	serRS485RXDuringTX   = 1 << 4
	serRS485TerminateBus = 1 << 5
)

// serialStruct is struct serial_struct from linux/serial.h.
type serialStruct struct {
	Type          int32
	Line          int32
	Port          uint32
	IRQ           int32
	Flags         int32
	XmitFIFOSize  int32
	CustomDivisor int32
	BaudBase      int32
	CloseDelay    uint16
	IOType        int8
	ReservedChar  [1]int8
	Hub6          int32
	ClosingWait   uint16
	ClosingWait2  uint16
	IOMemBase     uintptr
	IOMemRegShift uint16
	PortHigh      uint32
	IOMapBase     uintptr
}

// asyncLowLatency is ASYNC_LOW_LATENCY from linux/tty_flags.h.
const asyncLowLatency = 1 << 13

// serialICounter is struct serial_icounter_struct from linux/serial.h.
type serialICounter struct {
	CTS, DSR, RNG, DCD int32
	RX, TX             int32
	Frame, Overrun     int32
	Parity, Brk        int32
	BufOverrun         int32
	Reserved           [9]int32
}

// ioctlPtr runs an ioctl whose argument points to a struct that x/sys has no helper for.
func ioctlPtr(fd int, req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func (b *unixBackend) SetRS485(c RS485Config) error {
	r := rs485ToKernel(c)
	return b.control(func(fd int) error { return ioctlPtr(fd, unix.TIOCSRS485, unsafe.Pointer(&r)) })
}

func (b *unixBackend) RS485() (RS485Config, error) {
	var r serialRS485
	err := b.control(func(fd int) error { return ioctlPtr(fd, unix.TIOCGRS485, unsafe.Pointer(&r)) })
	if err != nil {
		return RS485Config{}, err
	}
	return rs485FromKernel(r), nil
}

func rs485ToKernel(c RS485Config) serialRS485 {
	var r serialRS485
	for _, f := range []struct {
		on   bool
		flag uint32
	}{
		{c.Enabled, serRS485Enabled},
		{c.RTSOnSend, serRS485RTSOnSend},
		{c.RTSAfterSend, serRS485RTSAfterSend},
		{c.RXDuringTX, serRS485RXDuringTX},
		{c.TerminateBus, serRS485TerminateBus},
	} {
		if f.on {
			r.Flags |= f.flag
		}
	}
	r.DelayRTSBeforeSend = durationToMs(c.DelayBeforeSend)
	r.DelayRTSAfterSend = durationToMs(c.DelayAfterSend)
	return r
}

func rs485FromKernel(r serialRS485) RS485Config {
	return RS485Config{
		Enabled:         r.Flags&serRS485Enabled != 0,
		RTSOnSend:       r.Flags&serRS485RTSOnSend != 0,
		RTSAfterSend:    r.Flags&serRS485RTSAfterSend != 0,
		RXDuringTX:      r.Flags&serRS485RXDuringTX != 0,
		TerminateBus:    r.Flags&serRS485TerminateBus != 0,
		DelayBeforeSend: time.Duration(r.DelayRTSBeforeSend) * time.Millisecond,
		DelayAfterSend:  time.Duration(r.DelayRTSAfterSend) * time.Millisecond,
	}
}

// durationToMs rounds d up to whole milliseconds.
func durationToMs(d time.Duration) uint32 {
	ms := (d + time.Millisecond - 1) / time.Millisecond
	return uint32(min(ms, 1<<32-1))
}

func (b *unixBackend) SetLowLatency(on bool) error {
	return b.control(func(fd int) error {
		var ss serialStruct
		if err := ioctlPtr(fd, unix.TIOCGSERIAL, unsafe.Pointer(&ss)); err != nil {
			return err
		}
		if on {
			ss.Flags |= asyncLowLatency
		} else {
			ss.Flags &^= asyncLowLatency
		}
		return ioctlPtr(fd, unix.TIOCSSERIAL, unsafe.Pointer(&ss))
	})
}

// modemCounts returns the driver's counts of modem line transitions.
func modemCounts(fd int) (modemCounters, error) {
	var ic serialICounter
	if err := ioctlPtr(fd, unix.TIOCGICOUNT, unsafe.Pointer(&ic)); err != nil {
		return modemCounters{}, err
	}
	return modemCounters{ic.CTS, ic.DSR, ic.RNG, ic.DCD}, nil
}
