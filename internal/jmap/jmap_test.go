package jmap

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeServer is a JMAP server answering the session, the API (echoing the
// method names), uploads, downloads and a push stream; it accepts only
// the token "good" and counts sign-in attempts.
func fakeServer(t *testing.T, sessionHost string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var tries atomic.Int32
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	host := srv.URL
	if sessionHost != "" {
		host = sessionHost
	}
	authed := func(w http.ResponseWriter, r *http.Request) bool {
		tries.Add(1)
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /.well-known/jmap", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"capabilities":    map[string]any{CapCore: map[string]any{}, CapMail: map[string]any{}},
			"accounts":        map[string]any{"A1": map[string]any{"name": "ann@example.org", "isPersonal": true}},
			"primaryAccounts": map[string]string{CapMail: "A1"},
			"username":        "ann@example.org",
			"apiUrl":          host + "/api",
			"uploadUrl":       host + "/up/{accountId}",
			"downloadUrl":     host + "/down/{accountId}/{blobId}/{name}?type={type}",
			"eventSourceUrl":  host + "/push?types={types}&closeafter={closeafter}&ping={ping}",
			"state":           "s1",
		})
	})
	mux.HandleFunc("POST /api", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		var req Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		out := Response{SessionState: "s1"}
		for _, c := range req.MethodCalls {
			if c.Name == "Fail/get" {
				out.MethodResponses = append(out.MethodResponses, Call("error", map[string]string{"type": "cannotCalculateChanges"}, c.ID))
				continue
			}
			out.MethodResponses = append(out.MethodResponses, Call(c.Name, map[string]any{"echo": c.Name}, c.ID))
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /up/A1", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(Blob{AccountID: "A1", BlobID: "B-" + string(b), Type: r.Header.Get("Content-Type"), Size: int64(len(b))})
	})
	mux.HandleFunc("GET /down/A1/B1/blob", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "hello")
	})
	mux.HandleFunc("GET /push", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		if r.URL.Query().Get("types") != "Email,Mailbox" || r.URL.Query().Get("closeafter") != "no" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": ping\n\nevent: state\ndata: {\"@type\":\"StateChange\",\"changed\":{\"A1\":{\"Email\":\"e2\"}}}\n\nevent: state\ndata: broken\n\n")
	})
	t.Cleanup(srv.Close)
	return srv, &tries
}

// tokens hands out "stale" first and "good" once a refresh is asked for,
// as an OAuth access token that expired early would.
func tokens() AuthFunc {
	var refreshed atomic.Bool
	return func(_ context.Context, refresh bool) (string, error) {
		if refresh {
			refreshed.Store(true)
		}
		if refreshed.Load() {
			return "Bearer good", nil
		}
		return "Bearer stale", nil
	}
}

