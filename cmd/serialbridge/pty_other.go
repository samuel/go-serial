//go:build !linux && !darwin && !freebsd && !openbsd

package main

import (
	"context"
	"errors"

	"samuelks.com/serial"
)

const ptySupported = false

func openPTY(context.Context, string, serial.Mode) (stream, error) { return nil, errors.ErrUnsupported }

func checkLink(string) error { return errors.ErrUnsupported }
