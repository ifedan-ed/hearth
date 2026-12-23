package archivebox

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"hearth/internal/netguard"
	"hearth/internal/savedpages"
	"hearth/internal/savedpages/archivebox/standin"
)

// TestPolicy: reads, a session and one address to save are all the client
// sends, whatever code asks.
func TestPolicy(t *testing.T) {
	const page = "/api/v1/core/snapshot/06abed71-6d5e-767e-8000-d8230216d2e1"
	yes := [][3]string{
		{"GET", "/api/v1/core/snapshots", ""}, {"GET", "/api/v1/core/snapshots.rss", ""}, {"GET", "/api/v1/core/tags", ""}, {"GET", page, ""}, {"GET", "/api/v1/openapi.json", ""},
		{"GET", "/snapshot/06abed71-6d5e-767e-8000-d8230216d2e1/pdf/output.pdf", ""},
		{"POST", "/api/v1/auth/browser_session", "{}"},
		{"POST", "/api/v1/cli/add", `{"depth":0,"urls":["https://example.org/a"]}`},
	}
	no := [][3]string{
		{"DELETE", page, ""}, {"PATCH", page, `{"action":"delete"}`}, {"POST", "/api/v1/core/snapshots", `{"url":"https://example.org"}`},
		{"POST", "/api/v1/cli/remove", "{}"}, {"POST", "/api/v1/cli/update", "{}"}, {"POST", "/api/v1/auth/get_api_token", "{}"},
		{"GET", "/admin/", ""}, {"GET", "/api/v1/core/snapshot/x", ""}, {"POST", "/api/v1/auth/browser_session", `{"a":1}`},
		{"POST", "/api/v1/cli/add", `{"depth":1,"urls":["https://example.org/a"]}`},
		{"POST", "/api/v1/cli/add", `{"depth":0,"urls":["https://example.org/a"],"overwrite":true}`},
		{"POST", "/api/v1/cli/add", `{"depth":0,"urls":["https://example.org/a","https://example.org/b"]}`},
		{"POST", "/api/v1/cli/add", `{"depth":0,"urls":["file:///etc/passwd"]}`},
	}
	for _, c := range yes {
		if !allowed(c[0], c[1], []byte(c[2])) {
			t.Errorf("refused: %v", c)
		}
	}
	for _, c := range no {
		if allowed(c[0], c[1], []byte(c[2])) {
			t.Errorf("allowed: %v", c)
		}
	}
}

func open(t *testing.T, o standin.Options, key string) (*standin.Server, *Client) {
	t.Helper()
	st := standin.New(o)
	srv := httptest.NewServer(st)
	t.Cleanup(srv.Close)
	c, err := Open("https://archive.example.org", srv.URL, key, true)
	if err != nil {
		t.Fatal(err)
	}
	return st, c.(*Client)
}

// walk goes through the whole list, newest first, as Load more does.
func walk(t *testing.T, c *Client) []savedpages.Page {
	t.Helper()
	var out []savedpages.Page
	cursor := ""
	for range 100 {
		b, err := c.Newest(t.Context(), cursor)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b.Pages...)
		if b.Next == "" {
			return out
		}
		if len(b.Pages) < enough {
			t.Fatalf("a part of %d pages with more to come", len(b.Pages))
		}
		cursor = b.Next
	}
	t.Fatal("the list has no end")
	return nil
}

