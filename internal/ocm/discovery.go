package ocm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"hearth/internal/fault"
)

// APIVersion is the version of the protocol Hearth speaks.
const APIVersion = "1.5.1"

// WebDAVPath is where other servers read what is shared here.
const WebDAVPath = "/public.php/webdav/"

// TalkType is a chat of Hearth Talk offered to somebody of another server
// (internal/talk far.go): a resource type of Hearth's own.
const TalkType = "hearth-talk"

// TalkSealedType is a protocol of that type: this server takes Encrypted
// chats too.
const TalkSealedType = "hearth-talk-encrypted"

// TalkCallsType is another: this server carries calls in its chats, and its
// people can take part in those of others.
const TalkCallsType = "hearth-talk-calls"

// TalkExpiryType is another: this server takes away the messages of its
// copies when they expire.
const TalkExpiryType = "hearth-talk-expiry"

// callsAddress is a name and perhaps a port, and nothing else.
var callsAddress = regexp.MustCompile(`^wss://([a-z0-9-]+\.)+[a-z][a-z0-9-]*(:[0-9]{1,5})?$`)

// CallsAddress is where a server carries its calls (its LiveKit) in the one
// form that is taken from another server and put in a page's security
// policy: wss://name[:port], in lower case. Anything else is "".
func CallsAddress(address string) string {
	address = strings.ToLower(address)
	if len(address) > 255 || !callsAddress.MatchString(address) {
		return ""
	}
	return address
}

// capSigned is the capability of a server that signs and checks requests.
const capSigned = "http-sig"

// ErrNotProven is the one answer to a request that is not shown to come
// from the server it names, whatever is wrong with it (the log says).
var ErrNotProven = fault.New(http.StatusUnauthorized, "ocm_signature", "The request is not signed by the server it names")

// ErrTooMany is another server taking no more offers for one person for now;
// a Hearth takes 30 in ten minutes (publink.Limit).
var ErrTooMany = fault.New(http.StatusTooManyRequests, "remote_too_many", "Too many invitations went to this person. Try again in ten minutes.")

var errUnreachable = fault.New(http.StatusBadGateway, "remote_unreachable", "The other server could not be reached")

// Discovery is the document a server describes itself with.
type Discovery struct {
	Enabled    bool   `json:"enabled"`
	APIVersion string `json:"apiVersion"`
	// Version is the version where APIVersion is the fixed text older
	// servers want (Document).
	Version       string         `json:"version,omitempty"`
	EndPoint      string         `json:"endPoint"`
	Provider      string         `json:"provider"`
	ResourceTypes []ResourceType `json:"resourceTypes"`
	Capabilities  []string       `json:"capabilities"`
	JWKSURI       string         `json:"jwksUri,omitempty"`
	// InviteAcceptDialog is the page where somebody there accepts an
	// invitation (internal/talk invites.go).
	InviteAcceptDialog string `json:"inviteAcceptDialog,omitempty"`
}

// ResourceType is one kind of thing that can be shared. Protocols holds
// an address for each way it can be read there (webdav), and an object
// for each it can be received by (webdav-receive).
type ResourceType struct {
	Name       string         `json:"name"`
	ShareTypes []string       `json:"shareTypes"`
	Protocols  map[string]any `json:"protocols"`
}

// Signs says whether the server announces that it signs its requests.
func (d Discovery) Signs() bool {
	return slices.ContainsFunc(d.Capabilities, func(c string) bool { return strings.TrimPrefix(c, "/") == capSigned })
}

// Old says whether the server speaks the first version of the protocol,
// which has another form for a share.
func (d Discovery) Old() bool { return d.APIVersion == "" || strings.HasPrefix(d.APIVersion, "1.0") }

// WebDAV is the path shares of that kind are read under.
func (d Discovery) WebDAV(resourceType string) string {
	for _, name := range []string{resourceType, "file"} {
		for _, rt := range d.ResourceTypes {
			if p, _ := rt.Protocols["webdav"].(string); rt.Name == name && p != "" {
				return p
			}
		}
	}
	return WebDAVPath
}

