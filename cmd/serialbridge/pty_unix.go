//go:build linux || darwin || freebsd || openbsd

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/pty"
)

const ptySupported = true

// ptyStream is a pty whose secondary is reached through a symlink. The bridge holds the
// secondary open itself, so a program can close and reopen it without hanging up the pty, and
// so the secondary stays in raw mode (no echo) while no program has it open.
type ptyStream struct {
	primary   *os.File
	secondary *serial.Port
	path      string // the secondary's device
	link      string
	once      sync.Once
}

// openPTY opens a pty, sets its secondary's termios to mode, and points link at it, replacing
// what link was.
func openPTY(ctx context.Context, link string, mode serial.Mode) (stream, error) {
	m, path, err := pty.Open()
	if err != nil {
		return nil, err
	}
	sec, err := (&serial.Options{Shared: true}).Open(ctx, path, mode)
	if err != nil {
		_ = m.Close() //nolint:errcheck // the open error is the one to report
		return nil, err
	}
	p := &ptyStream{primary: m, secondary: sec, path: path, link: link}
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = p.Close() //nolint:errcheck // the link error is the one to report
		return nil, err
	}
	if err := os.Symlink(path, link); err != nil {
		_ = p.Close() //nolint:errcheck // the link error is the one to report
		return nil, err
	}
	return p, nil
}

// checkLink makes sure link can be used for a new pty: it must not exist, or be a symlink to a
// device that's gone, which it removes.
func checkLink(link string) error {
	target, err := os.Readlink(link)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s exists and isn't a symlink", link)
	}
	if _, err := os.Stat(link); err == nil {
		return fmt.Errorf("%s points to %s, which exists; remove it if no other bridge uses it", link, target)
	}
	return os.Remove(link)
}

func (p *ptyStream) Read(b []byte) (int, error)  { return p.primary.Read(b) }
func (p *ptyStream) Write(b []byte) (int, error) { return p.primary.Write(b) }
func (p *ptyStream) Name() string                { return p.path }

// Close closes the pty and removes the link if it still points to it.
func (p *ptyStream) Close() error {
	var err error
	p.once.Do(func() {
		if target, lerr := os.Readlink(p.link); lerr == nil && target == p.path {
			err = os.Remove(p.link)
		}
		err = errors.Join(err, p.secondary.Close(), p.primary.Close())
	})
	return err
}
