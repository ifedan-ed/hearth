// Package imapjmap lets an IMAP and SMTP mailbox (Gmail, Outlook,
// Dovecot, any IMAP server) appear to Hearth as a JMAP account: Conn
// implements jmap.Conn and answers the JMAP requests the web app, the
// timed jobs and the indexer send, from IMAP for reading and filing and
// SMTP for sending.
//
// Why a JMAP front instead of a second, IMAP-shaped API: everything above
// this package (the mail screens ported from Tidings, snooze, send later,
// invitations, search by meaning) speaks JMAP once and works for every
// kind of server. The cost of translation is paid here, in one place,
// with the cache that makes IMAP fast enough for it.
//
// Shape of the work:
//   - config.go   what an account is (servers, sign-in, identities)
//   - conn.go     the Conn: connections, the request loop, the session
//   - guard.go    what a server may send at most
//   - request.go  result references and creation ids (RFC 8620 3.7, 5.3)
//   - ids.go      how mailboxes, emails, threads and blobs are named
//   - folders.go  Mailbox/get and /set, roles from SPECIAL-USE and names
//   - cache.go    per-folder headers and flags, kept current; the change log
//   - threads.go  conversations from Message-ID, In-Reply-To, References
//   - query.go    Email/query: filters, sorting, collapsing threads
//   - get.go      Email/get, Thread/get, Identity/get
//   - parse.go    a message as RFC 8621 body parts and values
//   - build.go    a message from an Email/set create
//   - set.go      Email/set, Email/import
//   - submit.go   EmailSubmission/set over SMTP
//   - blobs.go    uploads and downloads
//   - watch.go    IDLE and the folder sweep
//   - sieve.go    rules and out of office over ManageSieve (optional)
package imapjmap

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"hearth/internal/netguard"
)

// Security is how a connection is protected.
type Security string

const (
	// TLS: TLS from the first byte (IMAP 993, SMTP 465).
	TLS Security = "tls"
	// StartTLS: plain first, then STARTTLS, which must be offered (IMAP 143,
	// SMTP 587).
	StartTLS Security = "starttls"
	// None: no encryption. Allowed only with AllowPrivate (a test server on
	// this machine); a password never crosses a network in the clear.
	None Security = "none"
)

// TokenFunc returns an OAuth access token for XOAUTH2; refresh asks for a
// new one because the server refused the last.
type TokenFunc func(ctx context.Context, refresh bool) (string, error)

// Auth is how one server is signed in to: a password (or app password),
// or an OAuth token (XOAUTH2, Gmail and Microsoft). Exactly one is set.
type Auth struct {
	Username string
	Password string
	Token    TokenFunc
}

// Server is one IMAP, SMTP or ManageSieve server.
type Server struct {
	Host     string
	Port     int
	Security Security
	Auth     Auth
}

func (s Server) addr() string { return fmt.Sprintf("%s:%d", s.Host, s.Port) }

// Identity is one address the account sends as.
type Identity struct {
	Name          string
	Email         string
	TextSignature string
	HTMLSignature string
}

// Config is one account.
type Config struct {
	// Name is the account's name as JMAP shows it (usually its address).
	Name string
	IMAP Server
	SMTP Server
	// Sieve, when its Host is set, is a ManageSieve server (RFC 5804) for
	// rules and out of office; without it those settings are not offered.
	Sieve Server
	// Identities the account sends as; the first is the default.
	Identities []Identity
	// SentByServer: the server files a copy of what is sent through its
	// SMTP by itself (Gmail, Outlook.com). Hearth then files none, so Sent
	// never holds two copies.
	SentByServer bool
	// AllowPrivate lets connections reach loopback and private addresses,
	// and allows Security None: tests on one machine only.
	AllowPrivate bool
	// PrivateHosts are the mail servers the administrator listed on the
	// organisation's own network (MAIL_PRIVATE_SERVERS): a server named
	// exactly so is connected to wherever it is. Every other one must be
	// on the open internet.
	PrivateHosts []string
	// Timeout bounds one network operation; default 60 s.
	Timeout time.Duration
	// MaxUpload bounds one upload and one message; default 25 MB, what
	// most providers accept.
	MaxUpload int64
	// TLS, when set, is the base TLS configuration (its ServerName is
	// filled in per server). Tests only: it lets a test trust a throwaway
	// server's own certificate. Nil checks certificates as usual.
	TLS *tls.Config
}

