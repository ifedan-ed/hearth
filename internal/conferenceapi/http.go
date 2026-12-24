package conferenceapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"hearth/internal/netguard"
)

// Use fixed errors. Transport errors and provider replies may contain
// credentials, private meeting details, redirect locations or join links.
var (
	ErrUnsupported = errors.New("unsupported conference operation")
	ErrInvalid     = errors.New("invalid conference request")
	ErrAuth        = errors.New("conference authorisation required")
	ErrForbidden   = errors.New("conference permission denied")
	ErrRateLimited = errors.New("conference provider rate limited")
	ErrNotFound    = errors.New("conference resource not found")
	ErrRejected    = errors.New("conference provider rejected request")
	ErrAmbiguous   = errors.New("conference operation outcome unknown")

	// ErrNotDispatched marks a failure that preceded the meeting request.
	// Cancellation alone is ambiguous once the HTTP exchange has begun.
	ErrNotDispatched = errors.New("conference request was not sent")
)

// Client shares TLS connections across organisers. Credentials belong only
// to the individual request. There are no cookies, proxies or redirects.
type Client struct {
	http *http.Client
}

// New constructs a client for the fixed provider endpoints.
func New() *Client {
	return &Client{http: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:       netguard.Dialer(10 * time.Second).DialContext,
			ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second,
			TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}}
}

type rateLimit struct{ after time.Duration }

func (e *rateLimit) Error() string { return ErrRateLimited.Error() }
func (e *rateLimit) Unwrap() error { return ErrRateLimited }

// RetryAfter returns the provider's requested delay or zero if omitted or
// unusable. Scheduling backoff belongs to the durable queue.
func RetryAfter(err error) time.Duration {
	var limit *rateLimit
	if errors.As(err, &limit) {
		return limit.after
	}
	return 0
}

func retryDelay(value string) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(date))
	}
	return 0
}

// RFC 6750 bearer credentials are sent only in the Authorization header.
var bearer = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)

const maxReply = 1 << 20

func (c *Client) call(ctx context.Context, method, target, token string, body any, statuses ...int) (reply, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, errors.Join(ErrNotDispatched, err)
	}
	if len(token) > 16<<10 || !bearer.MatchString(token) {
		return nil, 0, ErrInvalid
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, 0, ErrInvalid
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, 0, ErrInvalid
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, errors.Join(ErrAmbiguous, ctx.Err())
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if !slices.Contains(statuses, status) {
		switch status {
		case http.StatusUnauthorized:
			return nil, status, ErrAuth
		case http.StatusForbidden:
			return nil, status, ErrForbidden
		case http.StatusNotFound:
			return nil, status, ErrNotFound
		case http.StatusTooManyRequests:
			return nil, status, &rateLimit{after: retryDelay(resp.Header.Get("Retry-After"))}
		case http.StatusRequestTimeout:
			return nil, status, ErrAmbiguous
		}
		if status >= 400 && status < 500 {
			return nil, status, ErrRejected
		}
		return nil, status, ErrAmbiguous
	}
	if status == http.StatusNoContent {
		return nil, status, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(raw) > maxReply {
		return nil, status, errors.Join(ErrAmbiguous, ctx.Err())
	}
	r, err := decodeReply(raw)
	return r, status, err
}

// reply preserves numeric IDs verbatim. Reject conflicting top-level fields
// instead of allowing their order to select an ID or join URL.
type reply map[string]json.RawMessage

func decodeReply(raw []byte) (reply, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if first, err := d.Token(); err != nil || first != json.Delim('{') {
		return nil, ErrAmbiguous
	}
	r := make(reply)
	for d.More() {
		key, err := d.Token()
		field, ok := key.(string)
		var value json.RawMessage
		if err != nil || !ok || r[field] != nil || d.Decode(&value) != nil {
			return nil, ErrAmbiguous
		}
		r[field] = value
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') ||
		len(bytes.TrimSpace(raw[d.InputOffset():])) != 0 || r["error"] != nil {
		return nil, ErrAmbiguous
	}
	return r, nil
}

func (r reply) text(name string) string {
	var value string
	if json.Unmarshal(r[name], &value) != nil {
		return ""
	}
	return value
}
