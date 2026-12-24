// Package immichlive connects a person's own Immich to Hearth (Maintainer,
// 2026-12-04): its photos in the attach and insert pickers (Talk, Mail,
// Notes, Spaces), "Send to Immich" on a picture in Files and, since
// 2026-12-23, the Immich side of Photos (its timeline, albums, people and
// search in the timeline Photos already has). The connection is made in
// Settings with the person's own API key.
//
// Nothing is mirrored, copied or indexed on Hearth's side and no job
// runs: every list is Immich's answer to a request someone is waiting
// for, narrowed to what the screens draw. The pieces:
//
//   - client.go: the HTTP client, held to an allow list of the Immich
//     operations Hearth uses (policy), each request signed with the
//     person's own API key. Addresses people type reach the open
//     internet only (netguard); the admins' default address alone may be
//     on a private network (the deployment's own Immich).
//   - api.go: those operations, typed.
//   - viewer.go: what only Photos' Immich side reads (people, search by
//     words, one picture's details, a video's bytes).
//   - service.go: the connections (the key sealed with the master key),
//     the admins' default address and a short-lived cache of clients.
//   - shown.go: which pictures may be opened by address.
//   - cache.go: a small bounded disk cache of thumbnails and previews,
//     so scrolling back in a picker costs Immich nothing.
package immichlive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"hearth/internal/fault"
	"hearth/internal/netguard"
)

