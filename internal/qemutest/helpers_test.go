//go:build qemu && (linux || freebsd || openbsd)

package qemutest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"samuelks.com/serial"
)

// scenario skips the test unless run-qemu-tests.sh is running the named scenario.
func scenario(t *testing.T, name string) {
	t.Helper()
	if got := os.Getenv("SERIAL_QEMU_SCENARIO"); got != name {
		t.Skipf("needs scenario %q (SERIAL_QEMU_SCENARIO=%q)", name, got)
	}
}

// needPorts returns the scenario's UARTs, failing unless there are n.
func needPorts(t *testing.T, n int) []string {
	t.Helper()
	ports := uartPorts(t)
	if len(ports) != n {
		t.Fatalf("found UARTs %v, want %d", ports, n)
	}
	return ports
}

// open opens a port, closed when the test ends.
func open(t *testing.T, path string, m serial.Mode) *serial.Port {
	t.Helper()
	p, err := serial.Open(path, m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() }) //nolint:errcheck // test cleanup
	return p
}

// pattern returns n bytes cycling through every byte value.
func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

// readN reads exactly n bytes from p within d.
func readN(t *testing.T, p *serial.Port, n int, d time.Duration) []byte {
	t.Helper()
	if err := p.SetReadDeadline(time.Now().Add(d)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, n)
	m, err := io.ReadFull(p, got)
	if err != nil {
		t.Fatalf("read %d of %d bytes: %v", m, n, err)
	}
	return got
}

// chunkSize is how much roundTrip sends before reading it back. QEMU's serial chardevs have no
// flow control, so a guest that reads slower than it writes (TCG emulation, or a slow baud rate
// on the 16550) loses data once the host's socket buffer fills; small chunks stay under that.
const chunkSize = 1024

// roundTrip writes data to w and checks that r receives it, a chunk at a time. QEMU's 16550
// doesn't model the baud rate's timing, so a chunk arrives at once, and FreeBSD's tty input
// queue holds only about rate/5 bytes; chunks stay under rate/10.
func roundTrip(t *testing.T, w, r *serial.Port, data []byte, d time.Duration) {
	t.Helper()
	size := min(chunkSize, max(r.Mode().BaudRate/10, 1))
	for off := 0; off < len(data); off += size {
		chunk := data[off:min(off+size, len(data))]
		if _, err := w.Write(chunk); err != nil {
			t.Fatalf("write: %v", err)
		}
		got := readN(t, r, len(chunk), d)
		if !bytes.Equal(got, chunk) {
			i := 0
			for i < len(got) && got[i] == chunk[i] {
				i++
			}
			t.Fatalf("received data differs at byte %d of %d: got % x, want % x",
				off+i, len(data), got[i:min(i+16, len(got))], chunk[i:min(i+16, len(chunk))])
		}
	}
}

// expectQuiet checks that nothing arrives on p for d.
func expectQuiet(t *testing.T, p *serial.Port, d time.Duration) {
	t.Helper()
	if err := p.SetReadDeadline(time.Now().Add(d)); err != nil {
		t.Fatal(err)
	}
	n, err := p.Read(make([]byte, 64))
	if n > 0 || !os.IsTimeout(err) {
		t.Fatalf("Read = %d, %v; want a timeout with no data", n, err)
	}
}

// qmp asks the qemu-test host to send a QMP command to QEMU. The channel is one-way, so callers
// wait for the effect.
func qmp(t *testing.T, command string, args map[string]any) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"execute": command, "arguments": args})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("[QMP]%s\n", b)
}

// waitFor polls cond until it is true or d passes.
func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
