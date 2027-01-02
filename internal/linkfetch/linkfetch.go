// Package linkfetch downloads a file from an address a person pasted
// (Files' and Home's "From a link", internal/linkupload), and posts to an
// address an admin set (Talk's outgoing bots, internal/talkbots), held to
// the open internet.
//
// The address is the person's to choose, so it is hostile input: a name
// may point at this server's own networks (Postgres, Valkey, the office
// engines, a cloud's metadata service), answer differently a second time
// (DNS rebinding), or redirect there. So, for every host a fetch meets
// (the first and each redirect's):
//
//   - only http and https, no user name or password in the address, at
//     most five redirects, each judged again before it is followed;
//   - the name is resolved once and every answer must be on the open
//     internet (netguard.Internet: not loopback, private, link-local,
//     the carrier-grade NAT space, NAT64 or a reserved block; nor inside
//     a network this machine's interfaces are on, which covers Docker's
//     networks whatever ranges they were given); the connection then goes
//     to that pinned address, so a second lookup is never made;
//   - the dialled address is checked once more as the socket connects
//     (net.Dialer.Control), so nothing but a judged address is reached;
//   - no proxy, no compression asked for (the bytes are the file's; a
//     server that compresses anyway is unpacked), and cookies kept only
//     for the one fetch.
//
// Timeouts bound the connection, the TLS handshake and the wait for the
// answer's headers; a body that sends nothing for 30 seconds is dropped.
// Save (save.go) tries again what may pass and resumes from the byte
// reached.
// The body is cut at the caller's limit (the admins' largest download or
// the room left in the folder's storage), before it is read when the
// answer announces its size. The file's kind is read from its first
// bytes, never taken from the headers; its name comes from
// Content-Disposition or the last part of the address it came from
// (after redirects), its extension made the bytes' kind when they
// disagree. A web page where a file was asked for is followed to the
// file it names, or refused as a web page (Open).
package linkfetch

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/publicsuffix"

	"hearth/internal/fault"
	"hearth/internal/netguard"
)

// Limits of one fetch.
const (
	MaxRedirects  = 5
	DialTimeout   = 10 * time.Second
	TLSTimeout    = 10 * time.Second
	HeaderTimeout = 30 * time.Second
	// IdleTimeout: a body that sends nothing this long is dropped (and,
	// in Save, its connection made again from the byte it reached).
	IdleTimeout = 30 * time.Second
	// MaxURL is the longest address taken.
	MaxURL = 4096
	// MaxPages is how many web pages one fetch passes through to the
	// file they name (a DOI's refresh page, then the article's page).
	MaxPages = 2
	// sniffLen is the most of the first bytes the kind is read from: a
	// PDF's "%PDF-" may come anywhere in its first 1024 (as PDF readers
	// allow).
	sniffLen = 1024
	// maxPage is the most of a web page read for the file it names.
	maxPage = 1 << 20
)

// Refusals, in the person's words: the upload's record keeps the message.
var (
	ErrAddress     = fault.Invalid("link_address", "That is not a web address")
	ErrScheme      = fault.Invalid("link_scheme", "Only http and https links can be downloaded")
	ErrCredentials = fault.Invalid("link_credentials", "Links with a user name or password in them are not downloaded")
	ErrPrivate     = fault.Invalid("link_private", "That address is not on the open internet")
	ErrRedirects   = fault.Invalid("link_redirects", fmt.Sprintf("The link redirected more than %d times", MaxRedirects))
	ErrUnreachable = fault.Invalid("link_unreachable", "The link could not be reached")
	// ErrNoAnswer: nothing answered at the address. Some sites take no
	// calls from servers, only from people's own networks.
	ErrNoAnswer = fault.Invalid("link_no_answer", "The site does not answer this server. Download the file in your browser, then upload it")
	ErrSlow     = fault.Invalid("link_slow", "The link stopped answering")
	ErrBroken   = fault.Invalid("link_broken", "The download broke off")
	// ErrWebPage: the address answered with a web page (an article's
	// page, a sign-in or a bot check) where a file was asked for, and
	// the page names no file to follow.
	ErrWebPage = fault.Invalid("link_web_page", "This link opens a web page, not a file")
)

