//go:build linux || darwin

package serial

// hangupPoll is zero: a hangup wakes a blocked Read.
const hangupPoll = 0
