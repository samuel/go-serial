//go:build freebsd || openbsd

package serial

import "time"

// hangupPoll is how often a blocked Read retries, so that it sees a hangup that doesn't wake a
// kqueue waiter: on FreeBSD a USB adapter detaching or a pty's primary closing, on OpenBSD a pty's
// primary closing.
const hangupPoll = time.Second
