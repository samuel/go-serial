//go:build !linux && !darwin && !windows && !freebsd && !openbsd

package serial

func listPorts() ([]PortInfo, error) { return nil, ErrUnsupported }
