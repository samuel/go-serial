//go:build !linux && !darwin && !freebsd && !openbsd && !windows

package serial

import "context"

func openBackend(context.Context, string, Mode, *Options) (backend, error) {
	return nil, ErrUnsupported
}
