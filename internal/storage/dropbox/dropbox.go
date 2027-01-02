// Package dropbox is the storage backend on a Dropbox account (API v2),
// signed in through OAuth with a stored refresh token (oauthtoken).
//
// Dropbox is path based, so paths map one to one ("a/b" is "/a/b" under
// the mount's root). Uploads appear only when complete (Atomic): files up
// to 150 MB go in one request, larger or unknown sizes through an upload
// session. Names are case-insensitive on Dropbox: "A.txt" and "a.txt" are
// one file there. Folders have no modification time.
//
// Tested only against a fake Dropbox API (fakecloud, shapes from Dropbox's
// documentation); there is no live test against the real service.
package dropbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"hearth/internal/storage"
	"hearth/internal/storage/oauthtoken"
	"hearth/internal/storage/treefs"
)

// Endpoints are Dropbox's servers (tests point them at a fake).
type Endpoints struct {
	API      string // https://api.dropboxapi.com
	Content  string // https://content.dropboxapi.com
	AuthURL  string
	TokenURL string
}

// Production are the real Dropbox endpoints.
var Production = Endpoints{
	API: "https://api.dropboxapi.com", Content: "https://content.dropboxapi.com",
	AuthURL: "https://www.dropbox.com/oauth2/authorize", TokenURL: "https://api.dropboxapi.com/oauth2/token",
}

// Config is one Dropbox mount.
type Config struct {
	OAuth oauthtoken.Config // ClientID, ClientSecret, RefreshToken, Save; endpoints are filled in
	// Root is the folder in the account the mount shows ("" for all).
	Root      string
	Endpoints Endpoints // Production when zero
}

// singleMax is the largest upload Dropbox takes in one request; chunk is
// each upload session part.
const (
	singleMax = 150 << 20
	chunk     = 8 << 20
)

// New returns the backend. ctx bounds token refreshes.
func New(ctx context.Context, cfg Config) (*treefs.Backend, error) {
	if cfg.Endpoints.API == "" {
		cfg.Endpoints = Production
	}
	cfg.OAuth.AuthURL, cfg.OAuth.TokenURL = cfg.Endpoints.AuthURL, cfg.Endpoints.TokenURL
	ts, err := oauthtoken.Source(ctx, cfg.OAuth)
	if err != nil {
		return nil, err
	}
	o := &ops{ep: cfg.Endpoints, root: strings.Trim(cfg.Root, "/"), http: oauth2.NewClient(context.WithoutCancel(ctx), ts)}
	return treefs.New(o, storage.Caps{NativeRename: true, RangeReads: true}), nil
}

type ops struct {
	ep   Endpoints
	root string
	http *http.Client
}

func (o *ops) AtomicCreate() {}

// dbx is p's Dropbox path: "" for the account's root, else "/root/p".
func (o *ops) dbx(p string) string {
	full := path.Join(o.root, p)
	if full == "" || full == "." {
		return ""
	}
	return "/" + full
}

// apiError is Dropbox's error answer; the summary carries the reason
// ("path/not_found/..", "to/conflict/..").
type apiError struct {
	Summary string `json:"error_summary"`
	status  int
}

func (e *apiError) Error() string { return fmt.Sprintf("dropbox: %d %s", e.status, e.Summary) }

func mapErr(err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		switch {
		case strings.Contains(ae.Summary, "not_found"):
			return fmt.Errorf("%w: %v", storage.ErrNotFound, err)
		case strings.Contains(ae.Summary, "conflict"):
			return fmt.Errorf("%w: %v", storage.ErrExists, err)
		}
	}
	return err
}

func (o *ops) send(req *http.Request) (*http.Response, error) {
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		ae := &apiError{status: resp.StatusCode}
		if json.Unmarshal(body, ae) != nil || ae.Summary == "" {
			ae.Summary = strings.TrimSpace(string(body))
		}
		return nil, mapErr(ae)
	}
	return resp, nil
}

