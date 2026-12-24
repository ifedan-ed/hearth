package linkfetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

const onePixel = "\x89PNG\r\n\x1a\n and the rest of a picture"

// previewSite serves h, and a fetcher that takes it for the internet and
// http for https (the test's machine has neither), the judge of addresses
// still at work.
func previewSite(t *testing.T, h http.HandlerFunc) (*Fetcher, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	d := &dns{answers: map[string][]netip.Addr{"inside.test": {netip.MustParseAddr("127.0.0.2")}}}
	f := NewWith(judge, d.lookup, time.Second)
	f.lax = true
	return f, srv.URL
}

func TestPreview(t *testing.T) {
	big := strings.Repeat("x", PreviewPicture+1)
	var agents []string
	f, base := previewSite(t, func(w http.ResponseWriter, r *http.Request) {
		if c := r.Header.Get("Cookie"); c != "" {
			t.Errorf("%s got a cookie: %s", r.URL.Path, c)
		}
		agents = append(agents, r.UserAgent())
		page := func(s string) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			http.SetCookie(w, &http.Cookie{Name: "seen", Value: "1", Path: "/"})
			_, _ = w.Write([]byte(s))
		}
		switch r.URL.Path {
		case "/og":
			page(`<html><head><title>Plain</title><meta name=description content="Plain words">
				<meta property="og:title" content="Kinder  Scout"><meta property='og:description' content="The Peak District&#39;s highest point">
				<meta property="og:site_name" content="Hills"><meta property="og:image" content="/p.png"></head>
				<body><meta property="og:title" content="not this"></body>`)
		case "/plain":
			page(`<TITLE> A
				page </TITLE><meta content="Its words" name=description>` + strings.Repeat("<p>long</p>", 100_000))
		case "/latin":
			w.Header().Set("Content-Type", "text/html; charset=iso-8859-1")
			_, _ = w.Write([]byte("<title>Caf\xe9</title>"))
		case "/long":
			page("<title>" + strings.Repeat("é", 400) + "</title>")
		case "/empty":
			page("<body>no words of its own</body>")
		case "/svg", "/toobig", "/inside", "/gone":
			page(`<title>T</title><meta property="og:image" content="` + map[string]string{"/svg": "/x.svg", "/toobig": "/big.png", "/inside": "http://inside.test/p.png", "/gone": "/none.png"}[r.URL.Path] + `">`)
		case "/p.png":
			_, _ = w.Write([]byte(onePixel))
		case "/x.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
		case "/big.png":
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n" + big))
		case "/file":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-"))
		case "/hop":
			http.Redirect(w, r, "/og", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/to-inside":
			http.Redirect(w, r, "http://inside.test/secret", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	host := func() string { u, _ := url.Parse(base); return u.Hostname() }()
	for path, want := range map[string]Preview{
		"/og":     {Title: "Kinder Scout", Text: "The Peak District's highest point", Site: "Hills", Picture: []byte(onePixel), Mime: "image/png"},
		"/hop":    {Title: "Kinder Scout", Text: "The Peak District's highest point", Site: "Hills", Picture: []byte(onePixel), Mime: "image/png"},
		"/plain":  {Title: "A page", Text: "Its words", Site: host},
		"/latin":  {Title: "Café", Site: host},
		"/long":   {Title: strings.Repeat("é", 199) + "…", Site: host},
		"/svg":    {Title: "T", Site: host},
		"/toobig": {Title: "T", Site: host},
		"/inside": {Title: "T", Site: host},
		"/gone":   {Title: "T", Site: host},
	} {
		got, err := f.PreviewOf(context.Background(), base+path)
		if err != nil || got.Title != want.Title || got.Text != want.Text || got.Site != want.Site || got.Mime != want.Mime || string(got.Picture) != string(want.Picture) {
			t.Errorf("%s: %q %q %q %s %d bytes, %v", path, got.Title, got.Text, got.Site, got.Mime, len(got.Picture), err)
		}
	}
	for path, want := range map[string]error{"/empty": ErrNotPage, "/file": ErrNotPage, "/loop": ErrRedirects, "/to-inside": ErrPrivate} {
		_, err := f.PreviewOf(context.Background(), base+path)
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
		if err != nil && strings.Contains(err.Error(), host) {
			t.Errorf("%s: the refusal names the address: %v", path, err)
		}
	}
}

// Outside tests: https on its port alone, at the first address and at a
// redirect, before anything is resolved or dialled.
func TestPreviewStrict(t *testing.T) {
	d := &dns{answers: map[string][]netip.Addr{"example.test": {testServer}, "inside.test": {netip.MustParseAddr("10.0.0.5")}}}
	f := NewWith(judge, d.lookup, time.Second)
	for raw, want := range map[string]error{
		"http://example.test/a":       ErrScheme,
		"https://example.test:8443/a": ErrScheme,
		"https://me:pw@example.test/": ErrCredentials,
		"ftp://example.test/":         ErrScheme,
		"https://10.0.0.5/":           ErrPrivate,
		"https://[::1]/":              ErrPrivate,
		"https://inside.test/":        ErrPrivate,
		"nothing":                     ErrAddress,
	} {
		if _, err := f.PreviewOf(context.Background(), raw); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", raw, err, want)
		}
	}
	for raw, ok := range map[string]bool{"https://a.test/": true, "HTTPS://a.test:443/x": true, "http://a.test/": false, "https://a.test:444/": false} {
		u, _ := url.Parse(raw)
		if err := f.strict(u); (err == nil) != ok {
			t.Errorf("redirect to %s: %v", raw, err)
		}
	}
	if New(false).lax {
		t.Error("a deployment's fetcher is lax")
	}
}

func TestPreviewIsShort(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the limit")
	}
	f, base := previewSite(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(20 * time.Second):
		}
	})
	start := time.Now()
	if _, err := f.PreviewOf(context.Background(), base); err == nil {
		t.Fatal("a silent page gave a preview")
	}
	if d := time.Since(start); d > previewTime+3*time.Second {
		t.Fatalf("waited %s", d)
	}
}
