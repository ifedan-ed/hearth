package jmap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/fault"
	"hearth/internal/scratch"
	"hearth/internal/telemetry"
)

// AuthFunc returns the Authorization header value for the account
// ("Bearer ...", "Basic ..."). refresh asks for a new one because the
// last was refused (an OAuth access token expired early).
type AuthFunc func(ctx context.Context, refresh bool) (string, error)

// HTTPConn is a Conn to a JMAP server.
type HTTPConn struct {
	sessionURL string
	auth       AuthFunc
	// http has a total timeout for ordinary requests; streams for
	// downloads and push have none (their context ends them).
	http, stream *http.Client

	mu      sync.Mutex
	session *Session
	fetched time.Time
}

// BusyError is a mail server's "too many requests" (HTTP 429): its limit
// on requests per sign-in, shared with the person's other apps, was
// reached. It says nothing about the account, so it is told apart from a
// refusal: the caller waits and asks again, or says the server is busy.
// After is the wait the server asked for (Retry-After), zero if none.
type BusyError struct{ After time.Duration }

func (e *BusyError) Error() string {
	if e.After > 0 {
		return fmt.Sprintf("the mail server is busy (too many requests); it asked to wait %s", e.After)
	}
	return "the mail server is busy (too many requests)"
}

// busyFrom reads a 429's Retry-After (seconds; a date is taken as no
// wait named, which callers treat as their own short pause).
func busyFrom(resp *http.Response) *BusyError {
	n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
	if err != nil || n < 0 {
		n = 0
	}
	return &BusyError{After: time.Duration(n) * time.Second}
}

// sessionTTL is how long a fetched session is trusted before it is fetched
// again. A response's sessionState tells sooner when it changed.
const sessionTTL = 10 * time.Minute

// maxResponse bounds one API response; mail bodies are capped per request
// by maxBodyValueBytes, so this is only a guard.
const maxResponse = 128 << 20

// NewHTTPConn makes a Conn to the server whose session is at sessionURL
// (<base>/.well-known/jmap). transport carries the dialing rules
// (netguard) and is shared between accounts.
func NewHTTPConn(sessionURL string, auth AuthFunc, transport http.RoundTripper) *HTTPConn {
	return &HTTPConn{
		sessionURL: sessionURL,
		auth:       auth,
		http:       &http.Client{Transport: telemetry.Transport("mail", transport), Timeout: 90 * time.Second, CheckRedirect: sameHostRedirect},
		stream:     &http.Client{Transport: telemetry.Transport("mail", transport), CheckRedirect: sameHostRedirect},
	}
}

// sameHostRedirect follows a redirect only to the same host: the
// Authorization header must never be handed to another server. (Go drops
// it on a host change anyway; refusing makes the failure plain.)
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || req.URL.Host != via[0].URL.Host {
		return errors.New("jmap: redirect to another host refused")
	}
	return nil
}

// send makes an authorised request and, on 401, retries once with a fresh
// sign-in, because access tokens can expire before their stated time.
func (c *HTTPConn) send(ctx context.Context, hc *http.Client, build func() (*http.Request, error)) (*http.Response, error) {
	for attempt := 0; attempt < 2; attempt++ {
		authz, err := c.auth(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		req, err := build()
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", authz)
		resp, err := hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("the mail server is not reachable: %w", err)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			resp.Body.Close()
			continue
		}
		return resp, nil
	}
	return nil, ErrUnauthorized
}

// Session fetches the session, or returns the cached one.
func (c *HTTPConn) Session(ctx context.Context) (*Session, error) {
	c.mu.Lock()
	if c.session != nil && time.Since(c.fetched) < sessionTTL {
		s := c.session
		c.mu.Unlock()
		return s, nil
	}
	c.mu.Unlock()
	resp, err := c.send(ctx, c.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.sessionURL, nil)
		if err == nil {
			req.Header.Set("Accept", "application/json")
		}
		return req, err
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, busyFrom(resp)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the mail server's JMAP session answered HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	s, err := ParseSession(raw)
	if err != nil {
		return nil, err
	}
	if err := c.checkURLs(s); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.session, c.fetched = s, time.Now()
	c.mu.Unlock()
	return s, nil
}

