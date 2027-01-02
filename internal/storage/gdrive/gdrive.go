// Package gdrive is the storage backend on a Google Drive (API v3), signed
// in through OAuth with a stored refresh token (oauthtoken).
//
// Drive has ids, not paths: a folder can hold two files with one name, and
// a file can sit in several folders. The backend resolves a path one
// folder at a time ("name = 'x' and 'parent' in parents") and keeps what it
// found in a cache, dropped for a subtree whenever Hearth moves or deletes
// in it. Where a folder holds two items of one name, the oldest wins.
// Google Docs, Sheets and Slides have no bytes to download and are left out
// of listings. Deleting moves to Drive's own trash (kept 30 days by
// Google), so a mistake can be undone there too.
//
// Uploads use resumable sessions in 8 MiB parts for every size: the file
// appears (or its new content replaces the old) only when the last part
// arrives (Atomic).
//
// Tested only against a fake Drive API (fakecloud, shapes from Google's
// documentation); there is no live test against the real service.
package gdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"hearth/internal/storage"
	"hearth/internal/storage/oauthtoken"
	"hearth/internal/storage/treefs"
)

// Endpoints are Google's servers (tests point them at a fake).
type Endpoints struct {
	API      string // https://www.googleapis.com/drive/v3
	Upload   string // https://www.googleapis.com/upload/drive/v3
	AuthURL  string
	TokenURL string
}

// Production are the real endpoints.
var Production = Endpoints{
	API: "https://www.googleapis.com/drive/v3", Upload: "https://www.googleapis.com/upload/drive/v3",
	AuthURL: "https://accounts.google.com/o/oauth2/auth", TokenURL: "https://oauth2.googleapis.com/token",
}

// Scopes Hearth asks for: the whole drive, as a mounted folder needs.
var Scopes = []string{"https://www.googleapis.com/auth/drive"}

// Config is one Drive mount.
type Config struct {
	OAuth oauthtoken.Config
	// Root is the folder under "My Drive" the mount shows ("" for all).
	Root      string
	Endpoints Endpoints // Production when zero
}

const (
	folderType = "application/vnd.google-apps.folder"
	// chunk is each upload part, a multiple of the 256 KiB Drive asks for.
	chunk  = 8 << 20
	fields = "id,name,mimeType,size,modifiedTime,md5Checksum,headRevisionId"
)

// New returns the backend.
func New(ctx context.Context, cfg Config) (*treefs.Backend, error) {
	if cfg.Endpoints.API == "" {
		cfg.Endpoints = Production
	}
	cfg.OAuth.AuthURL, cfg.OAuth.TokenURL = cfg.Endpoints.AuthURL, cfg.Endpoints.TokenURL
	if cfg.OAuth.Scopes == nil {
		cfg.OAuth.Scopes = Scopes
	}
	ts, err := oauthtoken.Source(ctx, cfg.OAuth)
	if err != nil {
		return nil, err
	}
	o := &ops{ep: cfg.Endpoints, root: strings.Trim(cfg.Root, "/"), http: oauth2.NewClient(context.WithoutCancel(ctx), ts),
		ids: map[string]string{}}
	return treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), nil
}

type ops struct {
	ep   Endpoints
	root string
	http *http.Client
	mu   sync.Mutex
	// ids caches path (from Drive's root, including the mount's root) to
	// file id.
	ids map[string]string
}

func (o *ops) AtomicCreate() {}

type file struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	MimeType string    `json:"mimeType"`
	Size     string    `json:"size"`
	Modified time.Time `json:"modifiedTime"`
	MD5      string    `json:"md5Checksum"`
	Revision string    `json:"headRevisionId"`
}

func (f file) isDir() bool { return f.MimeType == folderType }

// native: a Docs, Sheets or Slides document, which has no bytes.
func (f file) native() bool {
	return strings.HasPrefix(f.MimeType, "application/vnd.google-apps.") && !f.isDir()
}

func (f file) info() storage.Info {
	n, _ := strconv.ParseInt(f.Size, 10, 64)
	in := storage.Info{Name: f.Name, Size: n, ModTime: f.Modified, IsDir: f.isDir(), ETag: f.MD5}
	if in.ETag == "" && !in.IsDir {
		in.ETag = f.Revision
	}
	return in
}

type apiError struct {
	status int
	Err    struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (e *apiError) Error() string { return fmt.Sprintf("gdrive: %d %s", e.status, e.Err.Message) }

func check(resp *http.Response, ok ...int) error {
	for _, c := range ok {
		if resp.StatusCode == c {
			return nil
		}
	}
	if resp.StatusCode < 300 && len(ok) == 0 {
		return nil
	}
	defer resp.Body.Close()
	ae := &apiError{status: resp.StatusCode}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if json.Unmarshal(body, ae) != nil {
		ae.Err.Message = strings.TrimSpace(string(body))
	}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %v", storage.ErrNotFound, ae)
	}
	return ae
}

func (o *ops) call(ctx context.Context, method, u string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return err
	}
	if err := check(resp); err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// quote writes a string for a Drive query.
