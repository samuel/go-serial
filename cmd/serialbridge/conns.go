package main

import (
	"context"
	"errors"
	"net"
	"slices"
	"time"

	"samuelks.com/serial/internal/cli"
)

// A link is a running client connection.
type link struct {
	cancel context.CancelFunc
	done   <-chan struct{}
}

func (l *link) ended() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// starter starts serving a connection.
type starter func(ctx context.Context, conn net.Conn) *link

// sessionStarter serves conn with a session that owns the port.
func sessionStarter(cfg *config) starter {
	return func(ctx context.Context, conn net.Conn) *link {
		s := newSession(ctx, cfg, conn)
		go s.run()
		return &link{cancel: s.cancel, done: s.done}
	}
}

// What to do with a client that connects while the limit is reached.
type secondPolicy int

const (
	secondReject secondPolicy = iota
	secondReplace
	secondShare // serve clients together, up to config.max
)

// limit returns the most clients served at once, or 0 for no limit.
func (cfg *config) limit() int {
	if cfg.second == secondShare {
		return cfg.max
	}
	return 1
}

// serve accepts clients on ln until ctx ends, then closes ln and waits for the clients.
func serve(ctx context.Context, cfg *config, ln net.Listener, start starter) error {
	stop := context.AfterFunc(ctx, func() {
		_ = ln.Close() //nolint:errcheck // unblocks Accept
	})
	defer stop()
	var active []*link
	defer func() {
		for _, l := range active {
			l.cancel()
		}
		for _, l := range active {
			<-l.done
		}
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		active = slices.DeleteFunc(active, (*link).ended)
		if limit := cfg.limit(); limit > 0 && len(active) >= limit {
			if cfg.second != secondReplace {
				cfg.log.Warn("rejected client: too many clients", "client", conn.RemoteAddr().String())
				_ = conn.Close() //nolint:errcheck // rejecting it
				continue
			}
			cfg.log.Info("replacing client", "client", conn.RemoteAddr().String())
			for _, l := range active {
				l.cancel()
				<-l.done
			}
			active = nil
		}
		active = append(active, start(ctx, conn))
	}
}

// dialLoop connects with dial and serves the connection, then connects again when it ends,
// until ctx ends. A failed connect is retried every cfg.retry.
func dialLoop(ctx context.Context, cfg *config, dial func(context.Context) (net.Conn, error), start starter) error {
	for {
		conn, err := cli.Retry(ctx, cfg.retry, func() (net.Conn, error) { return dial(ctx) }, func(err error) {
			cfg.log.Warn("can't connect", "err", err)
		})
		if err != nil {
			return nil // ctx ended
		}
		cfg.log.Info("connected", "server", conn.RemoteAddr().String())
		<-start(ctx, conn).done
		// Wait before reconnecting, so a server that closes at once isn't dialed in a loop.
		t := time.NewTimer(cfg.retry)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
	}
}
