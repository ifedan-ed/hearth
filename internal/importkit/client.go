package importkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Policy says whether a request may leave the process: the one place an
// importer states what it may send its source. Anything it refuses never
// reaches the network, whatever code asks, so an importer cannot change
// the source it copies from (a Nextcloud's files, an Immich library),
// however it is changed later. Each importer has one (ncimport: reading
// methods only; Immich: GET and HEAD to the paths it reads, POST to its
// one search).
type Policy func(method, path string) bool

// ErrWriteMethod is a request the read-only client refused to send.
var ErrWriteMethod = errors.New("importkit: the source is read only; refused a writing request")

// readOnly is the transport every request to the source goes through. It
// asks the policy; it also refuses a body on GET or HEAD, where none
// belongs (a body is a query only for the methods that carry one).
type readOnly struct {
	next  http.RoundTripper
	allow Policy
}

func (t readOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if !t.allow(r.Method, r.URL.Path) {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, fmt.Errorf("%w: %s %s", ErrWriteMethod, r.Method, r.URL.Path)
	}
	if r.Body != nil && r.Body != http.NoBody && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		r.Body.Close()
		return nil, fmt.Errorf("%w: %s with a body", ErrWriteMethod, r.Method)
	}
	return t.next.RoundTrip(r)
}

// ClientOptions are a client's fixed parts.
type ClientOptions struct {
	// Allow is the policy (required).
	Allow Policy
	// Parallel is how many requests may run at once (at least 1): few,
	// because the source is a live server in use.
	Parallel int
	// Auth adds the credentials to every request.
	Auth func(*http.Request)
	// Header is sent with every request.
	Header map[string]string
	// Transport under the read-only one; nil: http.DefaultTransport.
	Transport http.RoundTripper
	// Chunk is the size of one piece of a large file (0: ChunkSize).
	Chunk int64
	// Sleep waits between retries (nil: a real wait; tests make it
	// instant).
	Sleep func(context.Context, time.Duration) error
}

// Client talks to one source politely: at most Parallel requests at once,
// and a pause when it answers 429 or 503, longer each time, as long as
// its Retry-After asks.
type Client struct {
	base  *url.URL
	opt   ClientOptions
	http  *http.Client
	slots chan struct{}
}

// Retries and their first pause, doubled each time (1s, 2s, 4s, 8s, 16s).
const (
	maxRetries = 5
	firstPause = time.Second
)

// ErrBadURL is an address that is not http(s)://host.
var ErrBadURL = errors.New("not an http or https address")

// NewClient makes the client for base (https://cloud.example.org).
func NewClient(base string, opt ClientOptions) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, ErrBadURL
	}
	if opt.Parallel < 1 {
		return nil, errors.New("at least one request at a time")
	}
	if opt.Allow == nil {
		return nil, errors.New("importkit: a client needs its policy")
	}
	if opt.Transport == nil {
		opt.Transport = http.DefaultTransport
	}
	if opt.Chunk <= 0 {
		opt.Chunk = ChunkSize
	}
	if opt.Sleep == nil {
		opt.Sleep = sleepCtx
	}
	c := &Client{base: u, opt: opt, slots: make(chan struct{}, opt.Parallel)}
	c.http = &http.Client{
		Transport: readOnly{next: opt.Transport, allow: opt.Allow},
		// A redirect is followed only on the same server, where the
		// credentials may go; never with a changed method.
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 || r.URL.Host != u.Host || r.URL.Scheme != u.Scheme {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	return c, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// URL is an address on the source from a path ("/remote.php/dav/...").
func (c *Client) URL(p string) string { return c.base.String() + p }

// HTTP is the plain client under Do, read-only like it, for callers that
// build their own requests (tests prove the refusal holds there too).
func (c *Client) HTTP() *http.Client { return c.http }

// Request is one call: its method, path (already escaped, with any
// query), headers and the body of a query.
type Request struct {
	Method string
	Path   string
	Header map[string]string
	Body   string
}

// Do sends a request and returns the response with its body open, when
// the status is one of ok; any other status is an error naming it. A 429
// or 503 is retried after a pause; so is a dropped connection. The caller
// closes the body; the slot it held is freed when it does.
func (c *Client) Do(ctx context.Context, rq Request, ok ...int) (*http.Response, error) {
	pause := firstPause
	for attempt := 0; ; attempt++ {
		select {
		case c.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		res, err := c.once(ctx, rq)
		if err == nil {
			for _, s := range ok {
				if res.StatusCode == s {
					res.Body = &slotBody{ReadCloser: res.Body, free: func() { <-c.slots }}
					return res, nil
				}
			}
		}
		<-c.slots
		retry := false
		var wait time.Duration
		switch {
		case errors.Is(err, ErrWriteMethod) || ctx.Err() != nil:
			return nil, err
		case err != nil:
			retry, wait = true, pause
		case res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable:
			retry, wait = true, max(pause, retryAfter(res.Header.Get("Retry-After")))
		}
		if err == nil {
			io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
			res.Body.Close()
			if !retry {
				return nil, &StatusError{Method: rq.Method, Path: rq.Path, Status: res.StatusCode}
			}
		}
		if attempt >= maxRetries {
			if err != nil {
				return nil, err
			}
			return nil, &StatusError{Method: rq.Method, Path: rq.Path, Status: res.StatusCode}
		}
		if err := c.opt.Sleep(ctx, wait); err != nil {
			return nil, err
		}
		pause *= 2
	}
}

func (c *Client) once(ctx context.Context, rq Request) (*http.Response, error) {
	var body io.Reader
	if rq.Body != "" {
		body = strings.NewReader(rq.Body)
	}
	r, err := http.NewRequestWithContext(ctx, rq.Method, c.URL(rq.Path), body)
	if err != nil {
		return nil, err
	}
	if c.opt.Auth != nil {
		c.opt.Auth(r)
	}
	r.Header.Set("User-Agent", "Hearth importer")
	for k, v := range c.opt.Header {
		r.Header.Set(k, v)
	}
	for k, v := range rq.Header {
		r.Header.Set(k, v)
	}
	return c.http.Do(r)
}

// retryAfter reads a Retry-After of seconds (a date is taken as "a while").
func retryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
		return min(time.Duration(n)*time.Second, 5*time.Minute)
	}
	return 30 * time.Second
}

// slotBody frees the request's slot when its body is closed, so a long
// download holds its slot for as long as it runs.
type slotBody struct {
	io.ReadCloser
	free func()
	done bool
}

func (b *slotBody) Close() error {
	err := b.ReadCloser.Close()
	if !b.done {
		b.done = true
		b.free()
	}
	return err
}

// StatusError is an answer the importer did not expect.
type StatusError struct {
	Method, Path string
	Status       int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: the server answered %d", e.Method, e.Path, e.Status)
}

// IsStatus reports whether err is an answer with this status.
func IsStatus(err error, status int) bool {
	var s *StatusError
	return errors.As(err, &s) && s.Status == status
}
