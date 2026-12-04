//go:build linux || darwin || freebsd || openbsd

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
	"samuelks.com/serial/internal/ptytest"
)

type deadlineReader interface {
	io.Reader
	SetReadDeadline(time.Time) error
}

// readFull reads len(want) bytes from r and checks them.
func readFull(t *testing.T, r deadlineReader, want string) {
	t.Helper()
	if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil {
		t.Fatalf("read %q: %v", got, err)
	}
	if string(got) != want {
		t.Fatalf("read %q, want %q", got, want)
	}
}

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

// startPTYBridge serves a pty's slave on a loopback port and returns the pty master and a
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
	go func() { served <- serve(ctx, cfg, ln) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// OpenBSD's pty master reads EOF until the slave is open.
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