// errStatus is the refusal of an answer that is not the file. Its
// statusError says whether the server's trouble may pass (Save tries a
// 5xx, 408 or 429 again); errors.As still finds the refusal under it.
func errStatus(code int) error {
	return &statusError{code: code, refusal: fault.Invalid("link_status", "The link answered "+strconv.Itoa(code)+" "+http.StatusText(code))}
}

// statusError is an answer's status that is not the file's.
type statusError struct {
	code    int
	refusal *fault.Error
}

func (e *statusError) Error() string { return e.refusal.Error() }
func (e *statusError) Unwrap() error { return e.refusal }

// passing: the server's own trouble (5xx), a timeout or "too many
// requests", which a later attempt may not meet.
func (e *statusError) passing() bool {
	return e.code >= 500 || e.code == http.StatusRequestTimeout || e.code == http.StatusTooManyRequests
}

// errType is the refusal of bytes that are not what the name says.
func errType(ext string) error {
	return fault.Invalid("link_type", "The link's file is not a "+ext+" file")
}

// Resolver looks a host name up (net.DefaultResolver.LookupNetIP's
// shape; tests give their own).
type Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

// Fetcher opens links. One is shared by every upload; each fetch has its
// own transport, so pinned addresses and connections never pass between
// two fetches.
type Fetcher struct {
	allow   func(netip.Addr) bool
	resolve Resolver
	// local are the networks this machine's interfaces are on (Docker's
	// among them), refused like private ones.
	local []netip.Prefix
	// idle is IdleTimeout (tests shorten it).
	idle time.Duration
	// agent is the User-Agent sent.
	agent string
	// lax: a preview may be http and on any port (tests' own servers;
	// preview.go, strict).
	lax bool
}

// New is the fetcher a deployment uses: the open internet only.
// allowPrivate (FILES_LINK_ALLOW_PRIVATE) lets tests on one machine reach
// local servers; it is never set on a deployment.
func New(allowPrivate bool) *Fetcher {
	f := &Fetcher{allow: netguard.Internet, resolve: lookup, idle: IdleTimeout, agent: "Hearth"}
	if allowPrivate {
		f.allow, f.lax = func(netip.Addr) bool { return true }, true
	} else {
		f.local = interfaceNets()
	}
	return f
}

// NewWith is a fetcher with its own judge of addresses and resolver
// (tests: a stand-in DNS whose answers change, a judge that takes the
// test server's loopback address as the internet).
func NewWith(allow func(netip.Addr) bool, resolve Resolver, idle time.Duration) *Fetcher {
	return &Fetcher{allow: allow, resolve: resolve, idle: idle, agent: "Hearth"}
}

func lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// interfaceNets lists the networks of this machine's interfaces.
func interfaceNets() []netip.Prefix {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Prefix
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if p, err := netip.ParsePrefix(n.String()); err == nil {
				out = append(out, p.Masked())
			}
		}
	}
	return out
}

