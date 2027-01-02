package webdav

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

// fresh gives each subtest its own folder under base (made with mount),
// and a backend made by sub for that folder; the folder goes afterwards.
func fresh(t *testing.T, base *Backend, sub func(dir string) (*Backend, error)) storage.Backend {
	var buf [6]byte
	rand.Read(buf[:])
	dir := "t-" + hex.EncodeToString(buf[:])
	ctx := context.Background()
	if err := base.MakeDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	b, err := sub(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := base.Remove(ctx, dir); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	return b
}

// TestContract runs against a real WebDAV server: TEST_WEBDAV_URL (rclone
// serve webdav in scripts/test-external.sh and CI).
func TestContract(t *testing.T) {
	u := os.Getenv("TEST_WEBDAV_URL")
	if u == "" {
		t.Skip("TEST_WEBDAV_URL not set: run scripts/test-external.sh (WebDAV tests need a real server)")
	}
	cfg := Config{URL: u, Username: os.Getenv("TEST_WEBDAV_USER"), Password: os.Getenv("TEST_WEBDAV_PASSWORD")}
	base, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	storagetest.Run(t, func(t *testing.T) storage.Backend {
		return fresh(t, base, func(dir string) (*Backend, error) {
			c := cfg
			c.URL = strings.TrimRight(u, "/") + "/" + dir + "/"
			return New(c)
		})
	})
}

// TestRangeIgnored: a server that answers a range with the whole file
// still gives the asked-for bytes.
func TestRangeIgnored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("0123456789"))
	}))
	defer srv.Close()
	b, _ := New(Config{URL: srv.URL})
	rc, err := b.ops.Open(context.Background(), "f", 4)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 20)
	n, _ := rc.Read(buf)
	if got := string(buf[:n]); !strings.HasPrefix("456789", got) || got == "" {
		t.Fatalf("got %q", got)
	}
}

func TestURLEscaping(t *testing.T) {
	b, _ := New(Config{URL: "https://h/dav/my files"})
	if got := b.ops.url("a #?/b%", false); got != "https://h/dav/my%20files/a%20%23%3F/b%25" {
		t.Fatal(got)
	}
	n, _ := NewFileServer("https://cloud.example.com/", "dan vics", "x", "Photos/2026", false, nil)
	if got := n.ops.base.String(); got != "https://cloud.example.com/remote.php/dav/files/dan%20vics/Photos/2026/" {
		t.Fatal(got)
	}
}

// TestCheckKeepsTheAnswerOut: a refused request's error names the method
// and the status only. Whoever made a mount reads this error, so what the
// server at that address said (its body, its own status words) stays out
// of it.
func TestCheckKeepsTheAnswerOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal-only words"))
	}))
	defer srv.Close()
	b, _ := New(Config{URL: srv.URL})
	_, err := b.ops.Stat(context.Background(), "")
	if err == nil || strings.Contains(err.Error(), "internal-only") {
		t.Fatalf("the answer's body is in the error: %v", err)
	}
	if !strings.Contains(err.Error(), "PROPFIND answered 500") {
		t.Fatalf("the error does not name the method and status: %v", err)
	}
}

// errRefused stands in for the address guard in these tests (both servers
// are on this machine, so the real one would refuse them alike).
var errRefused = errors.New("refused by the test's dialer")

// refusing is a dialer that refuses one address, as Config.Dialer.
func refusing(addr string) *net.Dialer {
	return &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		if address == addr {
			return errRefused
		}
		return nil
	}}
}

