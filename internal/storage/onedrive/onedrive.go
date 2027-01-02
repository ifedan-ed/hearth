// Package onedrive is the storage backend on a OneDrive (personal or
// business) through Microsoft Graph, signed in through OAuth with a
// stored refresh token (oauthtoken; Microsoft replaces the refresh token
// at every refresh, and the replacement is saved).
//
// Graph addresses items by path (/root:/a/b), so paths map one to one.
// OneDrive refuses : * ? " < > | in names; package names stores them the
// way macOS does. Uploads appear only when complete (Atomic): up to 4 MB in
// one request, larger through an upload session in 10 MiB parts (a
// multiple of the 320 KiB Graph asks for); a body of unknown size is
// spooled to a temporary file first, because a session needs the total.
// Copies run on Microsoft's side and are waited for.
//
// Tested only against a fake Graph API (fakecloud, shapes from Microsoft's
// documentation); there is no live test against the real service.
package onedrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"hearth/internal/storage"
	"hearth/internal/storage/names"
	"hearth/internal/storage/oauthtoken"
	"hearth/internal/storage/treefs"
)

// Endpoints are Microsoft's servers (tests point them at a fake).
type Endpoints struct {
	Graph    string // https://graph.microsoft.com/v1.0
	AuthURL  string
	TokenURL string
}

// Production are the real endpoints (the "common" tenant: work and
// personal accounts).
var Production = Endpoints{
	Graph:    "https://graph.microsoft.com/v1.0",
	AuthURL:  "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
	TokenURL: "https://login.microsoftonline.com/common/oauth2/v2.0/token",
}

// Scopes Hearth asks for: files, and offline access for a refresh token.
var Scopes = []string{"Files.ReadWrite.All", "offline_access"}

// Config is one OneDrive mount.
type Config struct {
	OAuth oauthtoken.Config
	// DriveID picks a drive; "" is the signed-in person's own.
	DriveID string
	// Root is the folder in the drive the mount shows ("" for all).
	Root      string
	Endpoints Endpoints // Production when zero
}

const (
	simpleMax = 4 << 20
	part      = 10 << 20
)

// answerWait is how long a pre-authorised address may take to begin its
// answer. The file itself takes the time it takes.
var answerWait = time.Minute

// New returns the backend.
func New(ctx context.Context, cfg Config) (*treefs.Backend, error) {
	if cfg.Endpoints.Graph == "" {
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
	drive := cfg.Endpoints.Graph + "/me/drive"
	if cfg.DriveID != "" {
		drive = cfg.Endpoints.Graph + "/drives/" + url.PathEscape(cfg.DriveID)
	}
	content := http.DefaultTransport.(*http.Transport).Clone()
	content.ResponseHeaderTimeout = answerWait
	o := &ops{drive: drive, driveID: cfg.DriveID, root: strings.Trim(cfg.Root, "/"),
		http: oauth2.NewClient(context.WithoutCancel(ctx), ts), plain: &http.Client{Transport: content}}
	return treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), nil
}

type ops struct {
	drive string
	// driveID is Config's: "" for the signed-in person's own drive.
	driveID string
	root    string
	http    *http.Client
	// plain carries requests to pre-authorised URLs (upload sessions,
	// download links, copy monitors), which must not get the bearer token.
	plain *http.Client
}

func (o *ops) AtomicCreate() {}

// item is p's item address: {drive}/root or {drive}/root:/a/b:
func (o *ops) item(p string) string {
	full := strings.Trim(o.root+"/"+p, "/")
	if full == "" {
		return o.drive + "/root"
	}
	segs := strings.Split(full, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(names.Encode(s))
	}
	return o.drive + "/root:/" + strings.Join(segs, "/") + ":"
}

// children is p's children collection address ({drive}/root/children or
// {drive}/root:/a/b:/children).
func (o *ops) children(p string) string { return o.item(p) + "/children" }