// ok judges one address.
func (f *Fetcher) ok(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !f.allow(ip) {
		return false
	}
	for _, p := range f.local {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Check judges an address as typed, before anything is fetched: a web
// address, http or https, no credentials, not too long, and not an IP
// address off the internet. (Names are judged when they are resolved.)
func (f *Fetcher) Check(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > MaxURL {
		return nil, ErrAddress
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, ErrAddress
	}
	return u, f.checkURL(u)
}

func (f *Fetcher) checkURL(u *url.URL) error {
	if s := strings.ToLower(u.Scheme); s != "http" && s != "https" {
		return ErrScheme
	}
	if u.User != nil {
		return ErrCredentials
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !f.ok(ip) {
		return ErrPrivate
	}
	return nil
}

// pins holds the address each host of one fetch was resolved to.
type pins struct {
	f  *Fetcher
	mu sync.Mutex
	m  map[string]netip.Addr
}

// of is host's pinned address: looked up the first time, every answer
// judged (one answer off the internet refuses the name), the first kept.
func (p *pins) of(ctx context.Context, host string) (netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !p.f.ok(ip) {
			return netip.Addr{}, ErrPrivate
		}
		return ip.Unmap(), nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ip, ok := p.m[host]; ok {
		return ip, nil
	}
	addrs, err := p.f.resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		// Only the answer "no such name" is for good: a name server that
		// is slow or failing may answer the next time.
		var de *net.DNSError
		if err != nil && !(errors.As(err, &de) && de.IsNotFound) {
			return netip.Addr{}, ErrUnreachable
		}
		return netip.Addr{}, errNoHost
	}
	for _, a := range addrs {
		if !p.f.ok(a) {
			return netip.Addr{}, ErrPrivate
		}
	}
	p.m[host] = addrs[0].Unmap()
	return p.m[host], nil
}

// transport is one fetch's own transport: every host resolved once
// through p and judged, the connection made to that pinned address and
// judged again as the socket connects, no proxy, no compression, no
// connection kept for another fetch.
func (f *Fetcher) transport(p *pins) *http.Transport {
	dialer := netguard.Guarded(&net.Dialer{Timeout: DialTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || !f.ok(ip) {
			return ErrPrivate
		}
		return nil
	}})
	return &http.Transport{
		// No proxy: with one, the address dialled would be the proxy's.
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ip, err := p.of(ctx, host)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		},
		TLSHandshakeTimeout:    TLSTimeout,
		ResponseHeaderTimeout:  HeaderTimeout,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// ErrTooLong: an answer to Post longer than its caller takes.
var ErrTooLong = fault.Invalid("link_too_long", "The answer was too long")

// Post sends body to an address with POST (Talk's outgoing bots: an
// address an admin set, held to the same rules as a person's link) and
// gives the answer's status and body, at most max bytes. It follows no
// redirect: a 3xx comes back as the status. The caller's context bounds
// the whole exchange; the errors are the refusals above, never one that
// carries the address (it may hold a secret).
func (f *Fetcher) Post(ctx context.Context, raw string, header http.Header, body []byte, max int64) (int, []byte, error) {
	u, err := f.Check(raw)
	if err != nil {
		return 0, nil, err
	}
	client := &http.Client{Transport: f.transport(&pins{f: f, m: map[string]netip.Addr{}}),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, ErrAddress
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", f.agent)
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, nil, ErrSlow
		}
		return 0, nil, refusal(err)
	}
	defer res.Body.Close()
	if res.ContentLength > max {
		return res.StatusCode, nil, ErrTooLong
	}
	out, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return res.StatusCode, nil, ErrSlow
	case err != nil:
		return res.StatusCode, nil, ErrBroken
	case int64(len(out)) > max:
		return res.StatusCode, nil, ErrTooLong
	}
	return res.StatusCode, out, nil
}

// Download is an answer being read: the file's name, its kind as its
// first bytes show it, the size announced (-1 when not), and the body,
// cut at the limit. Close it.
type Download struct {
	// URL is where the file came from, after redirects.
	URL  string
	Name string
	Type string
	Size int64
	Body io.ReadCloser
	// Validator is what tells this file's bytes from another version's
	// at the same address: a strong ETag, else Last-Modified; "" when the
	// answer gave neither (or was compressed), and then a broken download
	// can only start again from its first byte.
	Validator string
	// Ranges: the server said it takes byte ranges (Accept-Ranges: bytes),
	// so the file may be fetched in parts over several connections.
	Ranges bool
	// sess is the fetch's own connection rules (pinned addresses,
	// cookies), which Save's parts go on with.
	sess *session
}