// TestNewest: every page once and in order, through more pages of one
// second than an answer holds, and at the edges of that second.
func TestNewest(t *testing.T) {
	st, c := open(t, standin.Options{}, standin.Key)
	check := func() {
		t.Helper()
		pages := walk(t, c)
		seen := map[uuid.UUID]bool{}
		for i, p := range pages {
			if seen[p.ID] {
				t.Fatalf("%s twice", p.Title)
			}
			seen[p.ID] = true
			if i > 0 && p.SavedAt.Truncate(time.Second).After(pages[i-1].SavedAt.Truncate(time.Second)) {
				t.Fatalf("%s is newer than the one before it", p.Title)
			}
		}
		total := 0
		st.Edit(func(p []*standin.Page) []*standin.Page { total = len(p); return p })
		if len(pages) != total {
			t.Fatalf("%d pages of %d", len(pages), total)
		}
	}
	check()
	if p := walk(t, c)[0]; p.Title != standin.Garden || p.URL != "https://www.smallgardens.example/essays/a-year?from=home" || len(p.Tags) != 2 {
		t.Fatalf("the newest: %+v", p)
	}
	st.Requests()
	if _, err := c.Newest(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if l := st.Requests(); len(l) > 2 {
		t.Fatalf("the first part asked %v", l)
	}
	// Everything in one second; then every shape around the part's size.
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, n := range []int{0, 1, perPart - 1, perPart, perPart + 1, 2 * perPart, 2*perPart + 1} {
		for _, older := range []int{0, 1, perPart} {
			st.Edit(func(p []*standin.Page) []*standin.Page {
				p = slices.Clone(standin.New(standin.Options{}).Pages())[:n+older]
				for i, x := range p {
					x.Saved = at.Add(time.Duration(i) * time.Millisecond)
					if i >= n {
						x.Saved = at.Add(-time.Duration(i) * time.Hour)
					}
				}
				return p
			})
			check()
		}
	}
	for _, bad := range []string{"x", "1", "1.-1", "-5.0", "9999999999999.0", "1.2.3"} {
		if _, err := c.Newest(t.Context(), bad); err == nil {
			t.Errorf("cursor %q taken", bad)
		}
	}
}

// TestFind: words, a tag, both, few put newest first, many read on.
func TestFind(t *testing.T) {
	_, c := open(t, standin.Options{}, standin.Key)
	b, err := c.Find(t.Context(), "small garden", "", 0)
	if err != nil || b.Total != 1 || b.Offset != 0 || b.Pages[0].Title != standin.Garden {
		t.Fatalf("words: %+v %v", b, err)
	}
	b, err = c.Find(t.Context(), "", "long reads", 0)
	if err != nil || b.Total != len(b.Pages) || b.Total < 40 {
		t.Fatalf("a tag: %d of %d, %v", len(b.Pages), b.Total, err)
	}
	for i := 1; i < len(b.Pages); i++ {
		if b.Pages[i].SavedAt.After(b.Pages[i-1].SavedAt) {
			t.Fatal("not newest first")
		}
	}
	b, err = c.Find(t.Context(), "example", "", 0)
	if err != nil || len(b.Pages) != sortUpTo || b.Offset != sortUpTo {
		t.Fatalf("many: %d, next %d, %v", len(b.Pages), b.Offset, err)
	}
	if rest, err := c.Find(t.Context(), "example", "", b.Offset); err != nil || len(rest.Pages) != b.Total-sortUpTo || rest.Offset != 0 {
		t.Fatalf("the rest: %d, %v", len(rest.Pages), err)
	}
	tags, err := c.Tags(t.Context())
	if err != nil || len(tags) < 5 || tags[0].Name != "forum" || tags[0].Pages != 1 {
		t.Fatalf("tags: %+v %v", tags, err)
	}
	p, ok, err := c.ByAddress(t.Context(), "https://harbour.example/festival")
	if err != nil || !ok || p.Title != standin.Poster {
		t.Fatalf("by address: %+v %v %v", p, ok, err)
	}
	if _, ok, err := c.ByAddress(t.Context(), "https://harbour.example/"); ok || err != nil {
		t.Fatalf("another address: %v %v", ok, err)
	}
}

func all(t *testing.T, c *Client) map[string]savedpages.Page {
	t.Helper()
	out := map[string]savedpages.Page{}
	for _, p := range walk(t, c) {
		out[p.Title] = p
	}
	return out
}

func TestClient(t *testing.T) {
	st, c := open(t, standin.Options{Host: "archive.example.org", Video: []byte("0123456789")}, standin.Key)
	h, err := c.Check(t.Context())
	if err != nil || h.Version != standin.Version || !h.Files || h.Pages != 220 || !h.Key.Known || h.Key.At != nil {
		t.Fatalf("check: %+v %v", h, err)
	}
	pages := all(t, c)
	film := pages[standin.Film]
	_, cp, err := c.Page(t.Context(), film.ID)
	if err != nil || len(cp.Media) != 1 || cp.Page == nil || cp.All == nil || len(cp.Texts) != 1 {
		t.Fatalf("copies: %+v %v", cp, err)
	}
	// A range of a file whose name has spaces.
	s, err := c.Open(t.Context(), film.ID, cp.Media[0].Path, "bytes=2-4")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(s.Body)
	s.Body.Close()
	if string(b) != "234" || s.Range != "bytes 2-4/10" || s.Size != 3 {
		t.Fatalf("range: %q %+v", b, s)
	}
	// A session that ended is opened again, once; many files share one.
	st.EndSessions()
	st.Requests()
	for range 3 {
		s, err := c.Open(t.Context(), film.ID, cp.Page.Path, "")
		if err != nil {
			t.Fatal(err)
		}
		s.Body.Close()
	}
	if n := count(st.Requests(), "browser_session"); n != 1 {
		t.Fatalf("%d sessions opened for three files", n)
	}
	if b, err := c.Inside(t.Context(), standin.Hidden); err != nil || len(b.Pages) != 1 || b.Pages[0].ID != pages[standin.Garden].ID {
		t.Fatalf("inside: %+v %v", b, err)
	}
	if b, err := c.Find(t.Context(), standin.Hidden, "", 0); err != nil || len(b.Pages) != 0 {
		t.Fatalf("the text in a search of titles: %+v %v", b, err)
	}
	if err := c.Add(t.Context(), "https://example.org/new"); err != nil {
		t.Fatal(err)
	}
	_, _, err = c.Page(t.Context(), uuid.New())
	if code(err) != http.StatusNotFound {
		t.Fatalf("a page that is gone: %v", err)
	}
	for _, p := range []string{"", "../x", "a/../../b", "a//b"} {
		if _, err := c.Open(t.Context(), film.ID, p, ""); code(err) != http.StatusNotFound {
			t.Fatalf("path %q: %v", p, err)
		}
	}
}

func code(err error) int {
	var s *savedpages.StatusError
	if errors.As(err, &s) {
		return s.Code
	}
	return 0
}

func count(l []string, part string) int {
	return len(slices.DeleteFunc(slices.Clone(l), func(s string) bool { return !strings.Contains(s, part) }))
}

func TestKey(t *testing.T) {
	_, c := open(t, standin.Options{}, "wrong")
	if _, err := c.Check(t.Context()); code(err) != http.StatusUnauthorized {
		t.Fatalf("a wrong key: %v", err)
	}
	ends := time.Now().Add(5 * 24 * time.Hour).Truncate(time.Microsecond)
	_, c = open(t, standin.Options{KeyEnds: ends}, standin.Key)
	if h, err := c.Check(t.Context()); err != nil || h.Key.At == nil || !h.Key.At.Equal(ends) {
		t.Fatalf("a key that ends: %+v %v", h, err)
	}
}

// TestNoKeyWithFiles: the key goes to the API alone, and nowhere a
// redirect points.
func TestNoKeyWithFiles(t *testing.T) {
	st := standin.New(standin.Options{})
	var leaks []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api := strings.HasPrefix(r.URL.Path, "/api/")
		if r.URL.RawQuery != "" && strings.Contains(r.URL.RawQuery, standin.Key) || (!api && r.Header.Get("X-ArchiveBox-API-Key") != "") || (api && r.Header.Get("Cookie") != "") {
			leaks = append(leaks, r.URL.Path)
		}
		if strings.HasPrefix(r.URL.Path, "/admin/") {
			leaks = append(leaks, "followed to "+r.URL.Path)
		}
		st.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	src, _ := Open(srv.URL, "", standin.Key, true)
	c := src.(*Client)
	if _, err := c.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	st.EndSessions()
	if s, err := c.Open(t.Context(), all(t, c)[standin.Garden].ID, "singlefile/singlefile.html", ""); err != nil {
		t.Fatal(err)
	} else {
		s.Body.Close()
	}
	if len(leaks) > 0 {
		t.Fatalf("leaks: %v", leaks)
	}
}

// TestNotAnArchive: a proxy's sign-in page, another server's answers and
// a server that is gone are told apart.
func TestNotAnArchive(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"a sign-in page": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://sign.in.example/", http.StatusFound)
		},
		"a web page":     func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") },
		"another server": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"info":{"title":"Other"}}`) },
	} {
		srv := httptest.NewServer(h)
		c, _ := Open(srv.URL, "", "k", true)
		if _, err := c.Check(t.Context()); !errors.Is(err, savedpages.ErrUnread) {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if _, err := c.Check(ctx); err == nil || errors.Is(err, savedpages.ErrUnread) || code(err) != 0 {
			t.Errorf("%s, gone: %v", name, err)
		}
		cancel()
	}
}

func TestPlace(t *testing.T) {
	for _, c := range []struct {
		plugin, name string
		root         bool
		want         string
	}{{"pdf", "output.pdf", false, "pdf/output.pdf"}, {"pdf", "pdf/output.pdf", false, "pdf/output.pdf"}, {"singlefile", "singlefile.html", true, "singlefile.html"}} {
		if got := place(c.plugin, c.name, c.root); got != c.want {
			t.Errorf("%v: %s", c, got)
		}
	}
}

// TestPrivateAddress: only the administrators' address may be private.
func TestPrivateAddress(t *testing.T) {
	srv := httptest.NewServer(standin.New(standin.Options{}))
	t.Cleanup(srv.Close)
	c, _ := Open(srv.URL, "", standin.Key, false)
	if _, err := c.Check(t.Context()); !errors.Is(err, netguard.ErrPrivate) {
		t.Fatalf("a private address a person typed: %v", err)
	}
}

// TestPublicHTTPS: the ordinary case, one public address behind a web
// server that speaks HTTP/2, knows ArchiveBox by one name, passes on no
// signed-in user, and sends what it does not know to a sign-in page. The
// test's certificate and loopback address need its own transport; the rest
// is the client as people have it (a private address is TestPrivateAddress).
func TestPublicHTTPS(t *testing.T) {
	st := standin.New(standin.Options{Video: []byte("0123456789")})
	var wrong []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.Header.Get("Remote-User") != "" || r.Header.Get("Accept-Encoding") != "" {
			wrong = append(wrong, r.Proto+" "+r.URL.Path)
		}
		if name, _, _ := strings.Cut(r.Host, ":"); name != "127.0.0.1" {
			http.Error(w, "unknown name "+r.Host, http.StatusMisdirectedRequest)
			return
		}
		st.ServeHTTP(w, r)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	src, err := Open(srv.URL, "", standin.Key, false)
	if err != nil {
		t.Fatal(err)
	}
	c := src.(*Client)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DisableCompression = true
	c.hc.Transport = tr
	if h, err := c.Check(t.Context()); err != nil || !h.Files {
		t.Fatalf("check: %+v %v", h, err)
	}
	film := all(t, c)[standin.Film]
	_, cp, err := c.Page(t.Context(), film.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The session ends while a page is open: one more, not a sign-in page.
	st.EndSessions()
	s, err := c.Open(t.Context(), film.ID, cp.Media[0].Path, "bytes=2-4")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(s.Body)
	s.Body.Close()
	if string(b) != "234" || s.Range != "bytes 2-4/10" {
		t.Fatalf("a range: %q %q", b, s.Range)
	}
	if err := c.Add(t.Context(), "https://example.org/new"); err != nil {
		t.Fatalf("a new address: %v", err)
	}
	if len(wrong) > 0 {
		t.Fatalf("asked otherwise than a public server is: %v", wrong)
	}
}