// TestDialerJudgesRedirects: with a Dialer, a server that answers with a
// redirect to another address gets the reader no further than the dialer
// lets it: the second address is dialled through it too, and never
// reached. Without one the redirect is followed (an admin's mount).
func TestDialerJudgesRedirects(t *testing.T) {
	var hits atomic.Int32
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("inner words"))
	}))
	defer inner.Close()
	outer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, inner.URL+"/secret", http.StatusFound)
	}))
	defer outer.Close()

	guarded, _ := New(Config{URL: outer.URL, Dialer: refusing(inner.Listener.Addr().String())})
	if rc, err := guarded.ops.Open(context.Background(), "f", 0); !errors.Is(err, errRefused) {
		if err == nil {
			rc.Close()
		}
		t.Fatalf("the redirect was not judged by the dialer: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("the redirect's address was reached")
	}

	open, _ := New(Config{URL: outer.URL})
	rc, err := open.ops.Open(context.Background(), "f", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if got, _ := io.ReadAll(rc); string(got) != "inner words" {
		t.Fatalf("got %q", got)
	}
}

// TestDialerMeansNoProxy: with a Dialer the requests go straight to the
// server; through a proxy the dialer would judge the proxy's address and
// the proxy would reach anything.
func TestDialerMeansNoProxy(t *testing.T) {
	b, _ := New(Config{URL: "https://dav.example.com/", Dialer: &net.Dialer{}})
	if tr := b.ops.http.Transport.(*http.Transport); tr.Proxy != nil {
		t.Fatal("a proxy is still set")
	}
}

// TestListingBounded: a server that never ends its listing is stopped at
// the limit (MaxListing; a megabyte here) with an error, instead of being
// decoded into memory for as long as it sends.
func TestListingBounded(t *testing.T) {
	entry := []byte(`<d:response><d:href>/f</d:href><d:propstat><d:prop><d:getcontentlength>1</d:getcontentlength></d:prop>` +
		`<d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
	chunk := bytes.Repeat(entry, 512)
	const limit = 1 << 20
	var sent atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`))
		for r.Context().Err() == nil && sent.Load() < 64*limit {
			n, err := w.Write(chunk)
			if err != nil {
				return
			}
			sent.Add(int64(n))
		}
	}))
	defer srv.Close()
	b, _ := New(Config{URL: srv.URL})
	b.ops.maxListing = limit
	if _, err := b.ops.List(context.Background(), ""); !errors.Is(err, errListingTooLarge) {
		t.Fatalf("an endless listing: %v", err)
	}
	if n := sent.Load(); n >= 64*limit {
		t.Fatalf("the whole answer (%d bytes) was read", n)
	}
}

// TestListingTimeout: a server that starts a listing and then says
// nothing more is let go after ListTimeout. Before, a request that
// carries a body (PROPFIND does) had no time limit at all.
func TestListingTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	b, _ := New(Config{URL: srv.URL, ListTimeout: 200 * time.Millisecond})
	done := make(chan error, 1)
	go func() {
		_, err := b.ops.Stat(context.Background(), "")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a stalled listing: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stalled listing was waited for without end")
	}
}

// TestListedNamesCleaned: what a server's listing names is shown only
// when it is one entry of the folder: "..", an escaped slash or
// backslash, a control character are left out.
func TestListedNamesCleaned(t *testing.T) {
	var body strings.Builder
	body.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
	body.WriteString(`<d:response><d:href>/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
	for _, href := range []string{"/ok.txt", "/sub/", "/..", "/%2e%2e/", "/a%2Fb", "/..%2Fup.txt", "/bad%5Cname", "/ctl%01x", "/%ff%fe", "/%zz"} {
		body.WriteString(`<d:response><d:href>` + href + `</d:href><d:propstat><d:prop><d:getcontentlength>1</d:getcontentlength></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
	}
	body.WriteString(`</d:multistatus>`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMultiStatus)
		w.Write([]byte(body.String()))
	}))
	defer srv.Close()
	b, _ := New(Config{URL: srv.URL})
	list, err := b.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, in := range list {
		names = append(names, in.Path)
	}
	if got := strings.Join(names, " "); got != "ok.txt sub" {
		t.Fatalf("listed: %q", got)
	}
}

