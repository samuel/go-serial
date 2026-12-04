//go:build linux || darwin || freebsd

package ptytest

import "os"

// controlFile runs f with the fd of an os.File without putting it in blocking mode.
func controlFile(file *os.File, f func(fd int) error) error {
	rc, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := rc.Control(func(fd uintptr) { ferr = f(int(fd)) }); err != nil {
		return err
	}
	return ferr
}