// Open fetches raw and reads the answer's headers and first bytes. max
// is the most the body may be; over is the refusal when it is more (the
// admins' limit or the storage's room: the caller knows which).
//
// An answer that is a web page where a file was asked for (a journal's
// landing page, a DOI's, a sign-in or bot-check page) is followed to the
// file the page names for itself, at most MaxPages times: its
// citation_pdf_url (the scholarly metadata most publishers write) or a
// <meta http-equiv="refresh"> to another address. A page that names
// none is refused as ErrWebPage. One fetch keeps its cookies across its
// redirects and pages (some publishers send a session cookie and then
// the file) and drops them when it ends.
func (f *Fetcher) Open(ctx context.Context, raw string, max int64, over error) (*Download, error) {
	u, err := f.Check(raw)
	if err != nil {
		return nil, err
	}
	sess, err := f.session()
	if err != nil {
		return nil, err
	}
	for page := 0; ; page++ {
		dl, next, err := sess.get(ctx, u, max, over)
		if !errors.Is(err, ErrWebPage) {
			return dl, err
		}
		if next == nil || page == MaxPages {
			return nil, ErrWebPage
		}
		if err := f.checkURL(next); err != nil {
			return nil, err
		}
		u = next
	}
}

// session is one fetch's rules for its connections: each host resolved
// once and pinned (pins), every redirect judged before it is followed,
// cookies kept for the fetch alone. A fetch's pages and, in Save, all its
// parts and attempts go through one session, so a name that answers
// differently later (rebinding) never moves a part to another address.
type session struct {
	f      *Fetcher
	client *http.Client
}

func (f *Fetcher) session() (*session, error) {
	jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	if err != nil {
		return nil, err
	}
	p := &pins{f: f, m: map[string]netip.Addr{}}
	client := &http.Client{Transport: f.transport(p), Jar: jar, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > MaxRedirects {
			return ErrRedirects
		}
		if err := f.checkURL(req.URL); err != nil {
			return err
		}
		// Judged now, before the redirect is followed.
		_, err := p.of(req.Context(), req.URL.Hostname())
		return err
	}}
	return &session{f: f, client: client}, nil
}

// do sends a GET for u with the extra headers, its context cancelled
// with a cause by the caller's idle watch.
func (s *session) do(ctx context.Context, u string, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, ErrAddress
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", s.f.agent)
	req.Header.Set("Accept", "*/*")
	res, err := s.client.Do(req)
	if err != nil {
		// The connection's own time limit says "deadline exceeded" as the
		// caller's does: it is the site's silence while the caller waits on.
		var ne net.Error
		if ctx.Err() == nil && errors.As(err, &ne) && ne.Timeout() {
			return nil, ErrNoAnswer
		}
		return nil, refusal(err)
	}
	return res, nil
}

// get is one fetch of u. A web page where a file was asked for comes
// back as ErrWebPage with the address the page names for its file, nil
// when it names none.
func (s *session) get(ctx context.Context, u *url.URL, max int64, over error) (*Download, *url.URL, error) {
	// The idle watch: a body that sends nothing for a while ends the
	// fetch (its cause says why).
	ctx, cancel := context.WithCancelCause(ctx)
	res, err := s.do(ctx, u.String(), nil)
	if err != nil {
		cancel(nil)
		return nil, nil, err
	}
	fail := func(err error) (*Download, *url.URL, error) {
		res.Body.Close()
		cancel(nil)
		return nil, nil, err
	}
	if res.StatusCode != http.StatusOK {
		return fail(errStatus(res.StatusCode))
	}
	size := res.ContentLength
	var raw io.Reader = res.Body
	validator, ranges := validatorOf(res.Header), acceptsRanges(res.Header)
	if strings.EqualFold(strings.TrimSpace(res.Header.Get("Content-Encoding")), "gzip") {
		// Compressed although no compression was asked for (some servers
		// do): the file is what it unpacks to, counted and cut unpacked,
		// and its size is not known before. Ranges would count the
		// packed bytes, so such a file is never resumed or split.
		raw, size, validator, ranges = &gunzip{src: res.Body}, -1, "", false
	}
	if size > max {
		return fail(over)
	}
	b := watch(ctx, cancel, res.Body, raw, max, over, s.f.idle)
	// The first bytes, for the kind (fewer when the file is shorter):
	// DetectContentType's 512 waited for, and up to sniffLen of what came
	// with them (never waited for: a body may pause after its start).
	head, err := b.r.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		b.Close()
		return nil, nil, err
	}
	if n := min(b.r.Buffered(), sniffLen); n > len(head) {
		head, _ = b.r.Peek(n)
	}
	kind := sniff(head)
	name, err := nameFor(res, kind)
	if errors.Is(err, ErrWebPage) {
		next := fileLink(io.LimitReader(b, maxPage), res.Request.URL)
		b.Close()
		return nil, next, ErrWebPage
	}
	if err != nil {
		b.Close()
		return nil, nil, err
	}
	return &Download{URL: res.Request.URL.String(), Name: name, Type: kind, Size: size, Body: b,
		Validator: validator, Ranges: ranges && size > 0, sess: s}, nil, nil
}

