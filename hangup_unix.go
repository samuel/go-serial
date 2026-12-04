//go:build linux || darwin || openbsd

package serial

// hangupPoll is zero: a hangup wakes a blocked Read. (On OpenBSD a USB adapter detaching does,
// but a pty's master closing doesn't.)
const hangupPoll = 0
