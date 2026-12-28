package ptytest

// IgnoredCflag are the c_cflag bits a pty doesn't keep.
const IgnoredCflag = 0

// HonorsExclusive is false: macOS pty secondaries ignore TIOCEXCL. Serial drivers honor it.
const HonorsExclusive = false
