package linkfetch

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The test server listens on 127.0.0.1; the tests' judge takes that one
// address as the internet and refuses everything else (127.0.0.2 stands
// for a private address a name may point at), so every refusal below is
// the fetcher's own judgement, never a connection that failed.
var testServer = netip.MustParseAddr("127.0.0.1")

func judge(ip netip.Addr) bool { return ip == testServer }

// dns is a stand-in resolver: answers by name, counting the lookups.
type dns struct {
	answers map[string][]netip.Addr
	// next answers given from the second lookup of a name on (a name
	// that rebinds).
	next map[string][]netip.Addr
	// failing is how many lookups fail before any is answered.
	failing int
	calls   atomic.Int32
	seen    map[string]int
}

func (d *dns) lookup(_ context.Context, host string) ([]netip.Addr, error) {
	d.calls.Add(1)
	if d.failing > 0 {
		d.failing--
		return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
	}
	if d.seen == nil {
		d.seen = map[string]int{}
	}
	d.seen[host]++
	if d.seen[host] > 1 && d.next[host] != nil {
		return d.next[host], nil
	}
	if a, ok := d.answers[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func addrs(s ...string) []netip.Addr {
	out := make([]netip.Addr, len(s))
	for i, a := range s {
		out[i] = netip.MustParseAddr(a)
	}
	return out
}

func serve(t *testing.T, h http.HandlerFunc) (port string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	_, port, _ = net.SplitHostPort(srv.Listener.Addr().String())
	return port
}

var errOver = errors.New("over the limit")

func open(f *Fetcher, url string, max int64) (*Download, error) {
	return f.Open(context.Background(), url, max, errOver)
}

func readAll(t *testing.T, d *Download) ([]byte, error) {
	t.Helper()
	defer d.Body.Close()
	return io.ReadAll(d.Body)
}

// TestBlockedAddresses: every range off the open internet is refused as
// typed (an IP address in the link) and when a name resolves to it, by
// the deployment's judge (netguard.Internet and this machine's own
// networks): loopback, RFC 1918, link-local and the metadata service's
// addresses, carrier-grade NAT (a cloud's metadata at 100.100.100.200,
// the private network), "this network", the reserved blocks, IPv6 loopback,
// link-local and unique-local (fd00:ec2::254 is a metadata address),
// IPv4 mapped into IPv6, NAT64, and the Docker networks Hearth's
// container is on.
func TestBlockedAddresses(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.8.9.10", "10.0.0.1", "10.240.38.2", "172.16.0.1", "172.31.184.5", "192.168.1.1",
		"169.254.169.254", "169.254.0.1", "100.100.100.200", "100.64.0.1", "0.0.0.0", "198.18.0.1", "240.0.0.1",
		"255.255.255.255", "224.0.0.1", "::1", "fe80::1", "fd00:ec2::254", "fc00::1", "::ffff:127.0.0.1",
		"::ffff:10.0.0.1", "64:ff9b::a00:1", "::",
		// IPv6 ways back into IPv4 or a tunnel: IPv4-compatible
		// (::127.0.0.1), 6to4 carrying a private address, Teredo,
		// site-local.
		"::127.0.0.1", "::a00:1", "2002:7f00:1::1", "2002:a9fe:a9fe::1", "2001::1", "fec0::1",
	}
	f := New(false)
	for _, ip := range blocked {
		a := netip.MustParseAddr(ip)
		host := ip
		if a.Is6() && !a.Is4In6() || strings.Contains(ip, ":") {
			host = "[" + ip + "]"
		}
		if _, err := f.Check("http://" + host + "/x"); !errors.Is(err, ErrPrivate) {
			t.Errorf("%s as typed: %v", ip, err)
		}
		// The same address behind a name.
		g := &Fetcher{allow: f.allow, local: f.local, idle: time.Second, resolve: (&dns{answers: map[string][]netip.Addr{"inside.test": {a}}}).lookup}
		if _, err := open(g, "http://inside.test/x", 1<<20); !errors.Is(err, ErrPrivate) {
			t.Errorf("%s behind a name: %v", ip, err)
		}
	}
	for _, ip := range []string{"8.8.8.8", "93.184.216.34", "2606:4700::1111"} {
		if !f.ok(netip.MustParseAddr(ip)) {
			t.Errorf("%s refused", ip)
		}
	}
	// This machine's own networks (a Docker network in a public-looking
	// range would be among them) are refused whatever their range.
	g := &Fetcher{allow: func(netip.Addr) bool { return true }, local: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}}
	if g.ok(netip.MustParseAddr("203.0.113.7")) || !g.ok(netip.MustParseAddr("203.0.114.7")) {
		t.Fatal("the machine's own networks are not judged")
	}
}