// rpc calls an RPC endpoint with a JSON argument and decodes the answer
// into out (nil to ignore it).
func (o *ops) rpc(ctx context.Context, endpoint string, arg, out any) error {
	body, _ := json.Marshal(arg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.ep.API+"/2/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.send(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// content calls a content endpoint: the argument in the Dropbox-API-Arg
// header, the bytes in the body.
func (o *ops) content(ctx context.Context, endpoint string, arg any, body io.Reader, size int64, header map[string]string) (*http.Response, error) {
	a, _ := json.Marshal(arg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.ep.Content+"/2/"+endpoint, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 && body != nil {
		req.ContentLength = size
	}
	// Non-ASCII in the header is escaped as JSON \u sequences, as Dropbox
	// asks.
	req.Header.Set("Dropbox-API-Arg", asciiJSON(a))
	req.Header.Set("Content-Type", "application/octet-stream")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return o.send(req)
}

func asciiJSON(b []byte) string {
	var s strings.Builder
	for _, r := range string(b) {
		if r < 0x7f {
			s.WriteRune(r)
			continue
		}
		for _, u := range utf16(r) {
			fmt.Fprintf(&s, `\u%04x`, u)
		}
	}
	return s.String()
}

func utf16(r rune) []uint16 {
	if r < 0x10000 {
		return []uint16{uint16(r)}
	}
	r -= 0x10000
	return []uint16{uint16(0xD800 + (r >> 10)), uint16(0xDC00 + (r & 0x3FF))}
}

type metadata struct {
	Tag      string `json:".tag"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"server_modified"`
	Rev      string `json:"rev"`
}

func (m metadata) info() storage.Info {
	in := storage.Info{Name: m.Name, IsDir: m.Tag == "folder", Size: m.Size, ETag: m.Rev}
	if t, err := time.Parse(time.RFC3339, m.Modified); err == nil {
		in.ModTime = t
	}
	return in
}

func (o *ops) Stat(ctx context.Context, p string) (storage.Info, error) {
	if o.dbx(p) == "" {
		return storage.Info{IsDir: true}, nil // the account root has no metadata
	}
	var m metadata
	if err := o.rpc(ctx, "files/get_metadata", map[string]any{"path": o.dbx(p)}, &m); err != nil {
		return storage.Info{}, err
	}
	return m.info(), nil
}

func (o *ops) List(ctx context.Context, dir string) ([]storage.Info, error) {
	var page struct {
		Entries []metadata `json:"entries"`
		Cursor  string     `json:"cursor"`
		HasMore bool       `json:"has_more"`
	}
	if err := o.rpc(ctx, "files/list_folder", map[string]any{"path": o.dbx(dir), "limit": 2000}, &page); err != nil {
		return nil, err
	}
	var out []storage.Info
	for {
		for _, m := range page.Entries {
			if m.Tag == "file" || m.Tag == "folder" {
				out = append(out, m.info())
			}
		}
		if !page.HasMore {
			return out, nil
		}
		cursor := page.Cursor
		page.Entries = nil
		if err := o.rpc(ctx, "files/list_folder/continue", map[string]any{"cursor": cursor}, &page); err != nil {
			return nil, err
		}
	}
}

func (o *ops) Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error) {
	h := map[string]string{}
	if offset > 0 {
		h["Range"] = "bytes=" + strconv.FormatInt(offset, 10) + "-"
	}
	resp, err := o.content(ctx, "files/download", map[string]any{"path": o.dbx(p)}, nil, -1, h)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Create uploads in one request when the size is known and small, else
// through an upload session; either way the file appears when complete.
func (o *ops) Create(ctx context.Context, p string, r io.Reader, size int64) error {
	commit := map[string]any{"path": o.dbx(p), "mode": "overwrite", "autorename": false, "mute": true}
	if size >= 0 && size <= singleMax {
		resp, err := o.content(ctx, "files/upload", commit, r, size, nil)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
	// An upload session: started empty, then one part per chunk, the last
	// one committing the file.
	resp, err := o.content(ctx, "files/upload_session/start", map[string]any{"close": false}, bytes.NewReader(nil), 0, nil)
	if err != nil {
		return err
	}
	var s struct {
		ID string `json:"session_id"`
	}
	err = json.NewDecoder(resp.Body).Decode(&s)
	resp.Body.Close()
	if err != nil {
		return err
	}
	buf := make([]byte, chunk)
	var offset int64
	for {
		n, rerr := io.ReadFull(r, buf)
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return rerr // the session is never finished: no file appears
		}
		cursor := map[string]any{"session_id": s.ID, "offset": offset}
		endpoint, arg := "files/upload_session/append_v2", map[string]any{"cursor": cursor, "close": false}
		last := rerr != nil
		if last && size >= 0 && offset+int64(n) != size {
			return io.ErrUnexpectedEOF // as above: a part is not the file
		}
		if last {
			endpoint, arg = "files/upload_session/finish", map[string]any{"cursor": cursor, "commit": commit}
		}
		resp, err := o.content(ctx, endpoint, arg, bytes.NewReader(buf[:n]), int64(n), nil)
		if err != nil {
			return err
		}
		resp.Body.Close()
		offset += int64(n)
		if last {
			return nil
		}
	}
}

func (o *ops) Mkdir(ctx context.Context, p string) error {
	return o.rpc(ctx, "files/create_folder_v2", map[string]any{"path": o.dbx(p), "autorename": false}, nil)
}

func (o *ops) RemoveFile(ctx context.Context, p string) error {
	return o.rpc(ctx, "files/delete_v2", map[string]any{"path": o.dbx(p)}, nil)
}

func (o *ops) RemoveDir(ctx context.Context, p string) error { return o.RemoveFile(ctx, p) }

// RemoveAll: delete_v2 takes a whole folder.
func (o *ops) RemoveAll(ctx context.Context, p string) error { return o.RemoveFile(ctx, p) }

// Rename: Dropbox's move never replaces; for a write's last step the old
// file is deleted first (only on non-Atomic backends, so never here).
func (o *ops) Rename(ctx context.Context, from, to string, replace bool) error {
	if replace {
		if err := o.RemoveFile(ctx, to); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}
	return o.rpc(ctx, "files/move_v2", map[string]any{"from_path": o.dbx(from), "to_path": o.dbx(to), "autorename": false}, nil)
}

// CopyNative copies on Dropbox's side.
func (o *ops) CopyNative(ctx context.Context, from, to string) error {
	return o.rpc(ctx, "files/copy_v2", map[string]any{"from_path": o.dbx(from), "to_path": o.dbx(to), "autorename": false}, nil)
}