// uuid is Immich's id form; every id from the browser is checked against
// it before it goes into an address.
const uuid = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`

var isUUID = regexp.MustCompile(`^` + uuid + `$`)

// ValidID reports whether id has Immich's id form.
func ValidID(id string) bool { return isUUID.MatchString(id) }

// rule is one operation the client may send; body, when set, must accept
// the request's JSON body as well.
type rule struct {
	method string
	path   *regexp.Regexp
	body   func([]byte) bool
}

func op(method, path string) rule {
	return rule{method: method, path: regexp.MustCompile(`^/api/` + strings.ReplaceAll(path, "{id}", uuid) + `$`)}
}

// withBody is op held to the bodies body accepts.
func withBody(method, path string, body func([]byte) bool) rule {
	r := op(method, path)
	r.body = body
	return r
}

// policy is every operation Hearth sends to Immich: reading the library
// for the pickers and Photos, a picture's original, a video as Immich has
// it (assets/{id}/video/playback sends a file and starts nothing; the
// video/stream addresses beside it start a transcoding session and stay
// out: docs/decisions.md, 2026-12-23), finding a file by checksum, a
// new asset (Send to Immich), and two changes a person makes in the
// picker: a favourite set or cleared, and pictures moved to Immich's
// trash (never deleted for good). Anything else, or one of these with
// any other body, is refused in this process, before the network,
// whatever code asks (TestPolicy).
var policy = []rule{
	op("GET", "server/version"),
	op("GET", "users/me"),
	op("GET", "api-keys/me"),
	op("GET", "server/features"),
	op("GET", "timeline/buckets"),
	op("GET", "timeline/bucket"),
	op("GET", "assets/{id}"),
	op("GET", "assets/{id}/thumbnail"),
	op("GET", "assets/{id}/video/playback"),
	op("GET", "assets/{id}/original"),
	op("GET", "albums"),
	op("GET", "albums/{id}"),
	op("GET", "people"),
	op("GET", "people/{id}"),
	op("GET", "people/{id}/thumbnail"),
	op("POST", "search/smart"),
	op("POST", "search/metadata"),
	// "Send to Immich": a new asset.
	op("POST", "assets"),
	// Favourite: {"isFavorite": true|false} and nothing else. Immich 4
	// replaced the single-asset PUT with PATCH.
	withBody("PUT", "assets/{id}", favouriteBody),
	withBody("PATCH", "assets/{id}", favouriteBody),
	// Delete: {"ids": [...], "force": false}, Immich's trash only.
	withBody("DELETE", "assets", trashBody),
}

// favouriteBody accepts exactly {"isFavorite": bool}.
func favouriteBody(b []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || len(m) != 1 {
		return false
	}
	v := string(m["isFavorite"])
	return v == "true" || v == "false"
}

// maxTrash is the most pictures one Delete moves to the trash.
const maxTrash = 500

// trashBody accepts exactly {"ids": [1 to maxTrash Immich ids], "force":
// false}: never a permanent delete.
func trashBody(b []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || len(m) != 2 || string(m["force"]) != "false" {
		return false
	}
	var ids []string
	if json.Unmarshal(m["ids"], &ids) != nil || len(ids) == 0 || len(ids) > maxTrash {
		return false
	}
	for _, id := range ids {
		if !ValidID(id) {
			return false
		}
	}
	return true
}

// allowed is the policy's answer for one request and its body.
func allowed(method, path string, body []byte) bool {
	for _, r := range policy {
		if r.method == method && r.path.MatchString(path) && (r.body == nil || r.body(body)) {
			return true
		}
	}
	return false
}

// maxCheckedBody bounds a body the policy reads to check.
const maxCheckedBody = 64 << 10

// checked reports whether a rule for this request checks its body.
func checked(method, path string) bool {
	for _, r := range policy {
		if r.body != nil && r.method == method && r.path.MatchString(path) {
			return true
		}
	}
	return false
}

// ErrRefused is a request outside the policy.
var ErrRefused = errors.New("immich: operation not allowed")

// StatusError is Immich's answer when it is not a success.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string { return fmt.Sprintf("immich: %d %s", e.Code, e.Message) }

// IsStatus reports whether err is Immich answering code.
func IsStatus(err error, code int) bool {
	var s *StatusError
	return errors.As(err, &s) && s.Code == code
}

// Faults: what the screens are told.
var (
	ErrNotConnected = fault.New(404, "immich_not_connected", "Immich is not connected")
	ErrUnreachable  = fault.New(502, "immich_unreachable", "Immich did not answer")
	ErrKey          = fault.New(401, "immich_key", "Immich refused the API key")
	ErrNotFound     = fault.New(404, "not_found", "Not found")
)

// public reports err in the API's words: Immich's own refusals become a
// not-found or the key's fault, the rest "did not answer".
func Public(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.As(err); ok {
		return err
	}
	var s *StatusError
	if errors.As(err, &s) {
		switch s.Code {
		case 401:
			return ErrKey
		case 403:
			return fault.New(403, "immich_permission", "The Immich API key lacks a permission this needs")
		case 400, 404:
			return ErrNotFound
		}
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return ErrUnreachable
}

// transports are shared by every client (one for the open internet, one
// for the admins' private address), so connections to an Immich are kept
// open across requests and people.
var transports = map[bool]*http.Transport{false: transport(false), true: transport(true)}

func transport(private bool) *http.Transport {
	return &http.Transport{
		DialContext:           netguard.InternetDialer(10*time.Second, private).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
}

// Client is one person's Immich, through their API key.
type Client struct {
	base    string
	key     string
	hc      *http.Client
	version atomic.Pointer[Version]
	// me is the key's account in Immich ("" when not known): pictures of
	// anyone else are marked (FlagOthers), since only their owner may
	// change them.
	me string
	// shownIDs are the ids its answers gave (shown.go).
	shownIDs *shownIDs
}

// NewClient makes a client for base (normalised by NormalizeURL) and
// key. private allows a private address (the admins' default only);
// rt replaces the transport in tests.
func NewClient(base, key string, private bool, rt http.RoundTripper) *Client {
	if rt == nil {
		rt = transports[private]
	}
	return &Client{base: base, key: key, hc: &http.Client{Transport: rt,
		// Immich answers redirects only for a full-size picture it does
		// not have; none is followed (the address could lead anywhere).
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// NormalizeURL checks an Immich address a person or an admin typed and
// gives it as https://host[:port][/path], without a trailing slash or
// "/api".
func NormalizeURL(raw string) (string, error) {
	bad := fault.Invalid("immich_url", "Give Immich's address, as https://photos.example.org")
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", bad
	}
	p := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api")
	return u.Scheme + "://" + strings.ToLower(u.Host) + strings.TrimRight(p, "/"), nil
}

// request is one call: its method, path under the base (with /api), query
// and body.
type request struct {
	method string
	path   string
	query  url.Values
	body   io.Reader
	ctype  string
	header http.Header
}

// do sends r and returns the response on a 2xx (the caller closes its
// body), a StatusError otherwise.
func (c *Client) do(ctx context.Context, r request) (*http.Response, error) {
	// A body the policy must see is read here (they are small); others
	// (an upload) stream untouched.
	var body []byte
	if checked(r.method, r.path) {
		if r.body != nil {
			b, err := io.ReadAll(io.LimitReader(r.body, maxCheckedBody+1))
			if err != nil {
				return nil, err
			}
			if len(b) > maxCheckedBody {
				return nil, fmt.Errorf("%w: %s %s: body too large", ErrRefused, r.method, r.path)
			}
			body, r.body = b, bytes.NewReader(b)
		}
	}
	if !allowed(r.method, r.path, body) {
		return nil, fmt.Errorf("%w: %s %s", ErrRefused, r.method, r.path)
	}
	u := c.base + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, u, r.body)
	if err != nil {
		return nil, err
	}
	for k, v := range r.header {
		req.Header[k] = v
	}
	req.Header.Set("x-api-key", c.key)
	req.Header.Set("User-Agent", "Hearth")
	if r.ctype != "" {
		req.Header.Set("Content-Type", r.ctype)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 && res.StatusCode != http.StatusNotModified && res.StatusCode != http.StatusPartialContent {
		defer res.Body.Close()
		var msg struct {
			Message any `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&msg)
		return nil, &StatusError{Code: res.StatusCode, Message: fmt.Sprint(msg.Message)}
	}
	return res, nil
}

// maxJSON bounds an answer read whole: a month's bucket of thousands of
// photos is a few hundred KB, the map's markers for a large library a
// few MB.
const maxJSON = 64 << 20

// call sends r and decodes the answer into out (nil: none expected).
func (c *Client) call(ctx context.Context, r request, out any) error {
	res, err := c.do(ctx, r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxJSON)).Decode(out); err != nil {
		return fmt.Errorf("immich: reading the answer: %w", err)
	}
	return nil
}

// How long a list may take: someone is looking at the screen it fills. A
// search has longer, as Immich may be loading its model for it.
const (
	readTime   = 15 * time.Second
	searchTime = 30 * time.Second
)

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, readTime)
	defer cancel()
	return c.call(ctx, request{method: http.MethodGet, path: path, query: q}, out)
}

func (c *Client) send(ctx context.Context, method, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, searchTime)
	defer cancel()
	return c.call(ctx, request{method: method, path: path, body: bytes.NewReader(b), ctype: "application/json"}, out)
}