// validatorOf is the answer's validator for If-Range: a strong ETag
// (a weak one, W/"...", may not be used there), else Last-Modified.
func validatorOf(h http.Header) string {
	if e := strings.TrimSpace(h.Get("ETag")); strings.HasPrefix(e, `"`) {
		return e
	}
	if lm := strings.TrimSpace(h.Get("Last-Modified")); lm != "" {
		if _, err := http.ParseTime(lm); err == nil {
			return lm
		}
	}
	return ""
}

// acceptsRanges: the answer says it takes byte ranges.
func acceptsRanges(h http.Header) bool {
	for _, v := range strings.Split(h.Get("Accept-Ranges"), ",") {
		if strings.EqualFold(strings.TrimSpace(v), "bytes") {
			return true
		}
	}
	return false
}

// gunzip unpacks a gzip body, its header read on the first Read (so the
// idle watch is running by then).
type gunzip struct {
	src io.Reader
	z   *gzip.Reader
}

func (g *gunzip) Read(p []byte) (int, error) {
	if g.z == nil {
		z, err := gzip.NewReader(g.src)
		if err != nil {
			return 0, ErrBroken
		}
		g.z = z
	}
	return g.z.Read(p)
}

// fileLink is the address a web page names for its file: its
// citation_pdf_url, else a <meta http-equiv="refresh"> target, resolved
// against the page's address; nil when it names none, or only itself.
// Only the page's head is read (both live there).
func fileLink(page io.Reader, base *url.URL) *url.URL {
	var cite, refresh string
	z := html.NewTokenizer(page)
	for cite == "" {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		t := z.Token()
		if t.DataAtom == atom.Body {
			break
		}
		if t.DataAtom != atom.Meta {
			continue
		}
		var name, equiv, content string
		for _, a := range t.Attr {
			switch strings.ToLower(a.Key) {
			case "name":
				name = strings.ToLower(a.Val)
			case "http-equiv":
				equiv = strings.ToLower(a.Val)
			case "content":
				content = strings.TrimSpace(a.Val)
			}
		}
		switch {
		case name == "citation_pdf_url" && content != "":
			cite = content
		case equiv == "refresh" && refresh == "":
			refresh = refreshTarget(content)
		}
	}
	for _, ref := range []string{cite, refresh} {
		if ref == "" {
			continue
		}
		if u, err := base.Parse(ref); err == nil && u.String() != base.String() {
			return u
		}
	}
	return nil
}

// refreshTarget is the address in a refresh's content ("0; url=/next"),
// "" when it has none (a page that reloads itself).
func refreshTarget(content string) string {
	_, rest, ok := strings.Cut(content, ";")
	if !ok {
		return ""
	}
	rest = strings.TrimSpace(rest)
	if len(rest) < 4 || !strings.EqualFold(rest[:4], "url=") {
		return ""
	}
	return strings.Trim(strings.TrimSpace(rest[4:]), `'"`)
}

