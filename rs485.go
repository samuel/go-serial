package serial

import (
	"errors"
	"time"
)

// RS485Config is a port's RS-485 mode, in which the driver drives RTS to enable the line
// transmitter while sending.
type RS485Config struct {
	Enabled bool
	// RTSOnSend sets RTS high while sending, and RTSAfterSend sets it high after sending. Set
	// exactly one; Linux uses RTSOnSend if both or neither are set.
	RTSOnSend    bool
	RTSAfterSend bool
	// RXDuringTX keeps the receiver on while sending, so the port receives its own data.
	RXDuringTX bool
	// TerminateBus enables the bus termination, on hardware that can switch it.
	TerminateBus bool
	// DelayBeforeSend and DelayAfterSend are the RTS delays around sending. Linux rounds them
	// up to whole milliseconds, and drivers may limit them.
	DelayBeforeSend time.Duration
	DelayAfterSend  time.Duration
}

func (c RS485Config) validate() error {
	if c.DelayBeforeSend < 0 || c.DelayAfterSend < 0 {
		return errors.New("negative RS-485 delay")
	}
	return nil
}