// zeros is a body without end.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// TestUploadStream: an upload that comes as a stream goes out whole, also
// when the first try's token is refused; one over the limit is refused
// before the mail server is asked; and no temporary file stays behind.
func TestUploadStream(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	srv, tries := fakeServer(t, "")
	n := 0
	c := NewHTTPConn(srv.URL+"/.well-known/jmap", func(_ context.Context, refresh bool) (string, error) {
		// The session's request is let in, the upload's first try is not.
		if n++; n == 1 || refresh {
			return "Bearer good", nil
		}
		return "Bearer stale", nil
	}, http.DefaultTransport)
	ctx := context.Background()
	want := strings.Repeat("0123456789", 20_000)
	b, err := c.Upload(ctx, "A1", "text/plain", io.MultiReader(strings.NewReader(want)))
	if err != nil || b.BlobID != "B-"+want {
		t.Fatalf("a streamed upload: %v, %d bytes of %d", err, b.Size, len(want))
	}
	if b, err := c.Upload(ctx, "A1", "text/plain", io.MultiReader()); err != nil || b.Size != 0 {
		t.Fatalf("an empty upload: %v %+v", err, b)
	}
	before := tries.Load()
	if _, err := c.Upload(ctx, "A1", "", io.LimitReader(zeros{}, MaxUpload+1)); !errors.Is(err, ErrUploadSize) || tries.Load() != before {
		t.Fatalf("an upload over the limit: %v, %d requests", err, tries.Load()-before)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestHTTPConn(t *testing.T) {
	srv, tries := fakeServer(t, "")
	c := NewHTTPConn(srv.URL+"/.well-known/jmap", tokens(), http.DefaultTransport)
	ctx := context.Background()

	s, err := c.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.MailAccount() != "A1" || !s.Supports(CapMail) || s.Supports(CapSieve) || len(s.Raw) == 0 {
		t.Fatalf("session: %+v", s)
	}
	if n := tries.Load(); n != 2 {
		t.Fatalf("a refused token is renewed once: %d tries", n)
	}

	r, err := Run(ctx, c, Using, Call("Mailbox/get", map[string]any{"accountId": "A1"}, "m"), Call("Fail/get", nil, "f"))
	if err != nil {
		t.Fatal(err)
	}
	var echo struct{ Echo string }
	if err := r.Get("m", &echo); err != nil || echo.Echo != "Mailbox/get" {
		t.Fatalf("m: %v %+v", err, echo)
	}
	if err := r.Get("f", nil); !IsCannotCalculate(err) {
		t.Fatalf("f: %v", err)
	}
	if err := r.Get("missing", nil); err == nil {
		t.Fatal("a missing call id is an error")
	}

	b, err := c.Upload(ctx, "A1", "text/plain", strings.NewReader("x"))
	if err != nil || b.BlobID != "B-x" || b.Type != "text/plain" {
		t.Fatalf("upload: %v %+v", err, b)
	}
	if _, err := c.Upload(ctx, "other", "", strings.NewReader("x")); err == nil {
		t.Fatal("upload to an account outside the session")
	}
	rc, typ, err := c.Download(ctx, "A1", "B1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(rc)
	rc.Close()
	if string(body) != "hello" || typ != "text/plain" {
		t.Fatalf("download: %q %q", body, typ)
	}

	var got []StateChange
	err = c.Watch(ctx, []string{"Email", "Mailbox"}, func(sc StateChange) { got = append(got, sc) })
	if err == nil || len(got) != 2 || got[0]["A1"]["Email"] != "e2" || got[1] != nil {
		t.Fatalf("watch: %v %v", err, got)
	}
}

func TestSessionPointingElsewhereRefused(t *testing.T) {
	srv, _ := fakeServer(t, "https://evil.example")
	c := NewHTTPConn(srv.URL+"/.well-known/jmap", func(context.Context, bool) (string, error) { return "Bearer good", nil }, http.DefaultTransport)
	if _, err := c.Session(context.Background()); err == nil || !strings.Contains(err.Error(), "another server") {
		t.Fatalf("got %v", err)
	}
}

func TestUnauthorized(t *testing.T) {
	srv, _ := fakeServer(t, "")
	c := NewHTTPConn(srv.URL+"/.well-known/jmap", func(context.Context, bool) (string, error) { return "Bearer bad", nil }, http.DefaultTransport)
	if _, err := c.Session(context.Background()); err != ErrUnauthorized {
		t.Fatalf("got %v", err)
	}
}

func TestInvocationJSON(t *testing.T) {
	in := Call("Email/get", map[string]any{"ids": []string{"a"}}, "0")
	raw, err := json.Marshal(in)
	if err != nil || string(raw) != `["Email/get",{"ids":["a"]},"0"]` {
		t.Fatalf("%s %v", raw, err)
	}
	var out Invocation
	if err := json.Unmarshal(raw, &out); err != nil || out.Name != "Email/get" || out.ID != "0" || string(out.Args) != `{"ids":["a"]}` {
		t.Fatalf("%+v %v", out, err)
	}
	res := SetResult{NotUpdated: map[string]SetError{"e1": {Type: "notFound"}}}
	if res.Err() == nil || (SetResult{}).Err() != nil {
		t.Fatal("SetResult.Err")
	}
}

// A busy server (429) is a BusyError with the wait it named, from the
// session and from the API alike, never a failure that reads as broken.
func TestBusyServer(t *testing.T) {
	var sessionBusy atomic.Bool
	sessionBusy.Store(true)
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("GET /.well-known/jmap", func(w http.ResponseWriter, r *http.Request) {
		if sessionBusy.Load() {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"capabilities":    map[string]any{CapCore: map[string]any{}, CapMail: map[string]any{}},
			"accounts":        map[string]any{"A1": map[string]any{"name": "ann@example.org", "isPersonal": true}},
			"primaryAccounts": map[string]string{CapMail: "A1"},
			"apiUrl":          srv.URL + "/api", "state": "s1", "username": "ann@example.org",
		})
	})
	mux.HandleFunc("POST /api", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	c := NewHTTPConn(srv.URL+"/.well-known/jmap", func(context.Context, bool) (string, error) { return "Bearer good", nil }, http.DefaultTransport)
	_, err := c.Session(context.Background())
	var busy *BusyError
	if !errors.As(err, &busy) || busy.After != 7*time.Second {
		t.Fatalf("session: got %v", err)
	}
	sessionBusy.Store(false)
	_, err = c.Do(context.Background(), []byte(`{"using":[],"methodCalls":[]}`))
	if !errors.As(err, &busy) || busy.After != 0 {
		t.Fatalf("api: got %v", err)
	}
}

// A marketing message whose HTML document came labelled text/plain is
// read as HTML; plain text that only mentions a tag stays text, and a
// real text/html part is HTML as before.
func TestTextHTMLInPlainPart(t *testing.T) {
	const doc = "\r\n<!DOCTYPE html><html><head><style>* { box-sizing: border-box; } body { margin: 0; }</style></head>" +
		`<body><div data-block="image"><img src="https://d1.cloudfront.example/logo.png"></div><p>Please ignore our email from Friday.</p></body></html>`
	mail := func(typ, value string) Email {
		return Email{TextBody: []BodyPart{{PartID: "1", Type: typ}}, BodyValues: map[string]BodyValue{"1": {Value: value}}}
	}
	for _, c := range []struct {
		name, typ, value string
		html             bool
	}{
		{"document as text/plain", "text/plain", doc, true},
		{"html element mid-text", "text/plain", "Forwarded:\n<html lang=\"en\"><body>x</body></html>", true},
		{"plain text mentioning a tag", "text/plain", "Use <b> for bold, and a < b.\n<html> starts a page.", false},
		{"text/html part", "text/html", "<p>Hi</p>", true},
		{"plain text", "text/plain", "Hello,\nsee you.", false},
	} {
		text, html := mail(c.typ, c.value).Text()
		if html != c.html || text != c.value {
			t.Errorf("%s: html %v, want %v (text %q)", c.name, html, c.html, text)
		}
	}
}
