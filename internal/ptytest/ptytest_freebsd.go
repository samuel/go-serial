package ptytest

// IgnoredCflag are the c_cflag bits a pty doesn't keep.
const IgnoredCflag = 0

// HonorsExclusive reports whether a pty secondary refuses a second open after TIOCEXCL.
const HonorsExclusive = true
