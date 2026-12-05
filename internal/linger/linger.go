// Package linger keeps a closed TCP connection's last bytes from being
// lost when the process stops.
//
// When an HTTP handler returns, its last bytes are not with the client
// yet: they sit in the kernel's send buffer, which Linux grows up to
// tcp_wmem's maximum (4 MB by default, more where it is raised), and
// leave at the rate the reader takes them. http.Server then closes the
// socket, and Shutdown returns as soon as the last handler has. Closing
// is harmless while the process lives on (the kernel goes on sending for
// a socket nobody holds), but a process in a container is its network:
// when it exits, Docker and Kubernetes remove the container's interface,
// and whatever the kernel still held for the peer can no longer leave.
// A slow reader (a phone, or a proxy that reads only as fast as its own
// client) gets a response short by its tail and a connection that hangs
// until it times out: 66,427,314 of 67,108,864 bytes at 4 MB/s on a web
// pod deleted mid-download, 12.5 MB short through a Compose port.
//
// So the process, and the socket, stay until the peer has the bytes.
// Close does not close: it shuts down the write side, which queues a FIN
// behind the data, keeps the socket and reads (discarding) until the
// peer closes its side too. Wait, called last in the stop, holds the
// process until every socket closed that way is done, or until its
// deadline.
//
// The peer's EOF is the test because it is the only one that holds
// end to end. A peer closes once it has read our FIN, which comes after
// every byte; a proxy in front (Docker's port proxy, an ingress, Caddy)
// passes the FIN on only after the bytes before it, and closes towards
// us once its own side has closed. Docker's port proxy for a published
// port stops with the container, so the bytes it holds are lost as well:
// stopping as soon as our send queue was acknowledged (SIOCOUTQ 0) still
// left a download 646,001 bytes short through 127.0.0.1:<port>, where
// waiting for the EOF lost none. Reading also drains what the peer still
// sends, since closing with unread input answers with a reset.
//
// Why not the alternatives:
//   - SO_LINGER makes close(2) block until the data is acknowledged
//     (too early, as above), Linux does not linger for a process that is
//     exiting, and http.Server closes idle connections one after another
//     under its lock, so each linger would hold up the rest.
//   - A fixed pause before exiting waits too long for a fast reader and
//     too little for a slow one.
//
// Outside a stop (an idle connection closed after its timeout) the
// peer's FIN comes back within a round trip, so a socket is held for
// that long, and at most for the bound given to Wrap.
package linger

import (
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// Listener hands out connections whose Close waits for the peer, and
// keeps account of the ones still waiting, for Wait.
type Listener struct {
	net.Listener
	// max bounds how long a closed connection is held for its peer.
	max time.Duration

	mu   sync.Mutex
	held map[*conn]struct{}
	// empty, while someone waits, is closed when held empties.
	empty chan struct{}
	// expired counts the connections let go at their bound with the
	// peer still open: as cut as those Wait closes.
	expired int
}

// Wrap returns ln with lingering closes, each held at most max for the
// peer to read what was sent and close its side.
func Wrap(ln net.Listener, max time.Duration) *Listener {
	return &Listener{Listener: ln, max: max, held: map[*conn]struct{}{}}
}

// Accept wraps each TCP connection. Anything else (a Unix socket, which
// has no network to lose) is handed out as it is.
func (l *Listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return c, nil
	}
	return &conn{TCPConn: tc, l: l}, nil
}

// Wait returns once every connection closed so far has been closed by
// its peer too, or at deadline, when it closes those still held and
// returns how many they were, with those that reached their own bound
// meanwhile. Call it after the HTTP server's Shutdown,
// just before the process ends.
func (l *Listener) Wait(deadline time.Time) (cut int) {
	l.mu.Lock()
	expired := l.expired
	defer func() {
		l.mu.Lock()
		cut += l.expired - expired
		l.mu.Unlock()
	}()
	if len(l.held) == 0 {
		l.mu.Unlock()
		return 0
	}
	if l.empty == nil {
		l.empty = make(chan struct{})
	}
	empty := l.empty
	l.mu.Unlock()

	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-empty:
		return 0
	case <-timer.C:
	}
	l.mu.Lock()
	stuck := make([]*conn, 0, len(l.held))
	for c := range l.held {
		stuck = append(stuck, c)
	}
	l.mu.Unlock()
	for _, c := range stuck {
		c.finish(false)
	}
	return len(stuck)
}

// release forgets c once its socket is closed; expired says it was let
// go at its bound, the peer still open.
func (l *Listener) release(c *conn, expired bool) {
	l.mu.Lock()
	delete(l.held, c)
	if expired {
		l.expired++
	}
	if len(l.held) == 0 && l.empty != nil {
		close(l.empty)
		l.empty = nil
	}
	l.mu.Unlock()
}

// conn is a TCP connection whose Close waits for the peer. It embeds
// *net.TCPConn, not net.Conn, so that http.Server still finds ReadFrom
// (a file sent with sendfile, without a copy through the process) and
// CloseWrite.
type conn struct {
	*net.TCPConn
	l      *Listener
	closed sync.Once
	ended  sync.Once
}

// Close sends a FIN after the data already written and returns at once;
// the socket itself is closed when the peer has closed its side, or
// after the listener's bound, or by Wait at its deadline (see the
// package comment).
func (c *conn) Close() error {
	err := net.ErrClosed
	c.closed.Do(func() {
		err = nil
		c.l.mu.Lock()
		c.l.held[c] = struct{}{}
		c.l.mu.Unlock()
		if c.CloseWrite() != nil {
			// Already reset or never connected: nothing left to send.
			c.finish(false)
			return
		}
		go func() {
			// Whatever the peer still sends is read and dropped (see the
			// package comment); the read ends at its EOF, at the bound,
			// or when Wait closes the socket.
			until := time.Now().Add(c.l.max)
			var err error
			for {
				_ = c.SetReadDeadline(until)
				_, err = io.Copy(io.Discard, c.TCPConn)
				// net/http sets a deadline in the past on a request it
				// ends after the server's Close (finishRequest's
				// abortPendingRead): not ours, so read on until ours.
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Now().Before(until) {
					continue
				}
				break
			}
			var ne net.Error
			c.finish(errors.As(err, &ne) && ne.Timeout())
		}()
	})
	return err
}

// finish closes the socket, once, and tells the listener (expired: at
// the bound, the peer still open).
func (c *conn) finish(expired bool) {
	c.ended.Do(func() {
		_ = c.TCPConn.Close()
		c.l.release(c, expired)
	})
}
