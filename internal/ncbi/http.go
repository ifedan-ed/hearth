package ncbi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxAnswer bounds one answer: 200 PubMed records with abstracts are about
// 2 MB, a long PMC article's JATS 1 to 5 MB.
const maxAnswer = 32 << 20

// retries is how often a request told to slow down is sent again.
const retries = 3

// How long answers are kept.
const (
	searchFor  = 10 * time.Minute
	recordFor  = 7 * 24 * time.Hour
	idsFor     = 30 * 24 * time.Hour
	missingFor = time.Hour // a PMID or DOI that does not exist (yet)
)

// call is one GET to a service.
type call struct {
	service string
	url     string
	accept  string
	limiter Limiter
	// cacheFor: 0 is not cached.
	cacheFor time.Duration
	// keep, when set, says whether an answer may be cached: a service
	// that answers its own failure with 200 (ESpell) is not kept as if it
	// were the answer.
	keep func(body []byte) bool
	// decode reads the answer when the caller must check it before it
	// can be shared. An unreadable cached answer is a miss. An unreadable
	// fresh answer fails the call and is never stored.
	decode func(body []byte) error
}

// eutils is a call to an E-utility (esearch, esummary, efetch) with the
// parameters NCBI asks every client to send.
func (c *Client) eutils(service, utility string, q url.Values, cacheFor time.Duration) call {
	q.Set("tool", c.cfg.Tool)
	if c.cfg.Email != "" {
		q.Set("email", c.cfg.Email)
	}
	if c.key != "" {
		q.Set("api_key", c.key)
	}
	return call{service: service, url: c.cfg.EutilsURL + "/" + utility + ".fcgi?" + q.Encode(), limiter: c.ncbiLimit, cacheFor: cacheFor}
}

// cacheKey hides the API key: it is part of the address but must not be
// part of a key someone reading Valkey sees.
func cacheKey(u string) string {
	if i := strings.Index(u, "api_key="); i >= 0 {
		end := strings.IndexByte(u[i:], '&')
		if end < 0 {
			u = u[:i]
		} else {
			u = u[:i] + u[i+end+1:]
		}
	}
	h := sha256.Sum256([]byte(u))
	return "ncbi:" + hex.EncodeToString(h[:16])
}

// get sends the call (through the cache, the limiter, and retries when
// the service asks to slow down or an answer is cut off) and returns the
// answer's body.
func (c *Client) get(ctx context.Context, k call) ([]byte, error) {
	key := cacheKey(k.url)
	if k.cacheFor > 0 && c.cache != nil {
		if b, ok := c.cache.Get(ctx, key); ok && (k.decode == nil || k.decode(b) == nil) {
			return b, nil
		}
	}
	var last error
	for attempt := 0; attempt <= retries; attempt++ {
		if err := k.limiter.Wait(ctx); err != nil {
			return nil, err
		}
		body, wait, err := c.once(ctx, k)
		if err == nil {
			if k.decode != nil {
				if err := k.decode(body); err != nil {
					return nil, err
				}
			}
			if k.cacheFor > 0 && c.cache != nil && (k.keep == nil || k.keep(body)) {
				c.cache.Set(ctx, key, body, k.cacheFor)
			}
			return body, nil
		}
		if wait == 0 {
			return nil, err
		}
		last = err
		// Told to slow down: wait as asked (or a growing pause), then again.
		if wait < 0 {
			wait = time.Duration(1<<attempt) * 500 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	if last != nil {
		return nil, errors.Join(ErrBusy, last)
	}
	return nil, ErrBusy
}

// read sends the call and reads its answer with parse. Only an answer that
// could be read is kept; "not there" and "not open" are answers too.
func read[T any](ctx context.Context, c *Client, k call, parse func(body []byte) (T, error)) (T, error) {
	var out T
	var said error
	k.decode = func(body []byte) error {
		out, said = parse(body)
		if errors.Is(said, ErrNotFound) || errors.Is(said, ErrNotOpen) {
			return nil
		}
		return said
	}
	if _, err := c.get(ctx, k); err != nil {
		var none T
		return none, err
	}
	return out, said
}

// once sends one request. A non-zero wait means "slow down and try again"
// (negative: no time was given).
func (c *Client) once(ctx context.Context, k call) ([]byte, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, 0, err
	}
	if k.accept != "" {
		req.Header.Set("Accept", k.accept)
	}
	// Crossref asks for a User-Agent naming the tool and a contact.
	ua := c.cfg.Tool
	if c.cfg.CrossrefMailto != "" {
		ua += " (mailto:" + c.cfg.CrossrefMailto + ")"
	}
	req.Header.Set("User-Agent", ua)
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, &Error{Service: k.service, Message: "could not be reached (" + shortErr(err) + ")"}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		// The connection dropped mid-answer (NCBI's servers do now and
		// then): every call is a GET, so it is asked again after a short
		// pause, as for "slow down"; given up as busy after the retries.
		return nil, -1, &Error{Service: k.service, Status: resp.StatusCode, Message: "the answer was cut off"}
	}
	if len(body) > maxAnswer {
		return nil, 0, &Error{Service: k.service, Status: resp.StatusCode, Message: "the answer is too large"}
	}
	// A person's own key that NCBI refuses (it answers 400 with "API key
	// invalid") is theirs to replace: said as such, never retried.
	if c.personal && resp.StatusCode >= 400 && strings.Contains(strings.ToLower(serviceMessage(body)), "api key") {
		return nil, 0, ErrPersonalKey
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable:
		return nil, retryAfter(resp.Header.Get("Retry-After")), &Error{Service: k.service, Status: resp.StatusCode, Message: "asked to slow down"}
	case resp.StatusCode == http.StatusNotFound:
		return nil, 0, ErrNotFound
	case resp.StatusCode >= 400:
		return nil, 0, &Error{Service: k.service, Status: resp.StatusCode, Message: serviceMessage(body)}
	}
	// E-utilities answer some refusals with 200 and an error in the body.
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte(`{"error"`)) {
		msg := serviceMessage(body)
		if c.personal && strings.Contains(strings.ToLower(msg), "api key") {
			return nil, 0, ErrPersonalKey
		}
		if strings.Contains(strings.ToLower(msg), "rate limit") {
			return nil, -1, &Error{Service: k.service, Status: resp.StatusCode, Message: msg}
		}
		return nil, 0, &Error{Service: k.service, Status: resp.StatusCode, Message: msg}
	}
	// A search PubMed itself failed comes with 200 too, and no count: it is
	// asked again, never read as "nothing found".
	if bytes.Contains(body, []byte(`"esearchresult":{"ERROR":`)) {
		return nil, -1, &Error{Service: k.service, Status: resp.StatusCode, Message: "the search failed there"}
	}
	return body, 0, nil
}

// retryAfter reads Retry-After in seconds (capped at 10 s); -1 when
// absent.
func retryAfter(v string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return -1
	}
	// "0" still means "slow down": a short pause.
	return max(min(time.Duration(n)*time.Second, 10*time.Second), 100*time.Millisecond)
}

// serviceMessage is the gist of an error answer: a JSON "error" or
// "message", else the start of the text.
func serviceMessage(body []byte) string {
	s := string(body)
	for _, field := range []string{`"error":"`, `"message":"`} {
		if i := strings.Index(s, field); i >= 0 {
			rest := s[i+len(field):]
			if j := strings.IndexByte(rest, '"'); j >= 0 {
				return rest[:j]
			}
		}
	}
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	if strings.HasPrefix(s, "<") {
		return "an unexpected page"
	}
	return s
}

// shortErr is a network error without the address (which may hold the
// API key).
func shortErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}
