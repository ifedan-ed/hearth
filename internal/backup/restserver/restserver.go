// Package restserver lets restic write to any Hearth storage backend
// (internal/storage: SFTP now) by speaking restic's REST protocol on the
// loopback address for the length of one run.
//
// Why: restic's own SFTP backend runs the ssh program, which Hearth's image
// does not have (distroless, by design). Hearth already has a tested SFTP
// client with host-key checking (internal/storage/sftp), so restic talks
// REST to this bridge and the bridge writes through that client.
//
// The files are laid out exactly as restic's local and SFTP backends lay
// them out (config, keys/, locks/, snapshots/, index/, data/<2 hex>/),
// so a repository made through the bridge opens with plain restic over
// SFTP too: restoring never needs Hearth.
//
// The bridge listens on 127.0.0.1 on a port the kernel picks, behind a
// random user and password that only the restic process it starts is
// given.
package restserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hearth/internal/storage"
)

// Server is one running bridge.
type Server struct {
	// URL is the repository address to give restic ("rest:http://...").
	URL string
	srv *http.Server
	ln  net.Listener
}

// types are restic's file kinds; config is a single file.
var types = map[string]bool{"data": true, "keys": true, "locks": true, "snapshots": true, "index": true}

// names are restic's file names: SHA-256 in hex.
var names = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Start serves b until Close.
func Start(b storage.Backend) (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	user, pass := token(), token()
	h := &handler{b: b, user: user, pass: pass}
	s := &Server{
		URL: fmt.Sprintf("rest:http://%s:%s@%s/", user, pass, ln.Addr().String()),
		srv: &http.Server{Handler: h, ReadHeaderTimeout: 30 * time.Second},
		ln:  ln,
	}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// Close stops the bridge.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}

func token() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type handler struct {
	b          storage.Backend
	user, pass string
}

// filePath is where restic's file of kind t and name n lives.
func filePath(t, n string) string {
	if t == "data" {
		return "data/" + n[:2] + "/" + n
	}
	return t + "/" + n
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(h.user)) != 1 || subtle.ConstantTimeCompare([]byte(p), []byte(h.pass)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	ctx := r.Context()
	switch {
	case len(parts) == 1 && parts[0] == "" && r.Method == http.MethodPost && r.URL.Query().Get("create") == "true":
		h.create(ctx, w)
	case len(parts) == 1 && parts[0] == "config":
		h.file(ctx, w, r, "config")
	case len(parts) == 1 && types[parts[0]] && r.Method == http.MethodGet:
		h.list(ctx, w, r, parts[0])
	case len(parts) == 2 && types[parts[0]] && names.MatchString(parts[1]):
		h.file(ctx, w, r, filePath(parts[0], parts[1]))
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

// create makes the repository's folders, as restic's own backends do.
func (h *handler) create(ctx context.Context, w http.ResponseWriter) {
	dirs := []string{"keys", "locks", "snapshots", "index", "data"}
	for i := range 256 {
		dirs = append(dirs, fmt.Sprintf("data/%02x", i))
	}
	for _, d := range dirs {
		if err := h.b.MakeDir(ctx, d); err != nil {
			h.fail(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

// list answers GET /<type>/ in the protocol's second version (names and
// sizes) or its first (names only), as restic asks.
func (h *handler) list(ctx context.Context, w http.ResponseWriter, r *http.Request, t string) {
	type entry struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	var out []entry
	add := func(dir string) error {
		infos, err := h.b.List(ctx, dir)
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, i := range infos {
			if !i.IsDir && names.MatchString(i.Name) {
				out = append(out, entry{Name: i.Name, Size: i.Size})
			}
		}
		return nil
	}
	if t == "data" {
		subs, err := h.b.List(ctx, "data")
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			h.fail(w, err)
			return
		}
		for _, s := range subs {
			if s.IsDir {
				if err := add(path.Join("data", s.Name)); err != nil {
					h.fail(w, err)
					return
				}
			}
		}
	} else if err := add(t); err != nil {
		h.fail(w, err)
		return
	}
	if out == nil {
		out = []entry{}
	}
	if strings.Contains(r.Header.Get("Accept"), "application/vnd.x.restic.rest.v2") {
		w.Header().Set("Content-Type", "application/vnd.x.restic.rest.v2")
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	plain := make([]string, len(out))
	for i, e := range out {
		plain[i] = e.Name
	}
	w.Header().Set("Content-Type", "application/vnd.x.restic.rest.v1")
	_ = json.NewEncoder(w).Encode(plain)
}

// file serves HEAD, GET (with a range), POST and DELETE of one file.
func (h *handler) file(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) {
	switch r.Method {
	case http.MethodHead:
		info, err := h.b.Stat(ctx, p)
		if err != nil {
			h.fail(w, err)
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		off, length, err := rangeOf(r.Header.Get("Range"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusRequestedRangeNotSatisfiable)
			return
		}
		// restic checks the answer's length against what it asked for, so
		// it is said up front (otherwise a large answer goes out chunked,
		// with no length).
		info, err := h.b.Stat(ctx, p)
		if err != nil {
			h.fail(w, err)
			return
		}
		n := info.Size - off
		if length >= 0 && length < n {
			n = length
		}
		if off > info.Size || n < 0 {
			http.Error(w, "range past the end", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		rc, err := h.b.Read(ctx, p, off, n)
		if err != nil {
			h.fail(w, err)
			return
		}
		defer rc.Close()
		w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, info.Size))
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = io.Copy(w, rc)
	case http.MethodPost:
		// The parent folder exists for every kind (create made them); a
		// repository made by plain restic has them too.
		if _, err := h.b.Write(ctx, p, r.Body, r.ContentLength); err != nil {
			h.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		if err := h.b.Remove(ctx, p); err != nil && !errors.Is(err, storage.ErrNotFound) {
			h.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// rangeOf reads "bytes=a-b" or "bytes=a-" (restic's only forms).
func rangeOf(h string) (int64, int64, error) {
	if h == "" {
		return 0, -1, nil
	}
	spec, ok := strings.CutPrefix(h, "bytes=")
	if !ok {
		return 0, 0, fmt.Errorf("range %q", h)
	}
	a, b, _ := strings.Cut(spec, "-")
	from, err := strconv.ParseInt(a, 10, 64)
	if err != nil || from < 0 {
		return 0, 0, fmt.Errorf("range %q", h)
	}
	if b == "" {
		return from, -1, nil
	}
	to, err := strconv.ParseInt(b, 10, 64)
	if err != nil || to < from {
		return 0, 0, fmt.Errorf("range %q", h)
	}
	return from, to - from + 1, nil
}

// fail maps a backend's error onto the status restic expects: 404 for a
// file that is not there (restic tells "no repository" by it).
func (h *handler) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, storage.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}
