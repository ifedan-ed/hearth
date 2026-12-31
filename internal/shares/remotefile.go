package shares

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hearth/internal/storage"
)

// remoteFile is a federated share of one file: the other server's WebDAV
// root is the file itself, which a storage backend's root never is (it is
// a folder: internal/storage/treefs). This backend is that one file, at
// "": stat it, read it (with ranges), write it back when the share allows.
type remoteFile struct {
	url    string // the WebDAV root, which is the file
	auth   string // the Authorization header, with the shared secret
	client *http.Client
}

// probeRoot reads the type of a WebDAV root: true when it is a file.
func probeRoot(ctx context.Context, client *http.Client, url, auth string) (storage.Info, bool, error) {
	f := &remoteFile{url: url, auth: auth, client: client}
	info, collection, err := f.propfind(ctx)
	return info, !collection, err
}

// errNotGiven: the server is there and does not give the share.
var errNotGiven = errors.New("remote share: not given")

func (f *remoteFile) request(ctx context.Context, method string, body io.Reader, size int64, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, f.url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", f.auth)
	if size >= 0 && body != nil {
		req.ContentLength = size
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	client := f.client
	if method != "PROPFIND" {
		// The client's time limit covers the body too: a large file, or a
		// slow line, takes longer. The caller's context ends it.
		c := *client
		c.Timeout = 0
		client = &c
	}
	return client.Do(req)
}

type davProps struct {
	Responses []struct {
		Prop struct {
			Length       string `xml:"getcontentlength"`
			Modified     string `xml:"getlastmodified"`
			ETag         string `xml:"getetag"`
			ResourceType struct {
				Collection *struct{} `xml:"collection"`
			} `xml:"resourcetype"`
		} `xml:"propstat>prop"`
	} `xml:"response"`
}

func (f *remoteFile) propfind(ctx context.Context) (storage.Info, bool, error) {
	resp, err := f.request(ctx, "PROPFIND", strings.NewReader(`<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop>`+
		`<d:getcontentlength/><d:getlastmodified/><d:getetag/><d:resourcetype/></d:prop></d:propfind>`), -1,
		map[string]string{"Depth": "0", "Content-Type": "application/xml"})
	if err != nil {
		return storage.Info{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return storage.Info{}, false, storage.ErrNotFound
	}
	switch resp.StatusCode {
	case http.StatusMultiStatus:
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, http.StatusTooManyRequests:
		return storage.Info{}, false, fmt.Errorf("remote share: PROPFIND %d", resp.StatusCode)
	default:
		return storage.Info{}, false, fmt.Errorf("%w: PROPFIND %d", errNotGiven, resp.StatusCode)
	}
	var ms davProps
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ms); err != nil || len(ms.Responses) == 0 {
		return storage.Info{}, false, fmt.Errorf("remote share: unreadable PROPFIND answer")
	}
	p := ms.Responses[0].Prop
	size, _ := strconv.ParseInt(p.Length, 10, 64)
	mt, _ := time.Parse(http.TimeFormat, p.Modified)
	return storage.Info{Size: size, ModTime: mt, ETag: strings.Trim(p.ETag, `"`)}, p.ResourceType.Collection != nil, nil
}

func onlyRoot(op, p string) error {
	if c, err := storage.CleanPath(p); err != nil || c != "" {
		return storage.Wrap(op, p, storage.ErrNotFound)
	}
	return nil
}

func (f *remoteFile) Stat(ctx context.Context, p string) (storage.Info, error) {
	if err := onlyRoot("stat", p); err != nil {
		return storage.Info{}, err
	}
	info, _, err := f.propfind(ctx)
	return info, err
}

func (f *remoteFile) List(ctx context.Context, dir string) ([]storage.Info, error) {
	return nil, storage.Wrap("list", dir, storage.ErrNotDir)
}

func (f *remoteFile) Read(ctx context.Context, p string, offset, length int64) (io.ReadCloser, error) {
	if err := onlyRoot("read", p); err != nil {
		return nil, err
	}
	hdr := map[string]string{}
	if offset > 0 || length >= 0 {
		end := ""
		if length >= 0 {
			end = strconv.FormatInt(offset+length-1, 10)
		}
		hdr["Range"] = "bytes=" + strconv.FormatInt(offset, 10) + "-" + end
	}
	resp, err := f.request(ctx, http.MethodGet, nil, -1, hdr)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		return resp.Body, nil
	case http.StatusOK:
		// The server gave the whole file, whatever part was asked for.
		if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
			resp.Body.Close()
			if err == io.EOF {
				return io.NopCloser(strings.NewReader("")), nil
			}
			return nil, err
		}
		if length < 0 {
			return resp.Body, nil
		}
		return struct {
			io.Reader
			io.Closer
		}{io.LimitReader(resp.Body, length), resp.Body}, nil
	case http.StatusRequestedRangeNotSatisfiable:
		resp.Body.Close()
		return io.NopCloser(strings.NewReader("")), nil
	}
	resp.Body.Close()
	return nil, fmt.Errorf("remote share: GET %d", resp.StatusCode)
}

func (f *remoteFile) Write(ctx context.Context, p string, r io.Reader, size int64) (storage.Info, error) {
	if err := onlyRoot("write", p); err != nil {
		return storage.Info{}, err
	}
	resp, err := f.request(ctx, http.MethodPut, r, size, nil)
	if err != nil {
		return storage.Info{}, err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		// They may only view it, as for a folder's files (storage/webdav).
		return storage.Info{}, storage.Wrap("write", p, storage.ErrReadOnly)
	}
	if resp.StatusCode >= 300 {
		return storage.Info{}, fmt.Errorf("remote share: PUT %d", resp.StatusCode)
	}
	return f.Stat(ctx, "")
}

// The rest has nothing to act on: a single file holds no folders.
func (f *remoteFile) MakeDir(ctx context.Context, p string) error {
	return storage.Wrap("mkdir", p, storage.ErrNotDir)
}
func (f *remoteFile) Remove(ctx context.Context, p string) error {
	return storage.Wrap("remove", p, storage.ErrInvalidPath)
}
func (f *remoteFile) Rename(ctx context.Context, from, to string) error {
	return storage.Wrap("rename", from, storage.ErrInvalidPath)
}
func (f *remoteFile) Copy(ctx context.Context, from, to string) error {
	return storage.Wrap("copy", from, storage.ErrInvalidPath)
}
func (f *remoteFile) Capabilities() storage.Caps { return storage.Caps{RangeReads: true} }