// parentRef is p's folder as a Graph parentReference: by its path in the
// person's own drive, and in a drive that was picked by the drive's id and
// the folder's, for a path names no drive.
func (o *ops) parentRef(ctx context.Context, p string) (map[string]any, error) {
	if o.driveID != "" {
		var d struct {
			ID string `json:"id"`
		}
		if err := o.json(ctx, http.MethodGet, o.item(storage.Parent(p)), nil, &d); err != nil {
			return nil, err
		}
		return map[string]any{"driveId": o.driveID, "id": d.ID}, nil
	}
	full := strings.Trim(o.root+"/"+storage.Parent(p), "/")
	if full == "" {
		return map[string]any{"path": "/drive/root:"}, nil
	}
	segs := strings.Split(full, "/")
	for i, s := range segs {
		segs[i] = names.Encode(s)
	}
	return map[string]any{"path": "/drive/root:/" + strings.Join(segs, "/")}, nil
}

type graphError struct {
	status int
	Err    struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (e *graphError) Error() string {
	return fmt.Sprintf("onedrive: %d %s: %s", e.status, e.Err.Code, e.Err.Message)
}

func check(resp *http.Response) error {
	if resp.StatusCode < 300 {
		return nil
	}
	defer resp.Body.Close()
	ge := &graphError{status: resp.StatusCode}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if json.Unmarshal(body, ge) != nil {
		ge.Err.Message = strings.TrimSpace(string(body))
	}
	switch {
	case resp.StatusCode == http.StatusNotFound || ge.Err.Code == "itemNotFound":
		return fmt.Errorf("%w: %v", storage.ErrNotFound, ge)
	case resp.StatusCode == http.StatusConflict || ge.Err.Code == "nameAlreadyExists":
		return fmt.Errorf("%w: %v", storage.ErrExists, ge)
	}
	return ge
}

func (o *ops) call(ctx context.Context, c *http.Client, method, u string, body any, out any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if err := check(resp); err != nil {
		return nil, err
	}
	if out != nil {
		defer resp.Body.Close()
		return resp, json.NewDecoder(resp.Body).Decode(out)
	}
	return resp, nil
}

func (o *ops) json(ctx context.Context, method, u string, body, out any) error {
	resp, err := o.call(ctx, o.http, method, u, body, out)
	if err == nil && out == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	return err
}

type driveItem struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"lastModifiedDateTime"`
	ETag     string    `json:"eTag"`
	CTag     string    `json:"cTag"`
	Folder   *struct{} `json:"folder"`
}

func (d driveItem) info() storage.Info {
	in := storage.Info{Name: names.Decode(d.Name), Size: d.Size, ModTime: d.Modified, IsDir: d.Folder != nil, ETag: d.CTag}
	if in.ETag == "" {
		in.ETag = d.ETag
	}
	return in
}

func (o *ops) Stat(ctx context.Context, p string) (storage.Info, error) {
	var d driveItem
	if err := o.json(ctx, http.MethodGet, o.item(p), nil, &d); err != nil {
		return storage.Info{}, err
	}
	return d.info(), nil
}

func (o *ops) List(ctx context.Context, dir string) ([]storage.Info, error) {
	u := o.children(dir) + "?$top=1000"
	var out []storage.Info
	for u != "" {
		var page struct {
			Value []driveItem `json:"value"`
			Next  string      `json:"@odata.nextLink"`
		}
		if err := o.json(ctx, http.MethodGet, u, nil, &page); err != nil {
			return nil, err
		}
		for _, d := range page.Value {
			out = append(out, d.info())
		}
		u = page.Next
	}
	return out, nil
}

// Open asks for the content, which Graph answers with a redirect to a
// pre-authorised download link; the range goes to that link.
func (o *ops) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.item(p)+"/content", nil)
	if err != nil {
		return nil, err
	}
	noRedirect := *o.http
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		if err := check(resp); err != nil {
			return nil, err
		}
		// Content served directly: skip to the offset.
		if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
			resp.Body.Close()
			return nil, err
		}
		return resp.Body, nil
	}
	resp.Body.Close()
	dl, err := http.NewRequestWithContext(ctx, http.MethodGet, resp.Header.Get("Location"), nil)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		dl.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	d, err := o.plain.Do(dl)
	if err != nil {
		return nil, err
	}
	if err := check(d); err != nil {
		return nil, err
	}
	return d.Body, nil
}

func (o *ops) Create(ctx context.Context, p string, r io.Reader, size int64) error {
	if size >= 0 && size <= simpleMax {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, o.item(p)+"/content", r)
		if err != nil {
			return err
		}
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
		resp, err := o.http.Do(req)
		if err != nil {
			return err
		}
		if err := check(resp); err != nil {
			return err
		}
		return resp.Body.Close()
	}
	if size < 0 {
		// A session needs the total size: spool to a temporary file.
		f, err := os.CreateTemp("", "hearth-onedrive-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		n, err := io.Copy(f, r)
		if err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		r, size = f, n
		if size <= simpleMax {
			return o.Create(ctx, p, r, size)
		}
	}
	var session struct {
		URL string `json:"uploadUrl"`
	}
	err := o.json(ctx, http.MethodPost, o.item(p)+"/createUploadSession",
		map[string]any{"item": map[string]any{"@microsoft.graph.conflictBehavior": "replace"}}, &session)
	if err != nil {
		return err
	}
	buf := make([]byte, part)
	var off int64
	for off < size {
		n, err := io.ReadFull(r, buf[:min(int64(part), size-off)])
		if err != nil {
			// Abandon the session: nothing appears.
			o.call(context.WithoutCancel(ctx), o.plain, http.MethodDelete, session.URL, nil, nil)
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, session.URL, bytes.NewReader(buf[:n]))
		if err != nil {
			return err
		}
		req.ContentLength = int64(n)
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+int64(n)-1, size))
		resp, err := o.plain.Do(req)
		if err != nil {
			return err
		}
		if err := check(resp); err != nil {
			return err
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		off += int64(n)
	}
	return nil
}

func (o *ops) Mkdir(ctx context.Context, p string) error {
	return o.json(ctx, http.MethodPost, o.children(storage.Parent(p)), map[string]any{
		"name": names.Encode(storage.Name(p)), "folder": map[string]any{}, "@microsoft.graph.conflictBehavior": "fail"}, nil)
}

func (o *ops) RemoveFile(ctx context.Context, p string) error {
	return o.json(ctx, http.MethodDelete, o.item(p), nil, nil)
}

func (o *ops) RemoveDir(ctx context.Context, p string) error { return o.RemoveFile(ctx, p) }

// RemoveAll: deleting a folder item deletes its contents.
func (o *ops) RemoveAll(ctx context.Context, p string) error { return o.RemoveFile(ctx, p) }

func (o *ops) Rename(ctx context.Context, from, to string, replace bool) error {
	parent, err := o.parentRef(ctx, to)
	if err != nil {
		return err
	}
	behaviour := "fail"
	if replace {
		behaviour = "replace"
	}
	return o.json(ctx, http.MethodPatch, o.item(from)+"?@microsoft.graph.conflictBehavior="+behaviour, map[string]any{
		"name": names.Encode(storage.Name(to)), "parentReference": parent}, nil)
}

// CopyNative starts a copy on Microsoft's side and waits for its monitor
// to say it is done (copies of big folders can take a while).
func (o *ops) CopyNative(ctx context.Context, from, to string) error {
	parent, err := o.parentRef(ctx, to)
	if err != nil {
		return err
	}
	resp, err := o.call(ctx, o.http, http.MethodPost, o.item(from)+"/copy?@microsoft.graph.conflictBehavior=fail", map[string]any{
		"name": names.Encode(storage.Name(to)), "parentReference": parent}, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	monitor := resp.Header.Get("Location")
	if monitor == "" {
		return errors.New("onedrive: copy accepted without a monitor link")
	}
	for wait := 100 * time.Millisecond; ; wait = min(wait*2, 5*time.Second) {
		var st struct {
			Status string `json:"status"`
		}
		if _, err := o.call(ctx, o.plain, http.MethodGet, monitor, nil, &st); err != nil {
			return err
		}
		switch st.Status {
		case "completed":
			return nil
		case "failed", "cancelled":
			return fmt.Errorf("onedrive: copy %s", st.Status)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
