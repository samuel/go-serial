package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"

	"samuelks.com/serial/internal/cli"
)

// stream is a device the hub passes data to and from: a serial port or a pty.
type stream interface {
	io.ReadWriteCloser
	Name() string
}

// clientQueue is how many bytes from the device a hub client may fall behind before it's
// dropped.
const clientQueue = 1 << 20

// hub keeps one device open for the whole run and passes raw data between it and any number
// of clients: what the device sends goes to every client, and what a client sends goes to the
// device. Data the device sends while no client is connected is discarded.
type hub struct {
	cfg  *config
	open func(ctx context.Context) (stream, error)
	log  *slog.Logger
	done chan struct{}

	wmu sync.Mutex // serializes writes to the device

	mu      sync.Mutex
	dev     stream        // nil while the device is gone
	opened  chan struct{} // closed when dev is set
	clients map[*hubClient]struct{}
}

type hubClient struct {
	cancel context.CancelFunc
	log    *slog.Logger
	ready  chan struct{} // signaled when out has data

	mu     sync.Mutex
	out    [][]byte
	queued int // bytes in out
}

// queue adds p to the client's output. It returns false if that would put the client more than
// clientQueue bytes behind.
func (c *hubClient) queue(p []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.queued+len(p) > clientQueue {
		return false
	}
	c.out = append(c.out, p)
	c.queued += len(p)
	select {
	case c.ready <- struct{}{}:
	default:
	}
	return true
}

// take removes and returns the queued output.
func (c *hubClient) take() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.out
	c.out, c.queued = nil, 0
	return out
}

// newHub returns a hub that opens its device with open. If dev isn't nil, the hub uses it first.
func newHub(cfg *config, open func(ctx context.Context) (stream, error), dev stream) *hub {
	h := &hub{
		cfg:     cfg,
		open:    open,
		log:     cfg.log,
		done:    make(chan struct{}),
		opened:  make(chan struct{}),
		clients: make(map[*hubClient]struct{}),
	}
	h.dev = dev
	if dev != nil {
		close(h.opened)
	}
	return h
}

// run reads from the device until ctx ends, reopening it when it goes away. It closes the
// device before it returns.
func (h *hub) run(ctx context.Context) {
	defer close(h.done)
	h.mu.Lock()
	dev := h.dev
	h.mu.Unlock()
	for {
		if dev == nil {
			var err error
			dev, err = cli.Retry(ctx, h.cfg.retry, func() (stream, error) { return h.open(ctx) }, func(err error) {
				h.log.Warn("can't open port", "err", err)
			})
			if err != nil {
				return
			}
			h.mu.Lock()
			h.dev = dev
			close(h.opened)
			h.mu.Unlock()
		}
		h.log.Info("port open", "path", dev.Name())
		stop := context.AfterFunc(ctx, func() {
			_ = dev.Close() //nolint:errcheck // unblocks the read
		})
		err := h.pump(dev)
		h.mu.Lock()
		h.dev = nil
		h.opened = make(chan struct{})
		h.mu.Unlock()
		if stop() {
			_ = dev.Close() //nolint:errcheck // already failed
		}
		if ctx.Err() != nil {
			return
		}
		h.log.Warn("port lost", "err", err)
		dev = nil
	}
}

// pump copies from the device to the clients until a read fails.
func (h *hub) pump(dev stream) error {
	for {
		buf := make([]byte, 4096)
		n, err := dev.Read(buf)
		if n > 0 {
			h.broadcast(buf[:n])
		}
		if err != nil {
			return err
		}
	}
}

// broadcast queues p for every client, dropping a client whose queue is full.
func (h *hub) broadcast(p []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if !c.queue(p) {
			c.log.Warn("dropping client: it isn't keeping up")
			c.cancel()
			delete(h.clients, c)
		}
	}
}

// write writes client data to the device, waiting while the device is gone. A write error is
// left for the device's read to find.
func (h *hub) write(ctx context.Context, p []byte) {
	for {
		h.mu.Lock()
		dev, opened := h.dev, h.opened
		h.mu.Unlock()
		if dev != nil {
			h.wmu.Lock()
			_, _ = dev.Write(p) //nolint:errcheck // see above
			h.wmu.Unlock()
			return
		}
		select {
		case <-opened:
		case <-ctx.Done():
			return
		}
	}
}

// attach serves conn until the client leaves or ctx ends.
func (h *hub) attach(ctx context.Context, conn net.Conn) *link {
	ctx, cancel := context.WithCancel(ctx)
	c := &hubClient{
		cancel: cancel,
		ready:  make(chan struct{}, 1),
		log:    h.log.With("client", conn.RemoteAddr().String()),
	}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		stop := context.AfterFunc(ctx, func() {
			_ = conn.Close() //nolint:errcheck // unblocks the read and write
		})
		defer stop()
		c.log.Info("client connected")
		var wg sync.WaitGroup
		wg.Go(func() {
			for {
				select {
				case <-c.ready:
				case <-ctx.Done():
					return
				}
				bufs := net.Buffers(c.take())
				if _, err := bufs.WriteTo(conn); err != nil {
					cancel()
					return
				}
			}
		})
		var err error
		buf := make([]byte, 4096)
		for {
			var n int
			n, err = conn.Read(buf)
			if n > 0 {
				h.write(ctx, buf[:n])
			}
			if err != nil {
				break
			}
		}
		if err == io.EOF || ctx.Err() != nil {
			err = nil
		}
		cancel()
		wg.Wait()
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
		c.log.Info("client disconnected", "err", err)
	}()
	return &link{cancel: cancel, done: done}
}
