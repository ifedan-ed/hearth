// Package archivebox reads an ArchiveBox (0.9.72) as a page archive for
// Saved pages (savedpages.Source).
//
// ArchiveBox has two doors. Its API answers to a key; the pages' files do
// not, unless a page is public: they open for a signed-in browser. So the
// client trades its key for a session (POST auth/browser_session, which
// ArchiveBox keeps as a sign-in of the key's owner), and sends that with
// the files' requests and the key with none of them.
//
// Every request passes policy first: reads, that session, and one new
// address to save. Hearth never changes or deletes a page there, whatever
// code asks (TestPolicy).
package archivebox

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
	"sync"
	"time"

	"hearth/internal/netguard"
	"hearth/internal/savedpages"
)

// rule is one request the client may send; body, when set, must accept
// the body too.
type rule struct {
	method string
	path   *regexp.Regexp
	body   func([]byte) bool
}

const id = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

func to(method, path string, body func([]byte) bool) rule {
	return rule{method: method, path: regexp.MustCompile(`^` + path + `$`), body: body}
}

var policy = []rule{
	to("GET", `/api/v1/openapi\.json`, nil),
	to("GET", `/api/v1/core/snapshots`, nil),
	to("GET", `/api/v1/core/snapshots\.rss`, nil),
	to("GET", `/api/v1/core/tags`, nil),
	to("GET", `/api/v1/core/snapshot/`+id, nil),
	to("GET", `/snapshot/`+id+`/.+`, nil),
	to("POST", `/api/v1/auth/browser_session`, func(b []byte) bool { return string(b) == "{}" }),
	to("POST", `/api/v1/cli/add`, addBody),
}

// addBody accepts one address of the web to save by itself: no tags, no
// links followed, nothing saved again.
func addBody(b []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || len(m) != 2 || string(m["depth"]) != "0" {
		return false
	}
	var urls []string
	if json.Unmarshal(m["urls"], &urls) != nil || len(urls) != 1 {
		return false
	}
	u, err := url.Parse(urls[0])
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func allowed(method, path string, body []byte) bool {
	for _, r := range policy {
		if r.method == method && r.path.MatchString(path) && (r.body == nil || r.body(body)) {
			return true
		}
	}
	return false
}

// errRefused is a request outside the policy.
var errRefused = errors.New("archivebox: request not allowed")

// transports are shared by every client: one for the open internet, one
// for the administrators' address, which may be private. They wait briefly
// for a connection and for the first byte, never for a long file.
var transports = map[bool]*http.Transport{false: transport(false), true: transport(true)}

func transport(private bool) *http.Transport {
	return &http.Transport{
		DialContext:           netguard.InternetDialer(3*time.Second, private).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
		// A file's length and ranges are its own bytes', never a packed copy's.
		DisableCompression: true,
	}
}

// Client is one ArchiveBox.
type Client struct {
	// server is where requests go, host the name they ask for: ArchiveBox
	// takes changes only under its own name (BASE_URL).
	server, host, key string
	hc                *http.Client

	mu sync.Mutex
	// end is the key's end as last said.
	end savedpages.KeyEnd
	// cookie is the session for the files, good until until.
	cookie string
	until  time.Time
	// signing lets one request at a time open a session.
	signing chan struct{}
}

// Open is the client of the ArchiveBox at address, reached at server when
// that is not empty; private: that place may be on a private network.
func Open(address, server, key string, private bool) (savedpages.Source, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if server == "" {
		server = address
	}
	return &Client{server: server, host: u.Host, key: key, signing: make(chan struct{}, 1), hc: &http.Client{Transport: transports[private],
		// A redirect is ArchiveBox's way to its sign-in page: an answer, not
		// a way to follow with a key in hand.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// KeyExpires is the key's end as the last answer said.
func (c *Client) KeyExpires() savedpages.KeyEnd {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.end
}

// send makes one request. cookie: with the session in place of the key.
func (c *Client) send(ctx context.Context, method string, path string, query url.Values, body []byte, cookie, byteRange string) (*http.Response, error) {
	if !allowed(method, path, body) {
		return nil, fmt.Errorf("%w: %s", errRefused, method)
	}
	u, err := url.Parse(c.server)
	if err != nil {
		return nil, err
	}
	u.Path, u.RawQuery = path, query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = c.host
	req.Header.Set("User-Agent", "Hearth")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	} else {
		req.Header.Set("X-ArchiveBox-API-Key", c.key)
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.hc.Do(req)
}

// maxBody bounds an answer read whole: a list's part is under 200 KB, a
// page with hundreds of files a few MB.
const maxBody = 8 << 20

// call sends an API request and reads its JSON answer into out.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body []byte, out any) error {
	b, err := c.read(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, out) != nil {
		return savedpages.ErrUnread
	}
	return nil
}

// read sends an API request and gives its answer's bytes.
func (c *Client) read(ctx context.Context, method, path string, query url.Values, body []byte) ([]byte, error) {
	res, err := c.send(ctx, method, path, query, body, "", "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	c.noteEnd(res.Header.Get("X-ArchiveBox-Auth-Expires"))
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		if res.StatusCode/100 == 3 {
			// Sent to a sign-in page (a proxy's): not ArchiveBox's API.
			return nil, savedpages.ErrUnread
		}
		return nil, &savedpages.StatusError{Code: res.StatusCode}
	}
	return io.ReadAll(io.LimitReader(res.Body, maxBody))
}

// noteEnd keeps the key's end from an answer's header: "Never" or a time.
func (c *Client) noteEnd(v string) {
	var end savedpages.KeyEnd
	switch v {
	case "", "None":
		return
	case "Never":
		end.Known = true
	default:
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return
		}
		end.Known, end.At = true, &t
	}
	c.mu.Lock()
	c.end = end
	c.mu.Unlock()
}

// session is the cookie for the files, opened when there is none or when
// the one that was refused (stale) is still the one kept.
func (c *Client) session(ctx context.Context, stale string) (string, error) {
	have := func() string {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.cookie != "" && c.cookie != stale && time.Now().Before(c.until) {
			return c.cookie
		}
		return ""
	}
	if ck := have(); ck != "" {
		return ck, nil
	}
	// One at a time: a page's pictures and text asked for together open
	// one session, not one each.
	select {
	case c.signing <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-c.signing }()
	if ck := have(); ck != "" {
		return ck, nil
	}
	var out struct {
		Cookie struct {
			Name    string  `json:"name"`
			Value   string  `json:"value"`
			Expires float64 `json:"expires"`
		} `json:"cookie"`
	}
	if err := c.call(ctx, http.MethodPost, "/api/v1/auth/browser_session", nil, []byte("{}"), &out); err != nil {
		return "", err
	}
	if out.Cookie.Name == "" || out.Cookie.Value == "" {
		return "", savedpages.ErrUnread
	}
	ck := (&http.Cookie{Name: out.Cookie.Name, Value: out.Cookie.Value}).String()
	c.mu.Lock()
	defer c.mu.Unlock()
	// Let go a little early, so a long page does not end between requests.
	c.cookie, c.until = ck, time.Unix(int64(out.Cookie.Expires), 0).Add(-time.Minute)
	return ck, nil
}
