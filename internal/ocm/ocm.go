// Package ocm is how this Hearth and other servers know each other,
// after Open Cloud Mesh (the IETF draft draft-ietf-ocm-open-cloud-mesh-08,
// OCM-API 1.5): the discovery document each server publishes, requests
// signed with HTTP Message Signatures (RFC 9421), and the list of
// connected servers an administrator keeps. What is said between servers
// (shares: internal/shares) is built on it.
//
// A request between servers is proven like this. Every server publishes
// its public keys at the address its discovery document names (jwksUri).
// The server that sends signs the method, the whole address, a digest of
// the body and its length, with the time. The server that receives knows
// from the request whom it claims to come from, reads that server's keys
// itself, over https at that server's own address, and checks the
// signature with them. Nothing is copied by hand, and no secret passes.
package ocm

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/fault"
	"hearth/internal/netguard"
)

// Config is what the Service is built from.
type Config struct {
	Pool *pgxpool.Pool
	Log  *slog.Logger
	// Origin is this server's address (https://cloud.example.org).
	Origin    string
	MasterKey []byte
	// Enabled: this server talks to others at all (FEDERATION).
	Enabled bool
	// AllowInsecure lets it use http and private addresses: for tests on
	// one machine only, never on a real server (a share to user@10.0.0.5
	// would otherwise make Hearth call into its own network).
	AllowInsecure bool
	// Talk: people here chat with those of other servers (internal/talk).
	Talk bool
	// Calls says whether it has calls that others can take part in.
	Calls bool
}

// Service is this server among the others.
type Service struct {
	pool     *pgxpool.Pool
	log      *slog.Logger
	origin   string
	enabled  bool
	insecure bool
	talk     bool
	calls    bool
	http     *http.Client
	// key signs this server's requests. It is made from the master key,
	// so it is stored nowhere; kid is its name, which changes with it.
	key ed25519.PrivateKey
	kid string

	mu    sync.Mutex
	known map[string]peer
	// none holds the addresses that spoke no Open Cloud Mesh, and when
	// (Speaks).
	none map[string]time.Time
}

// New makes the Service.
func New(c Config) *Service {
	m := hmac.New(sha256.New, c.MasterKey)
	m.Write([]byte("ocm-signature"))
	s := &Service{pool: c.Pool, log: c.Log, origin: strings.TrimRight(c.Origin, "/"), enabled: c.Enabled, insecure: c.AllowInsecure, talk: c.Talk, calls: c.Calls,
		http: newClient(c.AllowInsecure), key: ed25519.NewKeyFromSeed(m.Sum(nil)), known: map[string]peer{}, none: map[string]time.Time{}}
	sum := sha256.Sum256(s.key.Public().(ed25519.PublicKey))
	_, host, _ := strings.Cut(s.origin, "://")
	s.kid = host + "#" + hex.EncodeToString(sum[:8])
	return s
}

// Enabled says whether this server talks to others.
func (s *Service) Enabled() bool { return s.enabled }

// HTTP is the client for other servers, behind the address guard.
func (s *Service) HTTP() *http.Client { return s.http }

// newClient makes the client for other servers. Unless insecure is set,
// it reaches addresses on the open internet only (netguard.Internet),
// judged after resolving: a share to user@10.0.0.5, or to a name on the
// private network, must not make this server call into its own network.
func newClient(insecure bool) *http.Client {
	d := netguard.InternetDialer(10*time.Second, insecure)
	tr := &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConnsPerHost: 4}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || (!insecure && req.URL.Scheme != "https") {
			return errors.New("federation: redirect refused")
		}
		return nil
	}}
}

// CloudID is a person on a server: user@server (server may carry a scheme
// and a port).
type CloudID struct {
	User   string
	Server string // host[:port][/path], or with http:// for an http server
}

func (c CloudID) String() string { return c.User + "@" + c.Server }

// BaseURL is the server's address.
func (c CloudID) BaseURL() string { return baseURL(c.Server) }

func baseURL(server string) string {
	server = strings.TrimRight(server, "/")
	if strings.HasPrefix(server, "http://") || strings.HasPrefix(server, "https://") {
		return server
	}
	return "https://" + server
}

// ParseCloudID reads user@server; the user part may itself hold an @.
func ParseCloudID(s string) (CloudID, error) {
	s = strings.TrimSpace(s)
	i := strings.LastIndexByte(s, '@')
	bad := fault.Invalid("cloud_id", "Write it as name@server")
	if i <= 0 || i == len(s)-1 || len(s) > 400 || strings.ContainsAny(s, " \t\r\n") {
		return CloudID{}, bad
	}
	id := CloudID{User: s[:i], Server: strings.TrimRight(s[i+1:], "/")}
	u, err := url.Parse(id.BaseURL())
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return CloudID{}, bad
	}
	return id, nil
}

// Host is this server as it appears in cloud ids (with http:// when it is
// served over http, which only tests do).
func (s *Service) Host() string { return strings.TrimPrefix(s.origin, "https://") }

// SameServer compares the server parts of cloud ids, ignoring the scheme.
func SameServer(a, b string) bool {
	strip := func(s string) string {
		s = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(s), "https://"), "http://")
		return strings.TrimRight(s, "/")
	}
	return strip(a) == strip(b)
}

// Reachable says whether an address another server named may be used:
// https, but in tests.
func (s *Service) Reachable(address string) bool {
	return strings.HasPrefix(address, "https://") || s.insecure && strings.HasPrefix(address, "http://")
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
