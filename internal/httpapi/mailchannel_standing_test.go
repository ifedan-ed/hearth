package httpapi_test

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

// The throwaway mail server is pointed at Hearth's channel for the whole
// run (scripts/test.sh sets MAIL_TEST_HEARTH_URL and MAIL_TEST_HEARTH_KEY
// for every run), and a Hearth Mail build with the channel asks it about
// every sender it scores and, from step 3 on, about every password it
// does not hold, a wrong one included. With nothing listening there that
// is "Hearth unreachable": a temporary failure (HTTP 503, IMAP
// [UNAVAILABLE]) where a test expects a wrong password's 401, and a log
// line for every delivered message. A live Hearth's channel is always
// up, so the package keeps one listener there for its whole life too.
//
// By default it answers as a Hearth that knows nobody: no known senders,
// no people, every password wrong. A test that proves the channel lends
// it its own Hearth's handler for its duration (lendChannel).

// standingChannel is the handler a test has lent, or nil.
var standingChannel atomic.Pointer[http.Handler]

func TestMain(m *testing.M) {
	stop, err := serveStandingChannel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "httpapi tests:", err)
		os.Exit(1)
	}
	code := m.Run()
	stop()
	os.Exit(code)
}

// serveStandingChannel listens where the mail server was told Hearth is,
// when it was told; otherwise it does nothing.
func serveStandingChannel() (func(), error) {
	hearthURL, keyFile := os.Getenv("MAIL_TEST_HEARTH_URL"), os.Getenv("MAIL_TEST_HEARTH_KEY")
	if hearthURL == "" {
		return func() {}, nil
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("MAIL_TEST_HEARTH_KEY: %w", err)
	}
	key := []byte("Bearer " + strings.TrimSpace(string(raw)))
	at, err := url.Parse(hearthURL)
	if err != nil || at.Host == "" {
		return nil, fmt.Errorf("MAIL_TEST_HEARTH_URL %q: %v", hearthURL, err)
	}
	ln, err := net.Listen("tcp", at.Host)
	if err != nil {
		return nil, fmt.Errorf("listening where the mail server expects Hearth (%s): %w", at.Host, err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := standingChannel.Load(); h != nil {
			(*h).ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), key) != 1:
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"unauthorized"}`)
		case r.URL.Path == "/internal/mail/auth":
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"invalid"}`)
		case r.URL.Path == "/internal/mail/contacts/known":
			fmt.Fprint(w, `{"known":[]}`)
		case r.URL.Path == "/internal/mail/people":
			fmt.Fprint(w, `{"people":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"not_found"}`)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }, nil
}

// lendChannel answers the mail server's questions with h until the test
// ends. Tests that lend it never run in parallel (none here do).
func lendChannel(t *testing.T, h http.Handler) {
	t.Helper()
	if os.Getenv("MAIL_TEST_HEARTH_URL") == "" {
		t.Fatal("lendChannel: MAIL_TEST_HEARTH_URL is not set, so nothing listens for the mail server")
	}
	if !standingChannel.CompareAndSwap(nil, &h) {
		t.Fatal("lendChannel: another test holds the channel")
	}
	t.Cleanup(func() { standingChannel.Store(nil) })
}
