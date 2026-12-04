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
//   - no proxy, no cookies, no compression (the bytes are the file's).
//
// Timeouts bound the connection, the TLS handshake and the wait for the
// answer's headers; a body that sends nothing for a minute is dropped.
// The body is cut at the caller's limit (the admins' largest download or
// the room left in the folder's storage), before it is read when the
// answer announces its size. The file's name comes from
// Content-Disposition or the address's last part, and its first bytes
// must agree with its extension's kind (a ".pdf" that is a web page is
// refused: a sign-in or error page instead of the file).
package linkfetch

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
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

	"hearth/internal/fault"
	"hearth/internal/netguard"
)

// Limits of one fetch.
const (
	MaxRedirects  = 5
	DialTimeout   = 10 * time.Second
	TLSTimeout    = 10 * time.Second
	HeaderTimeout = 30 * time.Second
	// IdleTimeout: a body that sends nothing this long is dropped.
	IdleTimeout = time.Minute
	// MaxURL is the longest address taken.
	MaxURL = 4096
)

// Refusals, in the person's words: the upload's record keeps the message.
var (
	ErrAddress     = fault.Invalid("link_address", "That is not a web address")
	ErrScheme      = fault.Invalid("link_scheme", "Only http and https links can be downloaded")
	ErrCredentials = fault.Invalid("link_credentials", "Links with a user name or password in them are not downloaded")
	ErrPrivate     = fault.Invalid("link_private", "That address is not on the open internet")
	ErrRedirects   = fault.Invalid("link_redirects", fmt.Sprintf("The link redirected more than %d times", MaxRedirects))
	ErrUnreachable = fault.Invalid("link_unreachable", "The link could not be reached")
	ErrSlow        = fault.Invalid("link_slow", "The link stopped answering")
	ErrBroken      = fault.Invalid("link_broken", "The download broke off")
)

// errStatus is the refusal of an answer that is not the file.
func errStatus(code int) error {
	return fault.Invalid("link_status", "The link answered "+strconv.Itoa(code)+" "+http.StatusText(code))
}

// errType is the refusal of bytes that are not what the name says.
func errType(ext string) error {
	return fault.Invalid("link_type", "The link's content is not a "+ext+" file")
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
}

// New is the fetcher a deployment uses: the open internet only.
// allowPrivate (FILES_LINK_ALLOW_PRIVATE) lets tests on one machine reach
// local servers; it is never set on a deployment.
func New(allowPrivate bool) *Fetcher {
	f := &Fetcher{allow: netguard.Internet, resolve: lookup, idle: IdleTimeout, agent: "Hearth"}
	if allowPrivate {
		f.allow = func(netip.Addr) bool { return true }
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
		return netip.Addr{}, ErrUnreachable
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
	dialer := &net.Dialer{Timeout: DialTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || !f.ok(ip) {
			return ErrPrivate
		}
		return nil
	}}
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
}

// Open fetches raw and reads the answer's headers and first bytes. max
// is the most the body may be; over is the refusal when it is more (the
// admins' limit or the storage's room: the caller knows which).
func (f *Fetcher) Open(ctx context.Context, raw string, max int64, over error) (*Download, error) {
	u, err := f.Check(raw)
	if err != nil {
		return nil, err
	}
	// The idle watch: a body that sends nothing for a while ends the
	// fetch (its cause says why).
	ctx, cancel := context.WithCancelCause(ctx)
	p := &pins{f: f, m: map[string]netip.Addr{}}
	tr := f.transport(p)
	client := &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		cancel(nil)
		return nil, ErrAddress
	}
	req.Header.Set("User-Agent", f.agent)
	req.Header.Set("Accept", "*/*")
	res, err := client.Do(req)
	if err != nil {
		cancel(nil)
		return nil, refusal(err)
	}
	fail := func(err error) (*Download, error) {
		res.Body.Close()
		cancel(nil)
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return fail(errStatus(res.StatusCode))
	}
	if res.ContentLength > max {
		return fail(over)
	}
	b := &body{rc: res.Body, max: max, over: over, ctx: ctx, cancel: cancel, idle: f.idle}
	b.timer = time.AfterFunc(f.idle, func() { cancel(ErrSlow) })
	b.r = bufio.NewReaderSize(readerFunc(b.read), 4096)
	// The first bytes, for the kind (fewer when the file is shorter).
	head, err := b.r.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		b.Close()
		return nil, err
	}
	kind := sniff(head)
	name, err := nameFor(res, kind)
	if err != nil {
		b.Close()
		return nil, err
	}
	return &Download{URL: res.Request.URL.String(), Name: name, Type: kind, Size: res.ContentLength, Body: b}, nil
}

// refusal turns a failed request into its refusal: one of ours as it
// is (a private address, too many redirects), the idle watch's, or that
// the link could not be reached.
func refusal(err error) error {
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
	rc     io.ReadCloser
	r      *bufio.Reader
	n, max int64
	over   error
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration
	timer  *time.Timer
}

func (b *body) read(p []byte) (int, error) {
	k, err := b.rc.Read(p)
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
func sniff(head []byte) string {
	t := http.DetectContentType(head)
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

// nameFor is the file's name: Content-Disposition's, else the address's
// last part (after redirects), else "download"; cleaned to a name Files
// takes, given the extension of its kind when it has none, and refused
// when its extension's kind and its bytes disagree.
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
	if want, ok := signatures[ext]; ok {
		for _, k := range want {
			if k == kind {
				return name, nil
			}
		}
		return "", errType(ext)
	}
	if ext == "" {
		if e, ok := extensions[kind]; ok && kind != "text/plain" && kind != "application/octet-stream" {
			name += e
		} else if t, _, err := mime.ParseMediaType(res.Header.Get("Content-Type")); err == nil && extensions[t] != "" {
			name += extensions[t]
		} else if e, ok := extensions[kind]; ok {
			name += e
		}
	}
	return name, nil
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
