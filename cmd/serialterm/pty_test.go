//go:build linux || darwin || freebsd || openbsd

package main

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"samuelks.com/serial"
	"samuelks.com/serial/internal/cli"
	"samuelks.com/serial/internal/ptytest"
)

// syncBuffer is a bytes.Buffer safe for concurrent use.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// waitFor waits until s appears in b.
func waitFor(t *testing.T, b *syncBuffer, s string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(b.String(), s) {
		if time.Now().After(deadline) {
			t.Fatalf("%q never appeared in %q", s, b.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// readUntil reads from the pty master until s has arrived.
func readUntil(t *testing.T, m *os.File, s string) {
	t.Helper()
	if err := m.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var got []byte
	buf := make([]byte, 256)
	for !bytes.Contains(got, []byte(s)) {
		n, err := m.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			t.Fatalf("read %q waiting for %q: %v", got, s, err)
		}
	}
}

type termTest struct {
	master *os.File
	path   string
	in     *io.PipeWriter
	out    syncBuffer
	log    syncBuffer
	done   chan error
}

func startTerm(t *testing.T, cfg config) *termTest {
	t.Helper()
	m, path := ptytest.Open(t)
	tt := &termTest{master: m, path: path, done: make(chan error, 1)}
	inR, inW := io.Pipe()
	tt.in = inW
	cfg.sel = cli.Selector{Path: path}
	cfg.mode = serial.Mode{BaudRate: 9600}
	cfg.escape = 0x1d
	cfg.log = &tt.log
	go func() { tt.done <- run(t.Context(), cfg, inR, &tt.out) }()
	waitFor(t, &tt.out, "[connected to "+path+" at 9600 8N1; Ctrl-] ? for help]\n")
	t.Cleanup(func() { _ = inW.Close() }) //nolint:errcheck // test cleanup
	return tt
}

func (tt *termTest) typeKeys(t *testing.T, s string) {
	t.Helper()
	if _, err := tt.in.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

func (tt *termTest) wait(t *testing.T) {
	t.Helper()
	select {
	case err := <-tt.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serialterm didn't exit")
	}
}

func TestTerminal(t *testing.T) {
	tt := startTerm(t, config{omap: omapCRLF, imap: imapCR, echo: true})

	if _, err := tt.master.Write([]byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, &tt.out, "hello\n")

	tt.typeKeys(t, "hi\n")
	readUntil(t, tt.master, "hi\r\n")
	waitFor(t, &tt.out, "hello\nhi\n") // local echo

	tt.typeKeys(t, "\x1dx")
	waitFor(t, &tt.out, "[hex display on]\n")
	if _, err := tt.master.Write([]byte("AB")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, &tt.out, "00000000  41 42 ")
	tt.typeKeys(t, "\x1dx")
	waitFor(t, &tt.out, "|AB|\n[hex display off]\n")

	tt.typeKeys(t, "\x1db4800\n")
	waitFor(t, &tt.out, "[mode 4800 8N1]\n")
	// Linux and macOS ptys have no modem lines; FreeBSD and OpenBSD ptys do.
	tt.typeKeys(t, "\x1dd\x1ds")
	waitFor(t, &tt.out, "["+tt.path+" 4800 8N1, DTR ")
	if out := tt.out.String(); !strings.Contains(out, "[DTR off]\n") &&
		!strings.Contains(out, "[serial: set DTR "+tt.path+": not supported") {
		t.Errorf("no DTR result in %q", out)
	}

	tt.typeKeys(t, "\x1dq")
	tt.wait(t)

	log := tt.log.String()
	for _, want := range []string{"hello", `\[mode 4800 8N1\]`} {
		if !regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{6}\S+ ` + want + "\n").MatchString(log) {
			t.Errorf("log %q lacks a stamped %s line", log, want)
		}
	}
}

func TestTerminalHangup(t *testing.T) {
	if runtime.GOOS == "openbsd" {
		t.Skip("OpenBSD doesn't wake a pty slave's reader when the master closes")
	}
	tt := startTerm(t, config{})
	if err := tt.master.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, &tt.out, "; waiting for the port]\n")
	tt.typeKeys(t, "x\x1dq") // typing while disconnected is dropped
	tt.wait(t)
}

func TestTerminalEOF(t *testing.T) {
	tt := startTerm(t, config{})
	tt.typeKeys(t, "bye\n")
	if err := tt.in.Close(); err != nil {
		t.Fatal(err)
	}
	readUntil(t, tt.master, "bye\r")
	tt.wait(t)
}
