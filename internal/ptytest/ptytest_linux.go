package ptytest

import "golang.org/x/sys/unix"

// IgnoredCflag are the c_cflag bits a pty doesn't keep: Linux forces CS8 and clears PARENB.
const IgnoredCflag = unix.CSIZE | unix.PARENB

// HonorsExclusive reports whether a pty secondary refuses a second open after TIOCEXCL.
const HonorsExclusive = true
