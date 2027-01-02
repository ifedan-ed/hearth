package proofing

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// standIn answers as LanguageTool's /v2 does (the shapes of its 6.x
// answers), counting the language list's requests.
func standIn(t *testing.T, listed *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/languages":
			listed.Add(1)
			_, _ = w.Write([]byte(`[{"name":"German (Germany)","code":"de","longCode":"de-DE"},{"name":"English (US)","code":"en","longCode":"en-US"}]`))
		case "/v2/check":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("text") == "fail" {
				http.Error(w, "boom", 500)
				return
			}
			lang := `{"name":"English (US)","code":"en-US","detectedLanguage":{"name":"English (US)","code":"en-US"}}`
			_, _ = w.Write([]byte(`{"language":` + lang + `,"matches":[` +
				`{"message":"Possible spelling mistake found.","shortMessage":"Spelling mistake","offset":5,"length":4,` +
				`"replacements":[{"value":"this"},{"value":"thus"},{"value":"thin"},{"value":"tis"},{"value":"thins"},{"value":"thigh"}],` +
				`"rule":{"id":"MORFOLOGIK_RULE_EN_US","issueType":"misspelling","description":"x","urls":[{"value":"https://x"}]},"sentence":"long"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestCheck: findings come back with their place, message, at most five
// replacements and their kind; the language list is asked once and
// kept; a language the server lacks is refused before any check; text
// over the limit is refused; a failing server is ErrUnavailable; no URL
// gives the "not set up" refusal.
func TestCheck(t *testing.T) {
	var listed atomic.Int32
	c := New(standIn(t, &listed).URL)
	ctx := context.Background()
	res, err := c.Check(ctx, "Fix thsi now", "en-US")
	if err != nil || len(res.Findings) != 1 || res.ProofingLanguage.Code != "en-US" {
		t.Fatalf("%+v %v", res, err)
	}
	f := res.Findings[0]
	if f.Offset != 5 || f.Length != 4 || f.Kind != "misspelling" || len(f.Replacements) != maxReplacements || f.Replacements[0] != "this" {
		t.Fatalf("finding %+v", f)
	}
	if _, err := c.Check(ctx, "again", "de-DE"); err != nil {
		t.Fatal(err)
	}
	if n := listed.Load(); n != 1 {
		t.Fatalf("languages asked %d times", n)
	}
	if _, err := c.Check(ctx, "x", "xx-YY"); err == nil {
		t.Fatal("an unknown language was checked")
	}
	if _, err := c.Check(ctx, strings.Repeat("a", MaxText+1), "auto"); err == nil {
		t.Fatal("too long")
	}
	if res, err := c.Check(ctx, "  ", "auto"); err != nil || len(res.Findings) != 0 {
		t.Fatalf("blank: %+v %v", res, err)
	}
	if _, err := c.Check(ctx, "fail", "auto"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("failing server: %v", err)
	}
	var off *Client
	if _, err := off.Check(ctx, "x", "auto"); !errors.Is(err, ErrOff) {
		t.Fatalf("not set up: %v", err)
	}
	if New("") != nil {
		t.Fatal("an empty URL is a client")
	}
}

// A server that takes the question and does not answer holds nobody up:
// who leaves is let go at once, it is asked once however many wait, and
// after a failure it is left alone for a moment.
func TestLanguagesOfAHangingServer(t *testing.T) {
	var listed atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listed.Add(1)
		<-release
		http.Error(w, "boom", 500)
	}))
	defer srv.Close()
	c := New(srv.URL)
	waiting := make(chan error, 1)
	go func() { _, err := c.Languages(t.Context()); waiting <- err }()
	for listed.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	ctx, leave := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer leave()
	left := make(chan error, 1)
	go func() { _, err := c.Languages(ctx); left <- err }()
	select {
	case err := <-left:
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("who left: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("who left still waits")
	}
	close(release)
	if err := <-waiting; !errors.Is(err, ErrUnavailable) {
		t.Fatalf("who waited: %v", err)
	}
	if _, err := c.Languages(t.Context()); !errors.Is(err, ErrUnavailable) || listed.Load() != 1 {
		t.Fatalf("after the failure: %v, asked %d times", err, listed.Load())
	}
}
