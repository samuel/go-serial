package serial

import "time"

// hangupPoll is how often a blocked Read retries. FreeBSD doesn't wake a kqueue waiter when a
// tty goes away (a USB adapter detaching, or a pty's master closing), so a Read waiting for
// data would otherwise never see the hangup.
const hangupPoll = time.Second
