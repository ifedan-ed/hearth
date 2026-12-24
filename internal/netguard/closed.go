package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"syscall"
	"time"
)

// Closing every way out (docs/look-back.md): a copy made for looking back
// calls nobody. The switch is the process's own and is asked at every
// connection by the one function all of Hearth's dialling goes through
// (Guarded). TestEveryWayOutIsGuarded (guarded_test.go) reads the source
// and fails for a dialer, a transport or a program started another way.

// ErrClosed is the refusal of every outgoing connection once Close was
// called.
var ErrClosed = errors.New("a copy for looking back makes no outgoing connections")

var closed atomic.Bool

// Closed reports whether outgoing connections are closed.
func Closed() bool { return closed.Load() }

// Close refuses every outgoing connection and every name lookup from now
// on. The program calls it once, at its start, after the database and
// Valkey are connected: they look names up through the resolver they were
// opened with. The returned function opens the ways again (tests).
func Close() (reopen func()) {
	resolver := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, ErrClosed }}
	closed.Store(true)
	return func() {
		closed.Store(false)
		net.DefaultResolver = resolver
	}
}

// Guarded is d refusing to connect while outgoing connections are closed;
// a check d has of its own is asked after.
func Guarded(d *net.Dialer) *net.Dialer {
	own := d.Control
	d.Control = func(network, address string, c syscall.RawConn) error {
		if closed.Load() {
			return ErrClosed
		}
		if own != nil {
			return own(network, address, c)
		}
		return nil
	}
	return d
}

// Dialer is a guarded dialer for the services the deployment names, which
// may be on any network. An address a person names goes through
// InternetDialer.
func Dialer(timeout time.Duration) *net.Dialer {
	return Guarded(&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second})
}

// The standard transport, which every http.Client without one of its own
// uses, dials through the guard too: the same dialer as Go's own
// otherwise.
func init() {
	http.DefaultTransport.(*http.Transport).DialContext = Dialer(30 * time.Second).DialContext
}
