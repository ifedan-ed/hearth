// Package webdav is the storage backend on a WebDAV server: any WebDAV
// share, and (through NewFileServer) a folder of another Hearth or a
// server compatible with the sync apps, which serve files over WebDAV at
// /remote.php/dav/files/<user>/.
//
// A small client of its own over net/http: PROPFIND (Depth 0 and 1), GET
// with Range, PUT, MKCOL, DELETE, MOVE and COPY are all it needs, and
// owning it means ranges, Overwrite headers and error codes are handled
// exactly as the contract wants. Writes go to a temporary name and are
// moved over the target with Overwrite: T, because not every server keeps
// the old file when a PUT breaks off.
package webdav

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/storage"
	"hearth/internal/storage/treefs"
)

// Config is one WebDAV mount.
type Config struct {
	// URL is the folder the mount shows, e.g.
	// https://dav.example.com/files/dan/ (a trailing slash is added).
	URL      string
	Username string
	Password string
	// Authorization, when set, is the header sent instead of them.
	Authorization string
	// InsecureTLS skips certificate checks (a self-signed NAS), only when
	// set on purpose.
	InsecureTLS bool
	// Timeout is per request without a body, 30 s when 0; DELETE, MOVE and
	// COPY, where the server may have much to do, get slowFactor times it.
	Timeout time.Duration
	// ListTimeout is for one PROPFIND, reading its answer included
	// (2 min when 0): a server that never finishes a listing is let go.
	ListTimeout time.Duration
	// Transport, when set, carries the requests (federation passes one that
	// refuses private addresses); InsecureTLS and Dialer are then ignored.
	Transport http.RoundTripper
	// Dialer, when set, makes every connection: the first and each
	// redirect's, so a server that answers with a redirect to another
	// address is judged again at that address. A person's own mount or
	// backup target passes the one that reaches the open internet only
	// (external.OwnDialer). No proxy is used then: through a proxy the
	// dialer would judge the proxy's address, not the server's.
	Dialer *net.Dialer
	// RootLevels is how many of URL's last folders the backend may make
	// when they are not there (MakeRoot): a file server's chosen folder
	// under the person's files (NewFileServer); 0 is the URL's last
	// folder alone.
	RootLevels int
}

// Backend is a WebDAV mount.
type Backend struct {
	*treefs.Backend
	ops *ops
}