func quote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// children lists a folder's items (Docs left out), following pages.
// With name set, only items of that name (oldest first).
func (o *ops) children(ctx context.Context, parent, name string) ([]file, error) {
	all, err := o.everything(ctx, parent, name)
	return slices.DeleteFunc(all, file.native), err
}

// everything is children with the Docs.
func (o *ops) everything(ctx context.Context, parent, name string) ([]file, error) {
	q := quote(parent) + " in parents and trashed = false"
	if name != "" {
		q += " and name = " + quote(name)
	}
	var out []file
	token := ""
	for {
		v := url.Values{"q": {q}, "fields": {"nextPageToken,files(" + fields + ")"}, "pageSize": {"1000"},
			"orderBy": {"createdTime"}}
		if token != "" {
			v.Set("pageToken", token)
		}
		var page struct {
			Files []file `json:"files"`
			Next  string `json:"nextPageToken"`
		}
		if err := o.call(ctx, http.MethodGet, o.ep.API+"/files?"+v.Encode(), nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Files...)
		if page.Next == "" {
			return out, nil
		}
		token = page.Next
	}
}

func (o *ops) full(p string) string { return strings.Trim(o.root+"/"+p, "/") }

// lookup resolves p (inside the mount) to its file.
func (o *ops) lookup(ctx context.Context, p string) (file, error) { return o.find(ctx, o.full(p)) }

// find resolves a path from Drive's root, folder by folder, using the
// cache for the parents it already knows.
func (o *ops) find(ctx context.Context, full string) (file, error) {
	if full == "" {
		var f file
		err := o.call(ctx, http.MethodGet, o.ep.API+"/files/root?fields="+fields, nil, &f)
		return f, err
	}
	parentID := "root"
	if dir := storage.Parent(full); dir != "" {
		o.mu.Lock()
		id, ok := o.ids[dir]
		o.mu.Unlock()
		if !ok {
			pf, err := o.find(ctx, dir)
			if err != nil {
				return file{}, err
			}
			if !pf.isDir() {
				return file{}, storage.ErrNotFound
			}
			id = pf.ID
		}
		parentID = id
	}
	list, err := o.children(ctx, parentID, storage.Name(full))
	if err != nil {
		return file{}, err
	}
	if len(list) == 0 {
		o.forget(full)
		return file{}, storage.ErrNotFound
	}
	o.mu.Lock()
	o.ids[full] = list[0].ID
	o.mu.Unlock()
	return list[0], nil
}

// forget drops p and everything under it from the cache.
func (o *ops) forget(full string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for k := range o.ids {
		if k == full || strings.HasPrefix(k, full+"/") {
			delete(o.ids, k)
		}
	}
}

func (o *ops) id(ctx context.Context, p string) (string, error) {
	f, err := o.lookup(ctx, p)
	return f.ID, err
}

func (o *ops) Stat(ctx context.Context, p string) (storage.Info, error) {
	f, err := o.lookup(ctx, p)
	if err != nil {
		return storage.Info{}, err
	}
	return f.info(), nil
}

func (o *ops) List(ctx context.Context, dir string) ([]storage.Info, error) {
	id, err := o.id(ctx, dir)
	if err != nil {
		return nil, err
	}
	list, err := o.children(ctx, id, "")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]storage.Info, 0, len(list))
	for _, f := range list {
		if seen[f.Name] {
			continue // a duplicate name: the oldest one stands for it
		}
		seen[f.Name] = true
		out = append(out, f.info())
	}
	return out, nil
}

// Omits implements treefs.Omitter: a folder with a Docs document, or with
// two items of one name, holds more than List gives.
func (o *ops) Omits(ctx context.Context, dir string) (bool, error) {
	id, err := o.id(ctx, dir)
	if err != nil {
		return false, err
	}
	list, err := o.everything(ctx, id, "")
	if err != nil {
		return false, err
	}
	seen := map[string]bool{}
	for _, f := range list {
		if f.native() || seen[f.Name] {
			return true, nil
		}
		seen[f.Name] = true
	}
	return false, nil
}

func (o *ops) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	id, err := o.id(ctx, p)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.ep.API+"/files/"+url.PathEscape(id)+"?alt=media", nil)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, err
	}
	if err := check(resp, http.StatusOK, http.StatusPartialContent); err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Create uploads through a resumable session: a new file under its folder,