// TestIPSpellings: an IP address written the ways C's inet_aton takes
// (decimal, octal, hexadecimal, short) is not an address to Go, so it
// goes to the resolver as a name; whatever that answers is judged like
// any name's answer. A resolver that turns them into 127.0.0.1 (as
// getaddrinfo does) is refused, and with the deployment's own fetcher
// and the real resolver none of them reaches a server on this machine.
func TestIPSpellings(t *testing.T) {
	var reached atomic.Int32
	port := serve(t, func(w http.ResponseWriter, _ *http.Request) { reached.Add(1); _, _ = w.Write([]byte("local")) })
	spellings := []string{"2130706433", "017700000001", "0x7f000001", "0x7f.1", "0177.0.0.1", "127.1", "127.0.1"}
	answers := map[string][]netip.Addr{}
	for _, h := range spellings {
		answers[h] = addrs("127.0.0.2")
	}
	stub := NewWith(judge, (&dns{answers: answers}).lookup, time.Second)
	real := New(false)
	for _, h := range spellings {
		u := "http://" + h + ":" + port + "/a.txt"
		if _, err := stub.Check(u); err != nil {
			t.Errorf("%s refused before resolving: %v", h, err)
		}
		if _, err := open(stub, u, 1<<20); !errors.Is(err, ErrPrivate) {
			t.Errorf("%s resolved to a private address: %v", h, err)
		}
		if _, err := open(real, u, 1<<20); !errors.Is(err, ErrPrivate) && !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s with the real resolver: %v", h, err)
		}
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("the local server was reached %d times", n)
	}
}

// TestNameWithOnePrivateAnswer: a name with one answer off the internet
// among public ones is refused, whichever comes first.
func TestNameWithOnePrivateAnswer(t *testing.T) {
	port := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hello")) })
	d := &dns{answers: map[string][]netip.Addr{"mixed.test": addrs("127.0.0.1", "127.0.0.2")}}
	f := NewWith(judge, d.lookup, time.Second)
	if _, err := open(f, "http://mixed.test:"+port+"/a.txt", 1<<20); !errors.Is(err, ErrPrivate) {
		t.Fatalf("mixed answers: %v", err)
	}
}

// TestSchemesAndAddresses: only http and https, no credentials, a real
// address.
func TestSchemesAndAddresses(t *testing.T) {
	f := NewWith(judge, (&dns{}).lookup, time.Second)
	for url, want := range map[string]error{
		"ftp://example.com/a":                    ErrScheme,
		"file:///etc/passwd":                     ErrAddress,
		"gopher://example.com/":                  ErrScheme,
		"javascript:alert(1)":                    ErrAddress,
		"https://user:pw@example.com/a":          ErrCredentials,
		"https://user@example.com/a":             ErrCredentials,
		"":                                       ErrAddress,
		"not a link":                             ErrAddress,
		"https://" + strings.Repeat("a", MaxURL): ErrAddress,
	} {
		if _, err := f.Check(url); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", url, err, want)
		}
	}
}

// TestRedirectIntoPrivate: a redirect is judged before it is followed:
// to a private address as typed, to a name that resolves to one, to
// another scheme; more than five redirects are refused.
func TestRedirectIntoPrivate(t *testing.T) {
	var hops atomic.Int32
	var port string
	port = serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-ip":
			http.Redirect(w, r, "http://10.0.0.1/secret", http.StatusFound)
		case "/to-loopback":
			http.Redirect(w, r, "http://127.0.0.2:"+port+"/file.txt", http.StatusFound)
		case "/to-name":
			http.Redirect(w, r, "http://inside.test:"+port+"/file.txt", http.StatusFound)
		case "/to-file":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		case "/loop":
			hops.Add(1)
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/file.txt":
			_, _ = w.Write([]byte("private bytes"))
		}
	})
	d := &dns{answers: map[string][]netip.Addr{"inside.test": addrs("127.0.0.2"), "public.test": addrs("127.0.0.1")}}
	f := NewWith(judge, d.lookup, time.Second)
	for p, want := range map[string]error{"/to-ip": ErrPrivate, "/to-loopback": ErrPrivate, "/to-name": ErrPrivate, "/to-file": ErrScheme, "/loop": ErrRedirects} {
		if _, err := open(f, "http://public.test:"+port+p, 1<<20); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", p, err, want)
		}
	}
	if n := hops.Load(); n != MaxRedirects+1 {
		t.Errorf("the loop was followed %d times", n)
	}
}