// New checks cfg.
func New(cfg Config) (*Backend, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("webdav: the URL must be an http(s) address")
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	u.RawPath = ""
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.ListTimeout == 0 {
		cfg.ListTimeout = 2 * time.Minute
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.InsecureTLS {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	if cfg.Dialer != nil {
		tr.Proxy = nil
		tr.DialContext = cfg.Dialer.DialContext
	}
	var rt http.RoundTripper = tr
	if cfg.Transport != nil {
		rt = cfg.Transport
	}
	o := &ops{cfg: cfg, base: u, http: &http.Client{Transport: rt, CheckRedirect: sameMethod}, maxListing: MaxListing}
	o.slow = o.http
	if t, ok := rt.(*http.Transport); ok && t.ResponseHeaderTimeout > 0 {
		t = t.Clone()
		t.ResponseHeaderTimeout = 0
		o.slow = &http.Client{Transport: t, CheckRedirect: sameMethod}
	}
	return &Backend{Backend: treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), ops: o}, nil
}

// sameMethod keeps a redirect from turning a request into another: after
// a 301 or 302 the HTTP client goes on with a GET, whose 200 would pass
// for the answer to a DELETE or a PUT. Such a redirect is the answer then.
func sameMethod(req *http.Request, via []*http.Request) error {
	if req.Method != via[0].Method {
		return http.ErrUseLastResponse
	}
	if len(via) >= 10 {
		return errors.New("webdav: too many redirects")
	}
	return nil
}

// NewFileServer mounts folder root of user's files on a Hearth or
// compatible server at serverURL (https://cloud.example.com), signing in with an app
// password. dialer is Config.Dialer (nil: the system's).
func NewFileServer(serverURL, user, appPassword, root string, insecureTLS bool, dialer *net.Dialer) (*Backend, error) {
	u := strings.TrimRight(serverURL, "/") + "/remote.php/dav/files/" + url.PathEscape(user) + "/"
	for _, part := range strings.Split(strings.Trim(root, "/"), "/") {
		if part != "" {
			u += url.PathEscape(part) + "/"
		}
	}
	levels := 0
	for _, part := range strings.Split(strings.Trim(root, "/"), "/") {
		if part != "" {
			levels++
		}
	}
	return New(Config{URL: u, Username: user, Password: appPassword, InsecureTLS: insecureTLS, Dialer: dialer, RootLevels: levels})
}

// MakeRoot makes the backend's own folder when it is not there yet, so a
// backup to a folder named but never made writes there instead of
// failing every file: a file server's chosen folder level by level under
// the person's files (Config.RootLevels), a plain WebDAV address's last
// folder. A folder already there is left as it is.
func (b *Backend) MakeRoot(ctx context.Context) error {
	if _, err := b.Stat(ctx, ""); !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	segs := strings.Split(strings.Trim(b.ops.base.EscapedPath(), "/"), "/")
	n := min(max(b.ops.cfg.RootLevels, 1), len(segs))
	for i := len(segs) - n; i < len(segs); i++ {
		u := *b.ops.base
		u.RawPath = "/" + strings.Join(segs[:i+1], "/") + "/"
		u.Path, _ = url.PathUnescape(u.RawPath)
		cctx, cancel := context.WithTimeout(ctx, b.ops.cfg.Timeout)
		req, err := http.NewRequestWithContext(cctx, "MKCOL", u.String(), nil)
		if err != nil {
			cancel()
			return err
		}
		resp, err := b.ops.send(req, nil)
		if err != nil {
			cancel()
			return err
		}
		// 405: the folder is there already (made meanwhile, or a level
		// above the one missing).
		err = check(resp, http.StatusCreated, http.StatusMethodNotAllowed)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// Check stats the root folder.
func (b *Backend) Check(ctx context.Context) error {
	_, err := b.Stat(ctx, "")
	return err
}

type ops struct {
	cfg  Config
	base *url.URL
	http *http.Client
	// slow is http for DELETE, MOVE and COPY, which a server answers when
	// all of it is done: without the transport's own limit for an answer.
	slow *http.Client
	// maxListing is MaxListing (tests lower it).
	maxListing int64
}

// url is p's address, every segment escaped; folders end in "/".
func (o *ops) url(p string, dir bool) string {
	u := *o.base
	if p != "" {
		segs := strings.Split(p, "/")
		for i, s := range segs {
			segs[i] = url.PathEscape(s)
		}
		u.RawPath = o.base.EscapedPath() + strings.Join(segs, "/")
		u.Path, _ = url.PathUnescape(u.RawPath)
		if dir {
			u.RawPath += "/"
			u.Path += "/"
		}
	}
	return u.String()
}

// request sends one request. timeout, when not 0, covers all of it, the
// reading of the answer included (it ends when the body is closed):
// every request but a file's upload and download has one.
func (o *ops) request(ctx context.Context, method, p string, dir bool, body io.Reader, size int64, header map[string]string, timeout time.Duration) (*http.Response, error) {
	if timeout <= 0 {
		return o.roundTrip(ctx, method, p, dir, body, size, header)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	resp, err := o.roundTrip(ctx, method, p, dir, body, size, header)
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = cancelOnClose{resp.Body, cancel}
	return resp, nil
}

// roundTrip builds and sends the request under ctx.
func (o *ops) roundTrip(ctx context.Context, method, p string, dir bool, body io.Reader, size int64, header map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, o.url(p, dir), body)
	if err != nil {
		return nil, err
	}
	if body != nil && size >= 0 {
		req.ContentLength = size
	}
	return o.send(req, header)
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func (o *ops) send(req *http.Request, header map[string]string) (*http.Response, error) {
	if o.cfg.Authorization != "" {
		req.Header.Set("Authorization", o.cfg.Authorization)
	} else if o.cfg.Username != "" || o.cfg.Password != "" {
		req.SetBasicAuth(o.cfg.Username, o.cfg.Password)
	}
	req.Header.Set(MountHeader, "1")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	if slow(req.Method) {
		return o.slow.Do(req)
	}
	return o.http.Do(req)
}

// slowFactor makes an hour of the usual 30 seconds.
const slowFactor = 120

func slow(method string) bool {
	return method == http.MethodDelete || method == "MOVE" || method == "COPY"
}

// check turns a status into the backend's errors and closes the body.
// The error names the method and the status code only, never the
// server's own words (its status text or body): a mount's check shows
// the error to whoever made the mount, and what a server answers is not
// theirs to read when the address turns out to be something else.
func check(resp *http.Response, ok ...int) error {
	for _, c := range ok {
		if resp.StatusCode == c {
			return nil
		}
	}
	resp.Body.Close()
	err := fmt.Errorf("webdav: %s answered %d %s", resp.Request.Method, resp.StatusCode, http.StatusText(resp.StatusCode))
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusConflict:
		// 409 is "a parent is missing" for PUT, MKCOL, MOVE and COPY.
		return fmt.Errorf("%w: %v", storage.ErrNotFound, err)
	case http.StatusForbidden:
		// A change refused to an account that is signed in: it may only
		// read there. (A refused read is the far side's failure.)
		switch resp.Request.Method {
		case http.MethodPut, http.MethodDelete, "MKCOL", "MOVE", "COPY":
			return fmt.Errorf("%w: %v", storage.ErrReadOnly, err)
		}
	case http.StatusPreconditionFailed:
		return fmt.Errorf("%w: %v", storage.ErrExists, err)
	}
	return err
}

func (o *ops) do(ctx context.Context, method, p string, dir bool, header map[string]string, ok ...int) error {
	timeout := o.cfg.Timeout
	if slow(method) {
		timeout *= slowFactor
	}
	resp, err := o.request(ctx, method, p, dir, nil, -1, header, timeout)
	if err != nil {
		return err
	}
	if err := check(resp, ok...); err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

// --- PROPFIND ---------------------------------------------------------

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop>` +
	`<d:resourcetype/><d:getcontentlength/><d:getlastmodified/><d:getetag/></d:prop></d:propfind>`

type multistatus struct {
	Responses []struct {
		Href     string `xml:"href"`
		Propstat []struct {
			Status string `xml:"status"`
			Prop   struct {
				ResourceType struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
				Length   string `xml:"getcontentlength"`
				Modified string `xml:"getlastmodified"`
				ETag     string `xml:"getetag"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

// MaxListing is the most bytes of one PROPFIND answer that are read:
// about 80,000 entries with the four properties asked for. The answer is
// decoded whole in this process, so without a limit a server (a federated
// share's, a person's own mount's) that goes on listing would take all
// the memory there is.
const MaxListing = 32 << 20

// MountHeader is on every request this client makes: it tells a Hearth
// at the other end that the request comes from storage mounted on a
// Hearth (external storage, another server's share), so that Hearth
// shows it its own storage only, never its mounts of other servers
// (internal/files FromMount). Without it a mount of a Hearth by itself
// could call itself round a loop until every hold waited. Other servers
// ignore it.
const MountHeader = "X-Hearth-Mount"

// errListingTooLarge is a listing past MaxListing: refused, not cut
// short, since a folder missing entries would look emptier than it is.
var errListingTooLarge = errors.New("webdav: the folder's listing is too large")

// capped reads at most its limit from a body and then fails.
type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errListingTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// entryName is the name an href's last segment spells. It is taken from
// the escaped path, so an escaped slash stays inside the name (which
// storage.ValidName then refuses) instead of splitting it.
func entryName(h *url.URL) (string, bool) {
	raw := strings.TrimSuffix(h.EscapedPath(), "/")
	name, err := url.PathUnescape(raw[strings.LastIndex(raw, "/")+1:])
	return name, err == nil
}

func (o *ops) propfind(ctx context.Context, p string, depth string) ([]storage.Info, error) {
	ask := func(dir bool) (*http.Response, error) {
		return o.request(ctx, "PROPFIND", p, dir, strings.NewReader(propfindBody), int64(len(propfindBody)),
			map[string]string{"Depth": depth, "Content-Type": "application/xml; charset=utf-8"}, o.cfg.ListTimeout)
	}
	resp, err := ask(false)
	if err != nil {
		return nil, err
	}
	// Apache sends who asks for a folder without its last slash to the
	// address with it.
	if resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound {
		if to, err := resp.Location(); err == nil && p != "" && to.Path == o.selfPath(p)+"/" {
			resp.Body.Close()
			if resp, err = ask(true); err != nil {
				return nil, err
			}
		}
	}
	if err := check(resp, http.StatusMultiStatus); err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var ms multistatus
	if err := xml.NewDecoder(&capped{r: resp.Body, left: o.maxListing}).Decode(&ms); err != nil {
		if errors.Is(err, errListingTooLarge) {
			return nil, errListingTooLarge
		}
		return nil, fmt.Errorf("webdav: PROPFIND answer: %w", err)
	}
	out := make([]storage.Info, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		h, err := url.Parse(r.Href)
		if err != nil {
			continue
		}
		name, ok := entryName(h)
		if !ok {
			continue
		}
		in := storage.Info{Name: name}
		// The entry's own path, to tell the folder itself from its children.
		in.Path = strings.TrimSuffix(h.Path, "/")
		for _, ps := range r.Propstat {
			if !strings.Contains(ps.Status, " 200 ") {
				continue
			}
			pr := ps.Prop
			in.IsDir = pr.ResourceType.Collection != nil
			if n, err := strconv.ParseInt(pr.Length, 10, 64); err == nil {
				in.Size = n
			}
			if t, err := http.ParseTime(pr.Modified); err == nil {
				in.ModTime = t
			}
			in.ETag = strings.Trim(pr.ETag, `"`)
		}
		out = append(out, in)
	}
	return out, nil
}

// selfPath is p's own path as the server writes it in hrefs.
func (o *ops) selfPath(p string) string {
	u, _ := url.Parse(o.url(p, false))
	return strings.TrimSuffix(u.Path, "/")
}

func (o *ops) Stat(ctx context.Context, p string) (storage.Info, error) {
	list, err := o.propfind(ctx, p, "0")
	if err != nil {
		return storage.Info{}, err
	}
	if len(list) == 0 {
		return storage.Info{}, storage.ErrNotFound
	}
	return list[0], nil
}

func (o *ops) List(ctx context.Context, dir string) ([]storage.Info, error) {
	list, err := o.propfind(ctx, dir, "1")
	if err != nil {
		return nil, err
	}
	self := o.selfPath(dir)
	out := list[:0]
	for _, in := range list {
		if in.Path == self {
			continue
		}
		out = append(out, in)
	}
	return out, nil
}

func (o *ops) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.url(p, false), nil)
	if err != nil {
		return nil, err
	}
	header := map[string]string{}
	if offset > 0 {
		header["Range"] = "bytes=" + strconv.FormatInt(offset, 10) + "-"
	}
	resp, err := o.send(req, header)
	if err != nil {
		return nil, err
	}
	if err := check(resp, http.StatusOK, http.StatusPartialContent); err != nil {
		return nil, err
	}
	if offset > 0 && resp.StatusCode == http.StatusOK {
		// The server ignored the range: skip to the offset ourselves.
		if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
			resp.Body.Close()
			return nil, err
		}
	}
	return resp.Body, nil
}

func (o *ops) Create(ctx context.Context, p string, r io.Reader, size int64) error {
	if size == 0 {
		r = bytes.NewReader(nil) // an explicit empty body, not chunked encoding
	}
	resp, err := o.request(ctx, http.MethodPut, p, false, r, size, nil, 0)
	if err != nil {
		return err
	}
	if err := check(resp, http.StatusOK, http.StatusCreated, http.StatusNoContent); err != nil {
		return err
	}
	return resp.Body.Close()
}

func (o *ops) Mkdir(ctx context.Context, p string) error {
	return o.do(ctx, "MKCOL", p, true, nil, http.StatusCreated)
}

func (o *ops) RemoveFile(ctx context.Context, p string) error {
	return o.do(ctx, http.MethodDelete, p, false, nil, http.StatusOK, http.StatusNoContent)
}

func (o *ops) RemoveDir(ctx context.Context, p string) error {
	return o.do(ctx, http.MethodDelete, p, true, nil, http.StatusOK, http.StatusNoContent)
}

// RemoveAll: DELETE on a collection removes all of it.
func (o *ops) RemoveAll(ctx context.Context, p string) error { return o.RemoveDir(ctx, p) }

func (o *ops) isDir(ctx context.Context, p string) bool {
	in, err := o.Stat(ctx, p)
	return err == nil && in.IsDir
}

func (o *ops) Rename(ctx context.Context, from, to string, replace bool) error {
	overwrite := "F"
	if replace {
		overwrite = "T"
	}
	dir := !replace && o.isDir(ctx, from)
	return o.do(ctx, "MOVE", from, dir, map[string]string{"Destination": o.url(to, dir), "Overwrite": overwrite},
		http.StatusCreated, http.StatusNoContent)
}

// CopyNative copies on the server.
func (o *ops) CopyNative(ctx context.Context, from, to string) error {
	dir := o.isDir(ctx, from)
	return o.do(ctx, "COPY", from, dir, map[string]string{"Destination": o.url(to, dir), "Overwrite": "F", "Depth": "infinity"},
		http.StatusCreated, http.StatusNoContent)
}