// Document is this server's own, at /.well-known/ocm. old is its form at
// the older address (/ocm-provider), for servers that know only that one:
// they want the first version's name and plain addresses for protocols.
func (s *Service) Document(old bool) Discovery {
	d := Discovery{Enabled: s.enabled, APIVersion: APIVersion, EndPoint: s.origin + "/ocm", Provider: "Hearth",
		Capabilities: []string{capSigned, "notifications", "protocol-object", "invites", "invite-wayf"}, JWKSURI: s.origin + "/ocm/jwks",
		InviteAcceptDialog: s.origin + "/settings/servers"}
	names := []string{"file", "folder"}
	if old {
		d.APIVersion, d.Version, names = "1.0-proposal1", APIVersion, names[:1]
	}
	for _, name := range names {
		protocols := map[string]any{"webdav": WebDAVPath}
		if !old {
			protocols["webdav-receive"] = map[string]string{"uri": "absolute"}
		}
		d.ResourceTypes = append(d.ResourceTypes, ResourceType{Name: name, ShareTypes: []string{"user"}, Protocols: protocols})
	}
	if s.talk && !old {
		protocols := map[string]any{TalkType: "/ocm/talk", TalkSealedType: "/ocm/talk", TalkExpiryType: "/ocm/talk"}
		if s.calls {
			protocols[TalkCallsType] = "/ocm/talk"
		}
		d.ResourceTypes = append(d.ResourceTypes, ResourceType{Name: TalkType, ShareTypes: []string{"user"}, Protocols: protocols})
	}
	return d
}

const (
	// knownServers is how many servers are remembered at once.
	knownServers = 256
	// documentSize bounds a server's document, and its keys.
	documentSize = 64 << 10
)

// peer is another server as it last described itself.
type peer struct {
	at   time.Time
	doc  Discovery
	keys []JWK
}

// Discover reads how another server describes itself, kept ten minutes.
func (s *Service) Discover(ctx context.Context, server string) (Discovery, error) {
	p, err := s.peer(ctx, server, 10*time.Minute)
	return p.doc, err
}

// peer is a server's document and keys, not older than fresh.
func (s *Service) peer(ctx context.Context, server string, fresh time.Duration) (peer, error) {
	server = baseURL(server)
	s.mu.Lock()
	p, ok := s.known[server]
	s.mu.Unlock()
	if ok && time.Since(p.at) < fresh {
		return p, nil
	}
	if !s.Reachable(server) {
		return peer{}, fault.Invalid("remote_insecure", "The other server must use https")
	}
	p, err := s.read(ctx, server)
	if err != nil {
		s.log.WarnContext(ctx, "OCM discovery failed", "server", server, "err", err)
		return peer{}, errUnreachable
	}
	return p, nil
}

const (
	// speaksWait is how long Speaks waits for a server.
	speaksWait = 3 * time.Second
	// speaksNot is how long one that did not answer is remembered.
	speaksNot = 5 * time.Minute
)

// Speaks says whether a server other than this one is there and takes
// shares, for an address somebody types: most are mail addresses, whose
// servers know nothing of this.
func (s *Service) Speaks(ctx context.Context, server string) bool {
	server = strings.ToLower(baseURL(server))
	if !s.enabled || !s.Reachable(server) || SameServer(server, s.origin) {
		return false
	}
	s.mu.Lock()
	p, ok := s.known[server]
	not, no := s.none[server]
	s.mu.Unlock()
	switch {
	case ok && time.Since(p.at) < 10*time.Minute:
		return p.doc.Enabled
	case no && time.Since(not) < speaksNot:
		return false
	}
	asking, cancel := context.WithTimeout(ctx, speaksWait)
	defer cancel()
	p, err := s.read(asking, server)
	if err != nil && ctx.Err() == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.none) >= knownServers {
			clear(s.none)
		}
		s.none[server] = time.Now()
	}
	return err == nil && p.doc.Enabled
}