// TestRebindingUsesThePinnedAddress: a name that answers the test
// server first and a private address afterwards (DNS rebinding) is
// looked up once per fetch; every connection of the fetch (each
// redirect opens a new one: keep-alives are off) goes to the address
// judged, never to the second answer.
func TestRebindingUsesThePinnedAddress(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/end.txt" {
			http.Redirect(w, r, "/end.txt", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("the file"))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	d := &dns{answers: map[string][]netip.Addr{"rebind.test": addrs("127.0.0.1")}, next: map[string][]netip.Addr{"rebind.test": addrs("127.0.0.2")}}
	f := NewWith(judge, d.lookup, time.Second)
	dl, err := open(f, "http://rebind.test:"+port+"/start", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	b, err := readAll(t, dl)
	if err != nil || string(b) != "the file" {
		t.Fatalf("%q %v", b, err)
	}
	if n := d.calls.Load(); n != 1 {
		t.Fatalf("the name was looked up %d times", n)
	}
	if n := conns.Load(); n < 2 {
		t.Fatalf("one connection only (%d): the redirect did not dial again", n)
	}
	// A second fetch looks up again: now the private answer, refused.
	if _, err := open(f, "http://rebind.test:"+port+"/start", 1<<20); !errors.Is(err, ErrPrivate) {
		t.Fatalf("the rebound name: %v", err)
	}
}

// TestSizeLimits: an announced size over the limit is refused before a
// byte is read; a body without one is cut where it passes the limit; a
// body of exactly the limit is whole.
func TestSizeLimits(t *testing.T) {
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		data := strings.Repeat("x", 1000)
		if r.URL.Path == "/chunked.txt" {
			for i := 0; i < 10; i++ {
				_, _ = io.WriteString(w, data)
				w.(http.Flusher).Flush()
			}
			return
		}
		w.Header().Set("Content-Length", "10000")
		_, _ = io.WriteString(w, strings.Repeat(data, 10))
	})
	f := NewWith(judge, nil, time.Second)
	base := "http://127.0.0.1:" + port
	if _, err := open(f, base+"/sized.txt", 9999); !errors.Is(err, errOver) {
		t.Fatalf("announced over: %v", err)
	}
	dl, err := open(f, base+"/chunked.txt", 5000)
	if err != nil {
		t.Fatal(err)
	}
	if dl.Size != -1 {
		t.Fatalf("size %d", dl.Size)
	}
	if b, err := readAll(t, dl); !errors.Is(err, errOver) || len(b) > 5000 {
		t.Fatalf("chunked over: %d %v", len(b), err)
	}
	dl, err = open(f, base+"/sized.txt", 10000)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := readAll(t, dl); err != nil || len(b) != 10000 || dl.Size != 10000 {
		t.Fatalf("exactly the limit: %d %v", len(b), err)
	}
}

// TestCancelAndSilence: cancelling the context stops a body mid-way with
// the cancel's cause; a body that goes silent is dropped after the idle
// time with ErrSlow; headers that never come are bounded too (here by the
// context).
func TestCancelAndSilence(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("y", 600))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	f := NewWith(judge, nil, 200*time.Millisecond)
	stop := errors.New("cancelled by the person")
	ctx, cancel := context.WithCancelCause(context.Background())
	dl, err := f.Open(ctx, "http://127.0.0.1:"+port+"/slow.txt", 1<<20, errOver)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(50 * time.Millisecond); cancel(stop) }()
	if _, err := readAll(t, dl); !errors.Is(err, stop) {
		t.Fatalf("cancel: %v", err)
	}
	start := time.Now()
	dl, err = open(f, "http://127.0.0.1:"+port+"/slow.txt", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readAll(t, dl); !errors.Is(err, ErrSlow) {
		t.Fatalf("silence: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the idle watch took %v", took)
	}
}

