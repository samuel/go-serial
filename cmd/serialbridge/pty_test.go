//go:build linux || darwin || freebsd || openbsd

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
	"samuelks.com/serial/internal/ptytest"
)

// stripModemNotify removes NOTIFY-MODEMSTATE reports, which ptys with modem lines (the BSDs')
// send, from p.
func stripModemNotify(p []byte) []byte {
	prefix := []byte{tnIAC, tnSB, optComPort, cpNotifyModemState + serverOffset}
	for {
		i := bytes.Index(p, prefix)
		if i < 0 {
			return p
		}
		end := bytes.Index(p[i:], []byte{tnIAC, tnSE})
		if end < 0 {
			return p
		}
		p = append(p[:i:i], p[i+end+2:]...)
	}
}

// readTelnet reads from the client until it has received want, ignoring modem state reports.
func readTelnet(t *testing.T, c net.Conn, want string) {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var got []byte
	buf := make([]byte, 256)
	for !bytes.HasPrefix(stripModemNotify(bytes.Clone(got)), []byte(want)) {
		n, err := c.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			t.Fatalf("read %q, want %q: %v", got, want, err)
		}
	}
}

// startPTYBridge serves a pty's secondary on a loopback port and returns the pty primary and a
// connected client.
func startPTYBridge(t *testing.T, rfc2217 bool) (*os.File, net.Conn) {
	t.Helper()
	m, path := ptytest.Open(t)
	sel := cli.Selector{Path: path}
	cfg := testConfig(t, rfc2217, nil)
	opened := make(chan struct{})
	cfg.open = func(ctx context.Context, mode serial.Mode, opts *serial.Options) (device, error) {
		p, err := sel.Open(ctx, mode, opts)
		if err != nil {
			return nil, err
		}
		close(opened)
		return p, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, cfg, ln, sessionStarter(cfg)) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// OpenBSD's pty primary reads EOF until the secondary is open.
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("port not opened")
	}
	t.Cleanup(func() {
		_ = c.Close() //nolint:errcheck // test cleanup
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve = %v", err)
		}
	})
	return m, c
}

func TestPTYRaw(t *testing.T) {
	m, c := startPTYBridge(t, false)
	if _, err := c.Write([]byte("to device\xff")); err != nil {
		t.Fatal(err)
	}
	readFull(t, m, "to device\xff")
	if _, err := m.Write([]byte("to client\xff")); err != nil {
		t.Fatal(err)
	}
	readFull(t, c, "to client\xff")
}

func TestPTYRFC2217(t *testing.T) {
	m, c := startPTYBridge(t, true)
	readTelnet(t, c, "\xff\xfb\x00\xff\xfd\x00\xff\xfb\x03\xff\xfd\x03\xff\xfd\x2c")
	var req bytes.Buffer
	req.WriteString("\xff\xfb\x2c")
	req.WriteString(sb(cpSetBaudRate, 0, 0, 0x4b, 0x00))
	req.WriteString("data\xff\xff")
	if _, err := c.Write(req.Bytes()); err != nil {
		t.Fatal(err)
	}
	readTelnet(t, c, sb(cpSetBaudRate+100, 0, 0, 0x4b, 0x00))
	readFull(t, m, "data\xff")
	if _, err := m.Write([]byte("back\xff")); err != nil {
		t.Fatal(err)
	}
	readTelnet(t, c, "back\xff\xff")
}

// TestPTYChain connects a -pty bridge to a bridge serving another pty, as remserial's
// "virtual local port for a remote port" setup does, and checks that a program can close and
// reopen the linked pty.
func TestPTYChain(t *testing.T) {
	// The serving bridge's port is a pty; its primary stands in for the remote device.
	remote, path := ptytest.Open(t)
	sel := cli.Selector{Path: path}
	srvCfg := testConfig(t, false, nil)
	opened := make(chan struct{})
	srvCfg.open = func(ctx context.Context, mode serial.Mode, opts *serial.Options) (device, error) {
		p, err := sel.Open(ctx, mode, opts)
		if err != nil {
			return nil, err
		}
		close(opened)
		return p, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(srvCtx, srvCfg, ln, sessionStarter(srvCfg)) }()
	defer func() {
		srvCancel()
		if err := <-served; err != nil {
			t.Errorf("serve = %v", err)
		}
	}()

	link := filepath.Join(t.TempDir(), "remote")
	cfg := testConfig(t, false, nil)
	mode := serial.Mode{BaudRate: 9600}
	open := func(ctx context.Context) (stream, error) { return openPTY(ctx, link, mode) }
	dev, err := open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(cfg, open, dev)
	ctx, cancel := context.WithCancel(t.Context())
	go h.run(ctx)
	looped := make(chan error, 1)
	go func() {
		var d net.Dialer
		looped <- dialLoop(ctx, cfg, func(ctx context.Context) (net.Conn, error) {
			return d.DialContext(ctx, "tcp", ln.Addr().String())
		}, h.attach)
	}()
	// OpenBSD's pty primary reads EOF until the secondary is open.
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("port not opened")
	}

	for i := range 2 {
		prog, err := serial.Open(link, mode)
		if err != nil {
			t.Fatal(err)
		}
		msg := fmt.Sprint("ping ", i)
		if _, err := prog.Write([]byte(msg)); err != nil {
			t.Fatal(err)
		}
		readFull(t, remote, msg)
		msg = fmt.Sprint("pong ", i)
		if _, err := remote.Write([]byte(msg)); err != nil {
			t.Fatal(err)
		}
		readFull(t, prog, msg)
		if err := prog.Close(); err != nil {
			t.Fatal(err)
		}
	}

	cancel()
	if err := <-looped; err != nil {
		t.Errorf("dialLoop = %v", err)
	}
	<-h.done
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("link left behind: %v", err)
	}
}

func TestCheckLink(t *testing.T) {
	dir := t.TempDir()
	if err := checkLink(filepath.Join(dir, "missing")); err != nil {
		t.Errorf("missing link: %v", err)
	}

	stale := filepath.Join(dir, "stale")
	if err := os.Symlink(filepath.Join(dir, "gone"), stale); err != nil {
		t.Fatal(err)
	}
	if err := checkLink(stale); err != nil {
		t.Errorf("stale link: %v", err)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale link not removed: %v", err)
	}

	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(dir, "live")
	if err := os.Symlink(target, live); err != nil {
		t.Fatal(err)
	}
	if err := checkLink(live); err == nil {
		t.Error("live link accepted")
	}
	if err := checkLink(target); err == nil {
		t.Error("regular file accepted")
	}
}
