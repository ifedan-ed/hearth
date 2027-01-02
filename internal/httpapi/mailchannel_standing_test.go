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

	"hearth/internal/config"
	"hearth/internal/preview"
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
	stopDAV, err := serveStandingDAV()
	if err != nil {
		stop()
		fmt.Fprintln(os.Stderr, "httpapi tests:", err)
		os.Exit(1)
	}
	// One Generator open for the whole run: the tests' servers then share
	// PDFium's compiled code (preview's pdfStarter).
	pdfs := preview.New(preview.Config{})
	code := m.Run()
	_ = pdfs.Close()
	stopDAV()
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

// withMailChannel gives a Hearth that provisions on the throwaway Hearth
// Mail (here, or through a proxy on this machine) its channel too, as every live one has: that server signs no
// mailbox in otherwise. A test that sets up a channel itself keeps its
// own. Says whether it did; answerChannel then serves it.
func withMailChannel(t *testing.T, c *config.Config) bool {
	t.Helper()
	keyFile := os.Getenv("MAIL_TEST_HEARTH_KEY")
	if os.Getenv("MAIL_TEST_HEARTH_MAIL") == "" || keyFile == "" || !strings.HasPrefix(c.Mailboxes.ProvisionURL, "http://127.0.0.1:") || c.MailChannel.Listen != "" {
		return false
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	c.MailChannel = config.MailChannel{Listen: strings.TrimPrefix(os.Getenv("MAIL_TEST_HEARTH_URL"), "http://"), Key: strings.TrimSpace(string(raw))}
	return true
}

// answerChannel answers the mail server with h until the test ends,
// unless another Hearth of the test does already.
func answerChannel(t *testing.T, h http.Handler) {
	if standingChannel.CompareAndSwap(nil, &h) {
		t.Cleanup(func() { standingChannel.CompareAndSwap(&h, nil) })
	}
}

// ownPasswords skips a test about mailboxes that sign in with a password
// the mail server holds. Hearth Mail has none since 2026-12-10: there the
// same ground is web/e2e/mail-several.spec.ts and
// TestPhoneExchangeAccountEndToEnd.
func ownPasswords(t *testing.T) {
	t.Helper()
	if image := os.Getenv("MAIL_TEST_HEARTH_MAIL"); image != "" {
		t.Skipf("%s holds no mailbox passwords of its own", image)
	}
}

// The mail server's ActiveSync bridge is pointed at Hearth's CalDAV and
// CardDAV for the whole run as well (scripts/test.sh sets
// MAIL_TEST_HEARTH_DAV_URL; mail-server.sh makes it the server's
// HEARTH_MAIL_DAV_URL with passthrough sign-in), as a live Hearth Mail's is at
// http://hearth:8080/remote.php/dav. Nothing of Hearth runs there between
// tests, so the package answers every DAV request with 401, a Hearth that
// knows nobody; a test that proves the phone's one Exchange account lends
// it its own Hearth's handler (lendDAV).

// standingDAV is the handler a test has lent, or nil.
var standingDAV atomic.Pointer[http.Handler]

// serveStandingDAV listens where the bridge was told Hearth's DAV is, when
// it was told; otherwise it does nothing.
func serveStandingDAV() (func(), error) {
	davURL := os.Getenv("MAIL_TEST_HEARTH_DAV_URL")
	if davURL == "" {
		return func() {}, nil
	}
	at, err := url.Parse(davURL)
	if err != nil || at.Host == "" {
		return nil, fmt.Errorf("MAIL_TEST_HEARTH_DAV_URL %q: %v", davURL, err)
	}
	ln, err := net.Listen("tcp", at.Host)
	if err != nil {
		return nil, fmt.Errorf("listening where the mail server's bridge expects Hearth's DAV (%s): %w", at.Host, err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := standingDAV.Load(); h != nil {
			(*h).ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="Hearth"`)
		w.WriteHeader(http.StatusUnauthorized)
	})}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }, nil
}

// lendDAV answers the bridge's DAV requests with h until the test ends.
func lendDAV(t *testing.T, h http.Handler) {
	t.Helper()
	if os.Getenv("MAIL_TEST_HEARTH_DAV_URL") == "" {
		t.Fatal("lendDAV: MAIL_TEST_HEARTH_DAV_URL is not set, so nothing listens for the mail server's bridge")
	}
	if !standingDAV.CompareAndSwap(nil, &h) {
		t.Fatal("lendDAV: another test holds the DAV address")
	}
	t.Cleanup(func() { standingDAV.Store(nil) })
}
