package observe

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/httpapi"
)

// collector stands in for GlitchTip: it keeps every envelope posted to it.
type collector struct {
	mu   sync.Mutex
	got  []string
	srv  *httptest.Server
	seen chan struct{}
}

func newCollector(t *testing.T) *collector {
	c := &collector{seen: make(chan struct{}, 10)}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.got = append(c.got, string(b))
		c.mu.Unlock()
		select {
		case c.seen <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *collector) dsn(project string) string {
	return strings.Replace(c.srv.URL, "http://", "http://publickey@", 1) + "/" + project
}

func (c *collector) wait(t *testing.T) string {
	select {
	case <-c.seen:
	case <-time.After(5 * time.Second):
		t.Fatal("no report arrived")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got[len(c.got)-1]
}

func TestErrorLinesAreReportedWithoutSecrets(t *testing.T) {
	c := newCollector(t)
	rep, err := NewReporter(c.dsn("18"), "test")
	if err != nil {
		t.Fatal(err)
	}
	log := Logger("info", rep)
	log.Info("an ordinary line")
	log.Error("saving failed", "err", "boom for dan@example.com", "user", 7, "token", strings.Repeat("A", 40))
	rep.Flush()
	body := c.wait(t)
	if !strings.Contains(body, "saving failed") || !strings.Contains(body, "boom for [redacted]") {
		t.Fatalf("report: %s", body)
	}
	if strings.Contains(body, "dan@example.com") || strings.Contains(body, strings.Repeat("A", 40)) || strings.Contains(body, `"user"`) {
		t.Fatalf("a secret or a person reached the report: %s", body)
	}
	if strings.Contains(body, "an ordinary line") {
		t.Fatal("info lines are not reports")
	}
}

func TestWebErrorsForwardedAndLimited(t *testing.T) {
	c := newCollector(t)
	w, err := NewWebErrors(c.dsn("17"), "test")
	if err != nil {
		t.Fatal(err)
	}
	w.Report(context.Background(), httpapi.ClientError{Message: "x is undefined", Path: "/teams/4?secret=1"})
	w.Flush()
	body := c.wait(t)
	if !strings.Contains(body, "x is undefined") || strings.Contains(body, "secret=1") {
		t.Fatalf("report: %s", body)
	}
	// The burst allowance is 20; the rest are dropped, not sent.
	for i := 0; i < 50; i++ {
		w.Report(context.Background(), httpapi.ClientError{Message: "loop"})
	}
	w.Flush()
	time.Sleep(200 * time.Millisecond)
	c.mu.Lock()
	n := len(c.got)
	c.mu.Unlock()
	if n > 21 {
		t.Fatalf("%d reports sent, the limit is 20 at once", n)
	}
}

func TestPrivateInvitationReports(t *testing.T) {
	c := newCollector(t)
	w, err := NewWebErrors(c.dsn("17"), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/meet/shortPrivateLink", "/p/booking/shortPrivateLink", "/s/shortPrivateLink", "/meet%2FshortPrivateLink", "/join/shortPrivateLink"} {
		w.Report(context.Background(), httpapi.ClientError{
			Message: "opening https://hearth.test/meet/shortPrivateLink?code=privateReply",
			Stack:   "at /api/v1/talk/meet/shortPrivateLink/call\nat /join/shortPrivateLink\nat /p/book/privateSlug\nat /s/privateFile",
			Path:    path,
		})
		w.Flush()
		body := c.wait(t)
		for _, marker := range []string{"shortPrivateLink", "privateReply", "privateSlug", "privateFile"} {
			if strings.Contains(body, marker) {
				t.Fatal("an invitation reached the error tracker")
			}
		}
		if !strings.Contains(body, "opening") {
			t.Fatal("missing error summary")
		}
	}
}

func TestOffWithoutDSN(t *testing.T) {
	if r, err := NewReporter("", "x"); r != nil || err != nil {
		t.Fatal("reporter without a DSN")
	}
	var w *WebErrors
	w.Report(context.Background(), httpapi.ClientError{Message: "nil is fine"})
}