// read asks a server for its document and keys, and keeps them.
func (s *Service) read(ctx context.Context, server string) (peer, error) {
	var p peer
	var last error
	for _, path := range []string{"/.well-known/ocm", "/ocm-provider/"} {
		p = peer{at: time.Now()}
		if last = s.get(ctx, server+path, &p.doc); last == nil && p.doc.EndPoint == "" {
			last = errors.New("no endPoint")
		}
		if last != nil {
			continue
		}
		if p.doc.Signs() {
			var set JWKSet
			if err := s.get(ctx, p.doc.JWKSURI, &set); err != nil {
				s.log.WarnContext(ctx, "OCM keys not read", "server", server, "err", err)
			}
			p.keys = set.Keys
		}
		s.keep(server, p)
		return p, nil
	}
	return peer{}, last
}

// keep remembers a server as it was just read, and of too many forgets
// the one read longest ago: a request nobody has proven yet may name any
// server, and has it read.
func (s *Service) keep(server string, p peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.known[server]; !ok && len(s.known) >= knownServers {
		oldest := ""
		for name, k := range s.known {
			if oldest == "" || k.at.Before(s.known[oldest].at) {
				oldest = name
			}
		}
		delete(s.known, oldest)
	}
	s.known[server] = p
}

// get reads a document or keys from another server, documentSize at most.
func (s *Service) get(ctx context.Context, address string, into any) error {
	if !s.Reachable(address) {
		return fmt.Errorf("not an https address: %q", address)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", address, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, documentSize)).Decode(into)
}

// Post sends JSON to another server, at path under its endPoint. It is
// signed when that server announces that it checks signatures; an older
// one could take a signature for something else.
func (s *Service) Post(ctx context.Context, server, path string, body any) (status int, answer []byte, err error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	return s.post(ctx, s.http, server, path, "application/json", raw, 1<<20)
}

// PostBytes is Post for a file, sent or answered: it takes up to five
// minutes, and reads at most limit bytes of the answer.
func (s *Service) PostBytes(ctx context.Context, server, path, contentType string, body []byte, limit int64) (status int, answer []byte, err error) {
	c := *s.http
	c.Timeout = 5 * time.Minute
	return s.post(ctx, &c, server, path, contentType, body, limit)
}

func (s *Service) post(ctx context.Context, c *http.Client, server, path, contentType string, raw []byte, limit int64) (status int, answer []byte, err error) {
	doc, err := s.Discover(ctx, server)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(doc.EndPoint, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	if doc.Signs() {
		s.sign(req, raw, time.Now())
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answer, err = io.ReadAll(io.LimitReader(resp.Body, limit))
	return resp.StatusCode, answer, err
}

// Proven checks that a request comes from server. A signature must be
// that server's; without one the request passes, signed being false, only
// when that server does not announce signatures. The caller names server
// from what the request is about: the owner of the share it offers, the
// other side of the share it is on.
func (s *Service) Proven(ctx context.Context, q Request, server string) (signed bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if signed, err = s.proven(ctx, q, server); err != nil {
		s.log.WarnContext(ctx, "a request from another server is not proven", "server", server, "err", err)
		return false, ErrNotProven
	}
	return signed, nil
}

func (s *Service) proven(ctx context.Context, q Request, server string) (bool, error) {
	sig, err := q.signature()
	if err != nil {
		return false, err
	}
	if sig == nil {
		doc, err := s.Discover(ctx, server)
		if err == nil && doc.Signs() {
			err = errors.New("not signed, though the server signs its requests")
		}
		return false, err
	}
	if err := sig.check(q, time.Now()); err != nil {
		return false, err
	}
	base, err := sig.base(q, s.origin+q.Target)
	if err != nil {
		return false, err
	}
	// A key not known yet may be a new one: then its server is read again.
	for _, fresh := range []time.Duration{10 * time.Minute, time.Minute} {
		p, err := s.peer(ctx, server, fresh)
		if err != nil {
			return false, err
		}
		for _, k := range p.keys {
			if k.Kid == sig.keyID {
				return true, k.verify(sig.alg, base, sig.value)
			}
		}
	}
	return false, errors.New("signed with a key the server does not publish")
}