// tlsFor is the TLS configuration for one server.
func (c Config) tlsFor(host string) *tls.Config {
	if c.TLS != nil {
		t := c.TLS.Clone()
		t.ServerName = host
		return t
	}
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
}

// BlobStore keeps uploaded blobs (attachments being composed, a message
// to import) until they are used. The keys are this package's; values are
// the raw bytes. Hearth gives a Valkey-backed store so every instance
// sees the same uploads; MemoryBlobs serves tests.
type BlobStore interface {
	Put(ctx context.Context, key string, data []byte, ttl time.Duration) error
	// Get returns ErrBlobNotFound for an unknown or expired key.
	Get(ctx context.Context, key string) ([]byte, error)
}

// ErrBlobNotFound is BlobStore.Get's answer for a missing blob.
var ErrBlobNotFound = errors.New("blob not found")

// MemoryBlobs is a BlobStore in this process's memory.
type MemoryBlobs struct {
	mu sync.Mutex
	m  map[string]memBlob
}

type memBlob struct {
	data    []byte
	expires time.Time
}

// Put stores a blob.
func (b *MemoryBlobs) Put(_ context.Context, key string, data []byte, ttl time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]memBlob{}
	}
	b.m[key] = memBlob{data: data, expires: time.Now().Add(ttl)}
	return nil
}

// Get returns a stored blob.
func (b *MemoryBlobs) Get(_ context.Context, key string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.m[key]
	if !ok || time.Now().After(v.expires) {
		delete(b.m, key)
		return nil, ErrBlobNotFound
	}
	return v.data, nil
}

// validate checks a config before anything connects.
func (c *Config) validate() error {
	for _, s := range []struct {
		name string
		srv  Server
		need bool
	}{{"IMAP", c.IMAP, true}, {"SMTP", c.SMTP, true}, {"ManageSieve", c.Sieve, false}} {
		if s.srv.Host == "" {
			if s.need {
				return fmt.Errorf("imapjmap: no %s server", s.name)
			}
			continue
		}
		if s.srv.Port <= 0 {
			return fmt.Errorf("imapjmap: no %s port", s.name)
		}
		switch s.srv.Security {
		case TLS, StartTLS:
		case None:
			if !c.AllowPrivate {
				return fmt.Errorf("imapjmap: %s without TLS is allowed for test servers only", s.name)
			}
		default:
			return fmt.Errorf("imapjmap: %s security %q", s.name, s.srv.Security)
		}
		if (s.srv.Auth.Password == "") == (s.srv.Auth.Token == nil) {
			return fmt.Errorf("imapjmap: %s needs a password or a token", s.name)
		}
	}
	if len(c.Identities) == 0 {
		return errors.New("imapjmap: no identity to send as")
	}
	if c.Timeout <= 0 {
		c.Timeout = 60 * time.Second
	}
	if c.MaxUpload <= 0 {
		c.MaxUpload = 25 << 20
	}
	if c.Name == "" {
		c.Name = c.Identities[0].Email
	}
	return nil
}

// dial connects to one of the account's servers: on the open internet,
// or one of PrivateHosts (netguard.DialerWithHosts).
func (c Config) dial(ctx context.Context, addr string) (net.Conn, error) {
	return netguard.DialerWithHosts(15*time.Second, c.AllowPrivate, c.PrivateHosts)(ctx, "tcp", addr)
}
