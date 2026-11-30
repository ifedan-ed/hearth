// Package webdav is the storage backend on a WebDAV server: any WebDAV
// share, and (through NewNextcloud) a folder of another Nextcloud or
// Hearth, which serve their files over WebDAV at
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
	"net/http"
	"net/url"
	"path"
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
	// InsecureTLS skips certificate checks (a self-signed NAS), only when
	// set on purpose.
	InsecureTLS bool
	Timeout     time.Duration // per request without a body; 30 s when 0
	// Transport, when set, carries the requests (federation passes one that
	// refuses private addresses); InsecureTLS is then ignored.
	Transport http.RoundTripper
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
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.InsecureTLS {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	var rt http.RoundTripper = tr
	if cfg.Transport != nil {
		rt = cfg.Transport
	}
	o := &ops{cfg: cfg, base: u, http: &http.Client{Transport: rt}}
	return &Backend{Backend: treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), ops: o}, nil
}

// NewNextcloud mounts folder root of user's files on a Nextcloud or Hearth
// server at serverURL (https://cloud.example.com), signing in with an app
// password.
func NewNextcloud(serverURL, user, appPassword, root string, insecureTLS bool) (*Backend, error) {
	u := strings.TrimRight(serverURL, "/") + "/remote.php/dav/files/" + url.PathEscape(user) + "/"
	for _, part := range strings.Split(strings.Trim(root, "/"), "/") {
		if part != "" {
			u += url.PathEscape(part) + "/"
		}
	}
	return New(Config{URL: u, Username: user, Password: appPassword, InsecureTLS: insecureTLS})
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

func (o *ops) request(ctx context.Context, method, p string, dir bool, body io.Reader, size int64, header map[string]string) (*http.Response, error) {
	if body == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.cfg.Timeout)
		_ = cancel // released when the response body is closed (below)
		req, err := http.NewRequestWithContext(ctx, method, o.url(p, dir), nil)
		if err != nil {
			cancel()
			return nil, err
		}
		resp, err := o.send(req, header)
		if err != nil {
			cancel()
			return nil, err
		}
		resp.Body = cancelOnClose{resp.Body, cancel}
		return resp, nil
	}
	req, err := http.NewRequestWithContext(ctx, method, o.url(p, dir), body)
	if err != nil {
		return nil, err
	}
	if size >= 0 {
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
	if o.cfg.Username != "" || o.cfg.Password != "" {
		req.SetBasicAuth(o.cfg.Username, o.cfg.Password)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return o.http.Do(req)
}

// check turns a status into the backend's errors, draining the body.
func check(resp *http.Response, ok ...int) error {
	for _, c := range ok {
		if resp.StatusCode == c {
			return nil
		}
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	resp.Body.Close()
	err := fmt.Errorf("webdav: %s %s: %s", resp.Request.Method, resp.Status, strings.TrimSpace(string(msg)))
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusConflict:
		// 409 is "a parent is missing" for PUT, MKCOL, MOVE and COPY.
		return fmt.Errorf("%w: %v", storage.ErrNotFound, err)
	case http.StatusPreconditionFailed:
		return fmt.Errorf("%w: %v", storage.ErrExists, err)
	}
	return err
}

func (o *ops) do(ctx context.Context, method, p string, dir bool, header map[string]string, ok ...int) error {
	resp, err := o.request(ctx, method, p, dir, nil, -1, header)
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

func (o *ops) propfind(ctx context.Context, p string, depth string) ([]storage.Info, error) {
	resp, err := o.request(ctx, "PROPFIND", p, false, strings.NewReader(propfindBody), int64(len(propfindBody)),
		map[string]string{"Depth": depth, "Content-Type": "application/xml; charset=utf-8"})
	if err != nil {
		return nil, err
	}
	if err := check(resp, http.StatusMultiStatus); err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var ms multistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return nil, fmt.Errorf("webdav: PROPFIND answer: %w", err)
	}
	out := make([]storage.Info, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		h, err := url.Parse(r.Href)
		if err != nil {
			continue
		}
		in := storage.Info{Name: path.Base(strings.TrimSuffix(h.Path, "/"))}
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
	resp, err := o.request(ctx, http.MethodPut, p, false, r, size, nil)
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