// or new content for the file already at p.
func (o *ops) Create(ctx context.Context, p string, r io.Reader, size int64) error {
	start := o.ep.Upload + "/files?uploadType=resumable&fields=" + fields
	method := http.MethodPost
	meta := map[string]any{}
	if old, err := o.lookup(ctx, p); err == nil {
		start = o.ep.Upload + "/files/" + url.PathEscape(old.ID) + "?uploadType=resumable&fields=" + fields
		method = http.MethodPatch
	} else if errors.Is(err, storage.ErrNotFound) {
		pid, err := o.id(ctx, storage.Parent(p))
		if err != nil {
			return err
		}
		meta = map[string]any{"name": storage.Name(p), "parents": []string{pid}}
	} else {
		return err
	}
	b, _ := json.Marshal(meta)
	req, err := http.NewRequestWithContext(ctx, method, start, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := o.http.Do(req)
	if err != nil {
		return err
	}
	if err := check(resp); err != nil {
		return err
	}
	resp.Body.Close()
	session := resp.Header.Get("Location")
	if session == "" {
		return errors.New("gdrive: upload session without a location")
	}
	buf := make([]byte, chunk)
	var off int64
	for {
		n, rerr := io.ReadFull(r, buf)
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return rerr // the session is never finished: nothing changes
		}
		last := rerr != nil
		if last && size >= 0 && off+int64(n) != size {
			// Fewer bytes than promised: never finish the session, so
			// nothing changes on Drive.
			return fmt.Errorf("gdrive: body ended after %d of %d bytes", off+int64(n), size)
		}
		total := "*"
		if last {
			total = strconv.FormatInt(off+int64(n), 10)
		}
		rng := "bytes */" + total
		if n > 0 {
			rng = fmt.Sprintf("bytes %d-%d/%s", off, off+int64(n)-1, total)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, bytes.NewReader(buf[:n]))
		if err != nil {
			return err
		}
		req.ContentLength = int64(n)
		req.Header.Set("Content-Range", rng)
		resp, err := o.http.Do(req)
		if err != nil {
			return err
		}
		if last {
			if err := check(resp, http.StatusOK, http.StatusCreated); err != nil {
				return err
			}
			var f file
			err := json.NewDecoder(resp.Body).Decode(&f)
			resp.Body.Close()
			if err == nil {
				o.mu.Lock()
				o.ids[o.full(p)] = f.ID
				o.mu.Unlock()
			}
			return err
		}
		if err := check(resp, http.StatusPermanentRedirect); err != nil { // 308: send the next part
			return err
		}
		resp.Body.Close()
		off += int64(n)
	}
}

func (o *ops) Mkdir(ctx context.Context, p string) error {
	pid, err := o.id(ctx, storage.Parent(p))
	if err != nil {
		return err
	}
	var f file
	err = o.call(ctx, http.MethodPost, o.ep.API+"/files?fields="+fields,
		map[string]any{"name": storage.Name(p), "mimeType": folderType, "parents": []string{pid}}, &f)
	if err == nil {
		o.mu.Lock()
		o.ids[o.full(p)] = f.ID
		o.mu.Unlock()
	}
	return err
}

// RemoveFile moves to Drive's trash.
func (o *ops) RemoveFile(ctx context.Context, p string) error {
	id, err := o.id(ctx, p)
	if err != nil {
		return err
	}
	o.forget(o.full(p))
	return o.call(ctx, http.MethodPatch, o.ep.API+"/files/"+url.PathEscape(id), map[string]any{"trashed": true}, nil)
}

func (o *ops) RemoveDir(ctx context.Context, p string) error { return o.RemoveFile(ctx, p) }

// RemoveAll: trashing a folder trashes what is in it.
func (o *ops) RemoveAll(ctx context.Context, p string) error { return o.RemoveFile(ctx, p) }

func (o *ops) Rename(ctx context.Context, from, to string, replace bool) error {
	if replace {
		if err := o.RemoveFile(ctx, to); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}
	src, err := o.lookup(ctx, from)
	if err != nil {
		return err
	}
	oldParent, err := o.id(ctx, storage.Parent(from))
	if err != nil {
		return err
	}
	newParent, err := o.id(ctx, storage.Parent(to))
	if err != nil {
		return err
	}
	v := url.Values{"fields": {"id"}}
	if oldParent != newParent {
		v.Set("addParents", newParent)
		v.Set("removeParents", oldParent)
	}
	o.forget(o.full(from))
	err = o.call(ctx, http.MethodPatch, o.ep.API+"/files/"+url.PathEscape(src.ID)+"?"+v.Encode(),
		map[string]any{"name": storage.Name(to)}, nil)
	if err == nil {
		o.mu.Lock()
		o.ids[o.full(to)] = src.ID
		o.mu.Unlock()
	}
	return err
}

// CopyNative copies files on Google's side; folders are made here and
// filled with native copies, as Drive copies only files.
func (o *ops) CopyNative(ctx context.Context, from, to string) error {
	src, err := o.lookup(ctx, from)
	if err != nil {
		return err
	}
	if !src.isDir() {
		pid, err := o.id(ctx, storage.Parent(to))
		if err != nil {
			return err
		}
		return o.call(ctx, http.MethodPost, o.ep.API+"/files/"+url.PathEscape(src.ID)+"/copy?fields=id",
			map[string]any{"name": storage.Name(to), "parents": []string{pid}}, nil)
	}
	if err := o.Mkdir(ctx, to); err != nil {
		return err
	}
	kids, err := o.List(ctx, from)
	if err != nil {
		return err
	}
	for _, k := range kids {
		if err := o.CopyNative(ctx, from+"/"+k.Name, to+"/"+k.Name); err != nil {
			return err
		}
	}
	return nil
}