// TestNamesAndTypes: the name from Content-Disposition (RFC 6266's
// filename* first), else the address's last part after redirects, else
// "download"; cleaned of folders and control characters; given an
// extension from its kind when it has none; refused when a name's
// extension promises a kind its bytes are not (a web page for a PDF).
func TestNamesAndTypes(t *testing.T) {
	pdf := "%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	html := "<!DOCTYPE html><html><body>Sign in</body></html>"
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if cd := q.Get("cd"); cd != "" {
			w.Header().Set("Content-Disposition", cd)
		}
		if ct := q.Get("ct"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		switch q.Get("body") {
		case "pdf":
			_, _ = io.WriteString(w, pdf)
		case "png":
			_, _ = io.WriteString(w, png)
		case "html":
			_, _ = io.WriteString(w, html)
		case "readme":
			_, _ = io.WriteString(w, "<h1 align=\"center\">Hearth</h1>\n\nText.\n")
		case "mpeg":
			_, _ = io.WriteString(w, "\xff\xfb\x90\x64\x00\x0f\xf0\x00\x00\x69")
		case "m4v":
			_, _ = io.WriteString(w, "\x00\x00\x00\x18ftypM4V \x00\x00\x00\x01M4V isom")
		case "bompdf":
			_, _ = io.WriteString(w, "\xef\xbb\xbf"+pdf)
		default:
			_, _ = io.WriteString(w, "a,b\n1,2\n")
		}
		if r.URL.Path == "/moved" {
			return
		}
	})
	base := "http://127.0.0.1:" + port
	f := NewWith(judge, nil, time.Second)
	for _, c := range []struct{ path, name, kind string }{
		{"/files/report.pdf?body=pdf", "report.pdf", "application/pdf"},
		{"/x?body=pdf&cd=" + qe(`attachment; filename="old.pdf"; filename*=UTF-8''na%C3%AFve%20r%C3%A9sum%C3%A9.pdf`), "naïve résumé.pdf", "application/pdf"},
		{"/x?body=pdf&cd=" + qe(`attachment; filename="../../etc/report.pdf"`), "report.pdf", "application/pdf"},
		{"/x?body=pdf&cd=" + qe(`attachment; filename=".hidden.pdf"`), "hidden.pdf", "application/pdf"},
		{"/?body=png", "download.png", "image/png"},
		{"/picture?body=png", "picture.png", "image/png"},
		{"/data?ct=text/csv", "data.csv", "text/plain"},
		{"/notes?ct=application/octet-stream", "notes.txt", "text/plain"},
		{"/book.txt", "book.txt", "text/plain"},
		{"/page.html?body=html", "page.html", "text/html"},
		{"/README.md?body=readme&ct=text/plain", "README.md", "text/html"},
		{"/song.mp3?body=mpeg&ct=audio/mpeg", "song.mp3", "application/octet-stream"},
		{"/film.mp4?body=m4v&ct=video/mp4", "film.mp4", "application/octet-stream"},
		{"/" + strings.Repeat("n", 300) + ".pdf?body=pdf", strings.Repeat("n", 196) + ".pdf", "application/pdf"},
	} {
		dl, err := open(f, base+c.path, 1<<20)
		if err != nil {
			t.Errorf("%s: %v", c.path, err)
			continue
		}
		dl.Body.Close()
		if dl.Name != c.name || dl.Type != c.kind {
			t.Errorf("%s: %q %q, want %q %q", c.path, dl.Name, dl.Type, c.name, c.kind)
		}
	}
	// The bytes decide the kind: a PDF sent as a web page or with no
	// type, one with a byte-order mark first, a PNG named ".jpg".
	for _, c := range []struct{ path, name, kind string }{
		{"/article?body=pdf&ct=text/html", "article.pdf", "application/pdf"},
		{"/article?body=pdf&ct=application/octet-stream", "article.pdf", "application/pdf"},
		{"/paper.pdf?body=bompdf", "paper.pdf", "application/pdf"},
		{"/pdf/2301.12345?body=pdf", "2301.12345.pdf", "application/pdf"},
		{"/photo.jpg?body=png", "photo.png", "image/png"},
	} {
		dl, err := open(f, base+c.path, 1<<20)
		if err != nil {
			t.Errorf("%s: %v", c.path, err)
			continue
		}
		dl.Body.Close()
		if dl.Name != c.name || dl.Type != c.kind {
			t.Errorf("%s: %q %q, want %q %q", c.path, dl.Name, dl.Type, c.name, c.kind)
		}
	}
	// A web page where a file was asked for says so plainly.
	for _, p := range []string{"/report.pdf?body=html", "/notes.md?body=html&ct=text/html", "/x?body=html&cd=" + qe(`attachment; filename="sheet.xlsx"`), "/?body=html"} {
		if _, err := open(f, base+p, 1<<20); !errors.Is(err, ErrWebPage) || !strings.HasSuffix(err.Error(), "This link opens a web page, not a file") {
			t.Errorf("%s: %v", p, err)
		}
	}
	// Bytes of no kind under a name whose kind is known are refused.
	if _, err := open(f, base+"/report.pdf", 1<<20); err == nil || !strings.Contains(err.Error(), "is not a .pdf file") {
		t.Errorf("text as .pdf: %v", err)
	}
}