// checkURLs keeps a session's URLs on the session's own server: a server
// (or whoever answers for it) must not be able to point Hearth, with the
// account's credentials, at another host.
func (c *HTTPConn) checkURLs(s *Session) error {
	base, err := url.Parse(c.sessionURL)
	if err != nil {
		return err
	}
	for _, raw := range []string{s.APIURL, s.UploadURL, s.DownloadURL, s.EventSourceURL} {
		if raw == "" {
			continue
		}
		// Templates ({accountId}) are not valid URLs until filled in.
		u, err := url.Parse(strings.NewReplacer("{", "", "}", "").Replace(raw))
		if err != nil {
			return fmt.Errorf("jmap: bad session URL %q", raw)
		}
		if u.IsAbs() && (u.Host != base.Host || u.Scheme != base.Scheme) {
			return fmt.Errorf("jmap: the session points at another server (%s)", u.Host)
		}
	}
	return nil
}

// resolve makes a session URL absolute against the session's own address.
func (c *HTTPConn) resolve(raw string) string {
	base, err := url.Parse(c.sessionURL)
	if err != nil {
		return raw
	}
	u, err := base.Parse(raw)
	if err != nil {
		return raw
	}
	return u.String()
}

// Refresh makes the next Session ask the server again: the accounts a
// sign-in may use change without a request of this Conn's saying so (an
// admin added the person to a group mailbox).
func (c *HTTPConn) Refresh() { c.forget() }

// forget drops the cached session (it changed, or the sign-in did).
func (c *HTTPConn) forget() {
	c.mu.Lock()
	c.session = nil
	c.mu.Unlock()
}