// refusal turns a failed request into its refusal: one of ours as it
// is (a private address, too many redirects), the idle watch's, or that
// the link could not be reached.
func refusal(err error) error {
	if errors.Is(err, errNoHost) {
		return errNoHost
	}
	var f *fault.Error
	if errors.As(err, &f) {
		return f
	}
	if errors.Is(err, ErrPrivate) {
		return ErrPrivate
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return ErrUnreachable
}

// readerFunc is a function as an io.Reader.
type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// body is the answer's body: counted, cut at the limit, and watched for
// silence (each read that brings bytes puts the idle watch back).
type body struct {
	// rc is the answer's body (closed at the end), src what is read: rc
	// itself, or rc unpacked.
	rc     io.ReadCloser
	src    io.Reader
	r      *bufio.Reader
	n, max int64
	over   error
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration
	timer  *time.Timer
}

// watch is res's body (rc; src what is read of it) counted, cut at max
// with over, and dropped with ErrSlow when it sends nothing for idle:
// the timer cancels ctx with that cause, which ends a read that waits.
func watch(ctx context.Context, cancel context.CancelCauseFunc, rc io.ReadCloser, src io.Reader, max int64, over error, idle time.Duration) *body {
	b := &body{rc: rc, src: src, max: max, over: over, ctx: ctx, cancel: cancel, idle: idle}
	b.timer = time.AfterFunc(idle, func() { cancel(ErrSlow) })
	b.r = bufio.NewReaderSize(readerFunc(b.read), 4096)
	return b
}

func (b *body) read(p []byte) (int, error) {
	k, err := b.src.Read(p)
	if k > 0 {
		b.timer.Reset(b.idle)
		b.n += int64(k)
		if b.n > b.max {
			return 0, b.over
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		if c := context.Cause(b.ctx); errors.Is(c, ErrSlow) {
			return k, ErrSlow
		} else if c != nil {
			return k, c
		}
		return k, ErrBroken
	}
	return k, err
}

func (b *body) Read(p []byte) (int, error) { return b.r.Read(p) }

func (b *body) Close() error {
	b.timer.Stop()
	err := b.rc.Close()
	b.cancel(nil)
	return err
}

// sniff is the kind the bytes show (http.DetectContentType's, without
// its parameters).
// A PDF is also known by "%PDF-" later in its first bytes, when they
// show no other kind (some carry a byte-order mark or a line of junk
// first, which PDF readers allow and DetectContentType does not).
func sniff(head []byte) string {
	t := http.DetectContentType(head)
	if (strings.HasPrefix(t, "text/plain") || t == "application/octet-stream") && bytes.Contains(head, []byte("%PDF-")) {
		return "application/pdf"
	}
	if i := strings.IndexByte(t, ';'); i > 0 {
		t = t[:i]
	}
	return t
}

// signatures are the extensions whose kind a file's first bytes show
// reliably, with the kinds that agree with them. A name with one of these
// whose bytes are something else is refused; any other extension is
// taken as it is.
var signatures = map[string][]string{
	".pdf":  {"application/pdf"},
	".png":  {"image/png"},
	".jpg":  {"image/jpeg"},
	".jpeg": {"image/jpeg"},
	".gif":  {"image/gif"},
	".webp": {"image/webp"},
	".bmp":  {"image/bmp"},
	".zip":  {"application/zip"},
	".docx": {"application/zip"},
	".xlsx": {"application/zip"},
	".pptx": {"application/zip"},
	".odt":  {"application/zip"},
	".ods":  {"application/zip"},
	".odp":  {"application/zip"},
	".epub": {"application/zip"},
	".gz":   {"application/x-gzip"},
	".tgz":  {"application/x-gzip"},
	".rar":  {"application/x-rar-compressed"},
	".mp3":  {"audio/mpeg"},
	".wav":  {"audio/wave"},
	".mp4":  {"video/mp4"},
	".webm": {"video/webm"},
	".ogg":  {"application/ogg", "audio/ogg", "video/ogg"},
}

// extensions name a file that has none from its kind (the bytes' kind
// first, then the answer's Content-Type).
var extensions = map[string]string{
	"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
	"image/bmp": ".bmp", "image/svg+xml": ".svg", "application/zip": ".zip", "application/x-gzip": ".gz",
	"application/gzip": ".gz", "application/x-rar-compressed": ".rar", "audio/mpeg": ".mp3", "audio/wave": ".wav",
	"video/mp4": ".mp4", "video/webm": ".webm", "application/ogg": ".ogg", "text/html": ".html", "text/plain": ".txt",
	"text/csv": ".csv", "application/json": ".json", "text/markdown": ".md", "application/epub+zip": ".epub",
	"text/xml": ".xml", "application/xml": ".xml",
}

// pages are the extensions a web page is asked for by.
var pages = map[string]bool{".html": true, ".htm": true, ".xhtml": true, ".shtml": true}

// texts are the extensions of plain text that may begin as a page does.
var texts = map[string]bool{".md": true, ".markdown": true, ".txt": true}

// nameFor is the file's name: Content-Disposition's, else the last part
// of the address it came from (after redirects), else "download";
// cleaned to a name Files takes. The bytes' kind decides: a web page is
// ErrWebPage unless the name asks for one; a name whose extension's
// kind the bytes show to be another known kind takes that kind's
// extension ("photo.jpg" that is a PNG is "photo.png"); one whose bytes
// show nothing of its kind is refused; a name with no extension, or only a
// number for one, is given its kind's.
func nameFor(res *http.Response, kind string) (string, error) {
	name := ""
	if cd := res.Header.Get("Content-Disposition"); cd != "" {
		if _, ps, err := mime.ParseMediaType(cd); err == nil {
			name = ps["filename"]
		}
	}
	if name == "" && res.Request != nil {
		name = path.Base(res.Request.URL.Path)
	}
	name = clean(name)
	ext := strings.ToLower(path.Ext(name))
	sent, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if kind == "text/html" {
		// Markdown may begin with a tag: the server says which it is.
		if pages[ext] || texts[ext] && sent != "text/html" {
			return name, nil
		}
		return "", ErrWebPage
	}
	if kind == "application/octet-stream" && (ext == ".mp3" || ext == ".mp4") {
		// Not every one is known by its first bytes: an MP3 without tags,
		// an MP4 of a brand that does not name it.
		return name, nil
	}
	if want, ok := signatures[ext]; ok {
		for _, k := range want {
			if k == kind {
				return name, nil
			}
		}
		if e, known := extensions[kind]; known && signed(kind) {
			return strings.TrimSuffix(name, path.Ext(name)) + e, nil
		}
		return "", errType(ext)
	}
	if ext != "" && strings.Trim(ext[1:], "0123456789") == "" && signed(kind) {
		// The number a paper's address ends in ("2301.12345").
		return name + extensions[kind], nil
	}
	if ext == "" {
		if e, ok := extensions[kind]; ok && kind != "text/plain" && kind != "application/octet-stream" {
			name += e
		} else if extensions[sent] != "" && sent != "text/html" {
			name += extensions[sent]
		} else if e, ok := extensions[kind]; ok {
			name += e
		}
	}
	return name, nil
}

// signed: kind is one the first bytes show reliably (one of signatures').
func signed(kind string) bool {
	for _, ks := range signatures {
		for _, k := range ks {
			if k == kind {
				return true
			}
		}
	}
	return false
}

// clean makes a name Files takes: its last part only (no folders), no
// control or invisible characters, no dots or spaces at its ends (a
// leading dot would hide it), at most 200 bytes with its extension
// kept; "download" when nothing is left.
func clean(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" {
		name = "download"
	}
	const most = 200
	if len(name) > most {
		ext := path.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		base := name[:most-len(ext)]
		for !utf8.ValidString(base) {
			base = base[:len(base)-1]
		}
		name = base + ext
	}
	return name
}
