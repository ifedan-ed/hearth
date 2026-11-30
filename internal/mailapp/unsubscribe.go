package mailapp

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hearth/internal/fault"
)

// OneClickUnsubscribe leaves a mailing list the RFC 8058 way: a POST of
// "List-Unsubscribe=One-Click" to the list's https link. Hearth sends it
// (not the browser, which could not without the list's CORS), only to
// https addresses on the internet (netguard), without cookies or a
// referrer, and follows no redirect: the list must answer itself.
func (s *Service) OneClickUnsubscribe(ctx context.Context, link string) error {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fault.New(400, "bad_link", "This unsubscribe link cannot be used")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Transport: s.transport, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fault.New(502, "unsubscribe_failed", "The mailing list could not be reached")
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fault.New(502, "unsubscribe_refused", "The mailing list refused the request")
	}
	return nil
}