// Do posts a request to the API URL.
func (c *HTTPConn) Do(ctx context.Context, request []byte) ([]byte, error) {
	s, err := c.Session(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.send(ctx, c.http, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.resolve(s.APIURL), bytes.NewReader(request))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
		}
		return req, err
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, busyFrom(resp)
	}
	if resp.StatusCode != http.StatusOK {
		// A request-level error (RFC 8620 3.6.1) is a problem document.
		var p struct {
			Type   string `json:"type"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(body, &p)
		if p.Type != "" {
			return nil, fmt.Errorf("the mail server refused the request: %s %s", strings.TrimPrefix(p.Type, "urn:ietf:params:jmap:error:"), p.Detail)
		}
		return nil, fmt.Errorf("the mail server answered HTTP %d", resp.StatusCode)
	}
	// A changed session (new capabilities, a renamed account) is fetched
	// again on the next call.
	var head struct {
		SessionState string `json:"sessionState"`
	}
	if json.Unmarshal(body, &head) == nil && head.SessionState != "" && head.SessionState != s.State {
		c.forget()
	}
	return body, nil
}

// MaxUpload bounds one upload to a mail server. The server has a limit of
// its own, mostly smaller; this one is for what Hearth takes in first.
const MaxUpload = 200 << 20

// ErrUploadSize refuses an upload over MaxUpload.
var ErrUploadSize = fault.New(http.StatusRequestEntityTooLarge, "too_large", "A file added to a mail is at most 200 MB")

// Upload posts bytes to the upload URL. The body comes once and a retry
// after 401 needs it again, so one that is not in memory already is put in
// a temporary file first: never in memory, where a few large ones at once
// would take all there is.
func (c *HTTPConn) Upload(ctx context.Context, accountID, contentType string, r io.Reader) (Blob, error) {
	s, err := c.Session(ctx)
	if err != nil {
		return Blob{}, err
	}
	if _, ok := s.Accounts[accountID]; !ok {
		return Blob{}, errors.New("jmap: unknown account")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	target := c.resolve(strings.ReplaceAll(s.UploadURL, "{accountId}", url.PathEscape(accountID)))
	var body io.ReaderAt
	var size int64
	if br, ok := r.(*bytes.Reader); ok {
		body, size = br, br.Size()
	} else {
		tmp, err := os.CreateTemp("", scratch.Prefix+"mail-upload-*")
		if err != nil {
			return Blob{}, err
		}
		defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
		if size, err = io.Copy(tmp, io.LimitReader(r, MaxUpload+1)); err != nil {
			return Blob{}, err
		}
		if size > MaxUpload {
			return Blob{}, ErrUploadSize
		}
		body = tmp
	}
	resp, err := c.send(ctx, c.stream, func() (*http.Request, error) {
		// A reader of its own for each try: the refused one may still be
		// reading.
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, io.NewSectionReader(body, 0, size))
		if err != nil {
			return nil, err
		}
		if req.ContentLength = size; size == 0 {
			req.Body = http.NoBody // Else 0 would say the length is not known.
		}
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(io.NewSectionReader(body, 0, size)), nil }
		req.Header.Set("Content-Type", contentType)
		return req, nil
	})
	if err != nil {
		return Blob{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return Blob{}, fmt.Errorf("the mail server refused the upload (HTTP %d)", resp.StatusCode)
	}
	var b Blob
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&b); err != nil {
		return Blob{}, fmt.Errorf("jmap: bad upload answer: %w", err)
	}
	return b, nil
}

// Download opens a blob.
func (c *HTTPConn) Download(ctx context.Context, accountID, blobID string) (io.ReadCloser, string, error) {
	s, err := c.Session(ctx)
	if err != nil {
		return nil, "", err
	}
	if _, ok := s.Accounts[accountID]; !ok {
		return nil, "", errors.New("jmap: unknown account")
	}
	target := c.resolve(strings.NewReplacer(
		"{accountId}", url.PathEscape(accountID),
		"{blobId}", url.PathEscape(blobID),
		"{name}", "blob",
		"{type}", url.QueryEscape("application/octet-stream"),
	).Replace(s.DownloadURL))
	resp, err := c.send(ctx, c.stream, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	})
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, "", errors.New("the attachment is no longer on the mail server")
		}
		return nil, "", fmt.Errorf("the mail server refused the download (HTTP %d)", resp.StatusCode)
	}
	return resp.Body, resp.Header.Get("Content-Type"), nil
}

// Watch reads the server's EventSource (RFC 8620 7.3). A browser's
// EventSource cannot send an Authorization header; a server-side reader
// can, which is one reason push is held here and not in the browser.
func (c *HTTPConn) Watch(ctx context.Context, types []string, onChange func(StateChange)) error {
	s, err := c.Session(ctx)
	if err != nil {
		return err
	}
	if s.EventSourceURL == "" {
		return ErrNoPush
	}
	target := c.resolve(strings.NewReplacer("{types}", strings.Join(types, ","), "{closeafter}", "no", "{ping}", "60").Replace(s.EventSourceURL))
	resp, err := c.send(ctx, c.stream, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err == nil {
			req.Header.Set("Accept", "text/event-stream")
		}
		return req, err
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the mail server's push answered HTTP %d", resp.StatusCode)
	}
	return ReadEvents(resp.Body, onChange)
}

// ReadEvents parses a text/event-stream and hands each "state" event's
// changes to onChange, until the stream ends. A malformed event counts as
// a change of everything: a needless check costs little, a missed one
// leaves mail unseen.
func ReadEvents(r io.Reader, onChange func(StateChange)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	event, data := "", strings.Builder{}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if (event == "" || event == "state") && data.Len() > 0 {
				var p struct {
					Changed StateChange `json:"changed"`
				}
				if err := json.Unmarshal([]byte(data.String()), &p); err != nil || p.Changed == nil {
					onChange(nil)
				} else {
					onChange(p.Changed)
				}
			}
			event = ""
			data.Reset()
		case strings.HasPrefix(line, ":"):
			// A comment: the server's keep-alive.
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(line[len("data:"):], " "))
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("the mail server's push stream broke: %w", err)
	}
	return errors.New("the mail server closed the push stream")
}

// Close drops idle connections. The transport is shared, so it is left
// open.
func (c *HTTPConn) Close() error {
	c.forget()
	return nil
}
