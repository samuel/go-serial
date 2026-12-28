package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"samuelks.com/serial"
)

// stream hands out fake devices to a hub, one per open.
func (ds devices) stream(context.Context) (stream, error) {
	select {
	case d := <-ds:
		return d, nil
	default:
		return nil, serial.ErrNotFound
	}
}

func startHub(t *testing.T, cfg *config, ds devices) *hub {
	h := newHub(cfg, ds.stream, nil)
	ctx, cancel := context.WithCancel(t.Context())
	go h.run(ctx)
	t.Cleanup(func() {
		cancel()
		<-h.done
	})
	return h
}

func (h *hub) device() stream {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dev
}

func TestServeShare(t *testing.T) {
	dev := newFakeDev()
	ds := make(devices, 1)
	ds <- dev
	cfg := testConfig(t, false, ds)
	cfg.second, cfg.max = secondShare, 2
	h := startHub(t, cfg, ds)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, cfg, ln, h.attach) }()

	dial := func() net.Conn {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() }) //nolint:errcheck // test cleanup
		return c
	}
	c1, c2 := dial(), dial()
	// Data from each client reaches the device, which also shows both are attached.
	if _, err := c1.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "first client", func() bool { return dev.getWritten() == "a" })
	if _, err := c2.Write([]byte("b")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "second client", func() bool { return dev.getWritten() == "ab" })

	dev.read <- []byte("to all")
	readFull(t, c1, "to all")
	readFull(t, c2, "to all")

	// A third client is over -max.
	c3 := dial()
	if err := c3.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := c3.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("third client read = %d, %v; want EOF", n, err)
	}

	// A client leaving doesn't affect the others.
	if err := c1.Close(); err != nil {
		t.Fatal(err)
	}
	dev.read <- []byte("rest")
	readFull(t, c2, "rest")

	cancel()
	if err := <-served; err != nil {
		t.Errorf("serve = %v", err)
	}
}

func TestHubSlowClient(t *testing.T) {
	dev := newFakeDev()
	ds := make(devices, 1)
	ds <- dev
	h := startHub(t, testConfig(t, false, ds), ds)
	eventually(t, "open", func() bool { return h.device() != nil })

	slowServer, slow := net.Pipe()
	defer slow.Close() //nolint:errcheck // test cleanup
	fastServer, fast := net.Pipe()
	defer fast.Close() //nolint:errcheck // test cleanup
	var got syncBuffer
	go func() { _, _ = io.Copy(&got, fast) }() //nolint:errcheck // ends when the pipe closes
	slowLink := h.attach(t.Context(), slowServer)
	fastLink := h.attach(t.Context(), fastServer)

	// The slow client never reads: its writer blocks on the first chunk, and its queue fills.
	// The fast one receives each chunk before the next is sent.
	chunk := bytes.Repeat([]byte("x"), 4096) // one hub read
	var sent int
	for sent <= clientQueue+len(chunk) {
		dev.read <- chunk
		sent += len(chunk)
		eventually(t, "fast client data", func() bool { return len(got.Bytes()) == sent })
	}
	select {
	case <-slowLink.done:
	case <-time.After(5 * time.Second):
		t.Fatal("slow client not dropped")
	}
	if err := fast.Close(); err != nil {
		t.Fatal(err)
	}
	<-fastLink.done
}

func TestHubReopen(t *testing.T) {
	dev1, dev2 := newFakeDev(), newFakeDev()
	ds := make(devices, 1)
	ds <- dev1
	h := startHub(t, testConfig(t, false, ds), ds)
	server, client := net.Pipe()
	defer client.Close() //nolint:errcheck // test cleanup
	l := h.attach(t.Context(), server)

	if _, err := client.Write([]byte("one")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "write", func() bool { return dev1.getWritten() == "one" })
	close(dev1.gone)
	eventually(t, "device gone", func() bool { return h.device() == nil })
	<-dev1.closed
	// Data sent while the device is gone waits for it.
	if _, err := client.Write([]byte("held")); err != nil {
		t.Fatal(err)
	}
	ds <- dev2
	eventually(t, "reopen", func() bool { return dev2.getWritten() == "held" })
	dev2.read <- []byte("back")
	readFull(t, client, "back")

	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	<-l.done
}

func TestDialLoop(t *testing.T) {
	dev1, dev2 := newFakeDev(), newFakeDev()
	ds := make(devices, 2)
	ds <- dev1
	ds <- dev2
	cfg := testConfig(t, false, ds)
	servers := make(chan net.Conn)
	var dials atomic.Int32
	dial := func(ctx context.Context) (net.Conn, error) {
		// Every other connect fails, so each reconnect retries once.
		if dials.Add(1)%2 == 1 {
			return nil, errors.New("connection refused")
		}
		c, s := net.Pipe()
		select {
		case servers <- s:
			return c, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	looped := make(chan error, 1)
	go func() { looped <- dialLoop(ctx, cfg, dial, sessionStarter(cfg)) }()

	for i, dev := range []*fakeDev{dev1, dev2} {
		srv := <-servers
		if _, err := srv.Write([]byte("to device")); err != nil {
			t.Fatal(err)
		}
		eventually(t, "write", func() bool { return dev.getWritten() == "to device" })
		dev.read <- []byte("to server")
		readFull(t, srv, "to server")
		if i == 0 {
			// The server hanging up ends the session and closes the port; the bridge reconnects.
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
			<-dev.closed
		}
	}
	cancel()
	if err := <-looped; err != nil {
		t.Errorf("dialLoop = %v", err)
	}
	if n := dials.Load(); n != 4 {
		t.Errorf("%d dials, want 4", n)
	}
	<-dev2.closed
}

// TestDialRFC2217 checks that a bridge that connects out still speaks RFC 2217 as the server.
func TestDialRFC2217(t *testing.T) {
	dev := newFakeDev()
	dev.statusErr = serial.ErrUnsupported
	ds := make(devices, 1)
	ds <- dev
	cfg := testConfig(t, true, ds)
	c, s := net.Pipe()
	var once atomic.Bool
	dial := func(ctx context.Context) (net.Conn, error) {
		if once.Swap(true) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return c, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	looped := make(chan error, 1)
	go func() { looped <- dialLoop(ctx, cfg, dial, sessionStarter(cfg)) }()
	want := "\xff\xfb\x00\xff\xfd\x00\xff\xfb\x03\xff\xfd\x03\xff\xfd\x2c"
	if err := s.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	buf := make([]byte, 64)
	for !strings.HasPrefix(got.String(), want) {
		n, err := s.Read(buf)
		got.Write(buf[:n])
		if err != nil {
			t.Fatalf("read %q: %v", got.Bytes(), err)
		}
	}
	cancel()
	if err := <-looped; err != nil {
		t.Errorf("dialLoop = %v", err)
	}
}