// TestMakeRoot: a backup's folder named at a file server but never made
// is made level by level under the person's files, a plain address's
// last folder alone, and a folder already there is left as it is (no
// MKCOL). Before, every file of such a backup failed on its missing
// parent (live, 2026-12-08).
func TestMakeRoot(t *testing.T) {
	var mu sync.Mutex
	have := map[string]bool{"/remote.php/dav/files/dan/": true}
	var made []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := r.URL.EscapedPath()
		if !strings.HasSuffix(p, "/") {
			p += "/"
		}
		switch r.Method {
		case "PROPFIND":
			if !have[p] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>` + p +
				`</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`))
		case "MKCOL":
			parent := p[:strings.LastIndex(strings.TrimSuffix(p, "/"), "/")+1]
			switch {
			case have[p]:
				w.WriteHeader(http.StatusMethodNotAllowed)
			case !have[parent]:
				w.WriteHeader(http.StatusConflict)
			default:
				have[p] = true
				made = append(made, p)
				w.WriteHeader(http.StatusCreated)
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	fs, _ := NewFileServer(srv.URL, "dan", "x", "Backups/My Hearth", false, nil)
	if err := fs.MakeRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := fs.MakeRoot(ctx); err != nil {
		t.Fatal(err)
	}
	plain, _ := New(Config{URL: srv.URL + "/remote.php/dav/files/dan/Box/"})
	if err := plain.MakeRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(made, " "); got != "/remote.php/dav/files/dan/Backups/ /remote.php/dav/files/dan/Backups/My%20Hearth/ /remote.php/dav/files/dan/Box/" {
		t.Fatalf("made %s", got)
	}
	// A plain address two folders deep under one that is missing makes
	// only its last folder, and says the parent is missing.
	deep, _ := New(Config{URL: srv.URL + "/remote.php/dav/files/dan/No/Such/"})
	if err := deep.MakeRoot(ctx); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("a missing parent: %v", err)
	}
}

// TestFolderRedirected: Apache answers a folder's address without the
// last slash with a redirect to the one with it; the folder opens all the
// same. A redirected DELETE is no success: followed, it was a GET.
func TestFolderRedirected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !strings.HasSuffix(r.URL.Path, "/"):
			http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
		case r.Method == "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			entry := func(href, kind string) {
				io.WriteString(w, `<d:response><d:href>`+href+`</d:href><d:propstat><d:prop><d:resourcetype>`+kind+
					`</d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
			}
			io.WriteString(w, `<d:multistatus xmlns:d="DAV:">`)
			entry("/My%20sub/", "<d:collection/>")
			if r.Header.Get("Depth") == "1" {
				entry("/My%20sub/a.txt", "")
			}
			io.WriteString(w, `</d:multistatus>`)
		}
	}))
	defer srv.Close()
	b, _ := New(Config{URL: srv.URL})
	ctx := context.Background()
	if in, err := b.Stat(ctx, "My sub"); err != nil || !in.IsDir {
		t.Fatalf("stat: %+v %v", in, err)
	}
	if l, err := b.ops.List(ctx, "My sub"); err != nil || len(l) != 1 || l[0].Name != "a.txt" {
		t.Fatalf("list: %+v %v", l, err)
	}
	if err := b.ops.RemoveFile(ctx, "a.txt"); err == nil {
		t.Fatal("a redirected DELETE passed for done")
	}
}

// TestSlowWorkIsWaitedFor: a server answers COPY, MOVE and DELETE when all
// of it is done, which takes longer than a question may; also where the
// transport has a limit of its own for an answer (another server's share).
func TestSlowWorkIsWaitedFor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PROPFIND" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	ctx := context.Background()
	for _, tr := range []http.RoundTripper{nil, &http.Transport{ResponseHeaderTimeout: 200 * time.Millisecond}} {
		b, _ := New(Config{URL: srv.URL, Timeout: 200 * time.Millisecond, Transport: tr})
		if err := b.ops.CopyNative(ctx, "a", "b"); err != nil {
			t.Error("copy:", err)
		}
		if err := b.ops.Rename(ctx, "a", "b", true); err != nil {
			t.Error("move:", err)
		}
		if err := b.ops.RemoveDir(ctx, "a"); err != nil {
			t.Error("delete:", err)
		}
	}
}