// TestPagesAndRedirects: links as journals and DOIs give them. A
// redirect's last address names the file; a landing page is followed to
// the file its citation_pdf_url names (with the cookie it set, as
// publishers check), through a refresh page first; a page that names no
// file, or names one that is a page again (a bot check), is a web page;
// a body compressed although nobody asked is unpacked.
func TestPagesAndRedirects(t *testing.T) {
	pdf := "%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"
	page := func(head string) string {
		return "<!DOCTYPE html><html><head><title>Article</title>" + head + "</head><body>Abstract</body></html>"
	}
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/doi/10.1/abc":
			http.Redirect(w, r, "/redirect", http.StatusFound)
		case "/redirect":
			_, _ = io.WriteString(w, page(`<meta http-equiv="refresh" content="0; URL='/article/abc'">`))
		case "/article/abc":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "s1", Path: "/"})
			_, _ = io.WriteString(w, page(`<meta name="citation_title" content="A"><meta name="citation_pdf_url" content="/article/abc/pdf">`))
		case "/article/abc/pdf":
			if c, err := r.Cookie("session"); err != nil || c.Value != "s1" {
				http.Redirect(w, r, "/article/abc", http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="smith-2024.pdf"`)
			_, _ = io.WriteString(w, pdf)
		case "/short":
			http.Redirect(w, r, "/files/final-name.pdf?token=x", http.StatusMovedPermanently)
		case "/files/final-name.pdf":
			_, _ = io.WriteString(w, pdf)
		case "/paywall":
			_, _ = io.WriteString(w, page(`<meta name="description" content="Sign in">`))
		case "/checked":
			_, _ = io.WriteString(w, page(`<meta name="citation_pdf_url" content="/check.pdf">`))
		case "/check.pdf", "/self.pdf":
			_, _ = io.WriteString(w, page(`<meta name="citation_pdf_url" content="/self.pdf">`))
		case "/gz.pdf":
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			_, _ = io.WriteString(z, pdf)
			_ = z.Close()
		}
	})
	base := "http://127.0.0.1:" + port
	f := NewWith(judge, nil, time.Second)
	for _, c := range []struct{ path, name, url string }{
		{"/doi/10.1/abc", "smith-2024.pdf", "/article/abc/pdf"},
		{"/short", "final-name.pdf", "/files/final-name.pdf?token=x"},
		{"/gz.pdf", "gz.pdf", "/gz.pdf"},
	} {
		dl, err := open(f, base+c.path, 1<<20)
		if err != nil {
			t.Errorf("%s: %v", c.path, err)
			continue
		}
		got, err := readAll(t, dl)
		if err != nil || string(got) != pdf || dl.Name != c.name || dl.URL != base+c.url || dl.Type != "application/pdf" {
			t.Errorf("%s: %q %q %q %v", c.path, dl.Name, dl.URL, got, err)
		}
	}
	for _, p := range []string{"/paywall", "/checked", "/self.pdf"} {
		if _, err := open(f, base+p, 1<<20); !errors.Is(err, ErrWebPage) {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// TestClean: what an answer may name a file is made a name Files takes
// (Go's HTTP stack refuses control characters in a header, so they are
// checked here, as a name from an address's path may carry them).
func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"bad\x01name.pdf": "badname.pdf", "a\u200bb.txt": "ab.txt", `..\..\win.ini`: "win.ini", " . ": "download",
		"...": "download", "ok.txt.": "ok.txt", "\xff\xfe.txt": "txt",
	} {
		if got := clean(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestStatus: only 200 is a file.
func TestStatus(t *testing.T) {
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var code int
		_, _ = fmt.Sscanf(r.URL.Path, "/%d", &code)
		w.WriteHeader(code)
	})
	f := NewWith(judge, nil, time.Second)
	for _, code := range []int{204, 206, 403, 404, 500} {
		if _, err := open(f, fmt.Sprintf("http://127.0.0.1:%s/%d", port, code), 1<<20); err == nil || !strings.Contains(err.Error(), fmt.Sprint(code)) {
			t.Errorf("%d: %v", code, err)
		}
	}
}

// TestUnreachable: a name that does not resolve, and a port nobody
// listens on, are "could not be reached".
func TestUnreachable(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	f := NewWith(judge, (&dns{}).lookup, time.Second)
	for _, u := range []string{"http://nowhere.test/a", "http://" + addr + "/a"} {
		if _, err := open(f, u, 1<<20); !errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func qe(s string) string {
	r := strings.NewReplacer("%", "%25", " ", "%20", ";", "%3B", "\"", "%22", "=", "%3D", "'", "%27", "&", "%26", "\x01", "%01")
	return r.Replace(s)
}

// TestPost: Post (Talk's outgoing bots) sends the body and headers and
// reads the answer within its limit; it is held to the same judge as a
// download (a name or an address off the internet is refused before
// anything is sent), follows no redirect, and gives back no error that
// carries the address.
func TestPost(t *testing.T) {
	var got atomic.Value
	port := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hook":
			b, _ := io.ReadAll(r.Body)
			got.Store(r.Method + " " + r.Header.Get("X-Test") + " " + string(b))
			_, _ = w.Write([]byte(`{"text":"hi"}`))
		case "/away":
			http.Redirect(w, r, "http://10.0.0.1/", http.StatusTemporaryRedirect)
		case "/long":
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		case "/slow":
			time.Sleep(300 * time.Millisecond)
		}
	})
	d := &dns{answers: map[string][]netip.Addr{"bot.test": addrs("127.0.0.1"), "inside.test": addrs("127.0.0.2")}}
	f := NewWith(judge, d.lookup, time.Second)
	ctx := context.Background()
	h := http.Header{"X-Test": {"yes"}}
	status, body, err := f.Post(ctx, "http://bot.test:"+port+"/hook?secret=s3cr3t", h, []byte(`{"a":1}`), 64)
	if err != nil || status != 200 || string(body) != `{"text":"hi"}` || got.Load() != `POST yes {"a":1}` {
		t.Fatalf("post: %d %q %v (server saw %v)", status, body, err, got.Load())
	}
	if status, _, err := f.Post(ctx, "http://bot.test:"+port+"/away", nil, nil, 64); err != nil || status != http.StatusTemporaryRedirect {
		t.Fatalf("a redirect is not followed: %d %v", status, err)
	}
	if _, _, err := f.Post(ctx, "http://bot.test:"+port+"/long", nil, nil, 10); !errors.Is(err, ErrTooLong) {
		t.Fatalf("long answer: %v", err)
	}
	for _, u := range []string{"http://inside.test:" + port + "/hook?secret=s3cr3t", "http://127.0.0.2:" + port + "/hook?secret=s3cr3t"} {
		_, _, err := f.Post(ctx, u, nil, nil, 64)
		if !errors.Is(err, ErrPrivate) || strings.Contains(err.Error(), "s3cr3t") {
			t.Fatalf("%s: %v", u, err)
		}
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, _, err := f.Post(short, "http://bot.test:"+port+"/slow?secret=s3cr3t", nil, nil, 64); !errors.Is(err, ErrSlow) || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("slow: %v", err)
	}
}

// A site that takes the connection and never says a word is named as the
// reason, not taken for this server's own fault and tried again.
func TestSiteThatNeverAnswers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	f := NewWith(func(netip.Addr) bool { return true }, func(context.Context, string) ([]netip.Addr, error) {
		return addrs("127.0.0.1"), nil
	}, IdleTimeout)
	if _, err := open(f, "https://quiet.test:"+port+"/book.pdf", 1<<20); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("%v, want %v", err, ErrNoAnswer)
	}
}
