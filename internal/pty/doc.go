// Package pty opens pseudo-terminals.
package pty

import "errors"

// ErrUnavailable is wrapped by Open's error when the system has no pty device to open.
var ErrUnavailable = errors.New("no pty available")
