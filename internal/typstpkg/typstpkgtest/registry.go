// Package typstpkgtest is a stand-in Typst Universe for tests: an HTTP
// server with an index and package archives made in memory, counting
// what it is asked for, so the mirror and the compiles that use it are
// tested with no network.
package typstpkgtest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Entry is one archive entry: a file (Body), or a link or folder by Type.
type Entry struct {
	Name string
	Body string
	Type byte
	Link string
}

// Registry is the stand-in.
type Registry struct {
	URL      string
	mu       sync.Mutex
	archives map[string][]byte
	listed   []map[string]string
	// Asked counts requests by path.
	Asked map[string]int
}

// New starts a registry for the test's life.
func New(t testing.TB) *Registry {
	r := &Registry{archives: map[string][]byte{}, Asked: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.Asked[req.URL.Path]++
		if req.URL.Path == "/preview/index.json" {
			_ = json.NewEncoder(w).Encode(r.listed)
			return
		}
		data, ok := r.archives[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	r.URL = srv.URL
	return r
}

// Add lists name:version in the index and serves its archive.
func (r *Registry) Add(name, version string, entries ...Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listed = append(r.listed, map[string]string{"name": name, "version": version})
	r.archives["/preview/"+name+"-"+version+".tar.gz"] = Archive(entries...)
}

// Replace serves other bytes for a version already added (a registry
// that changed a published version).
func (r *Registry) Replace(name, version string, entries ...Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.archives["/preview/"+name+"-"+version+".tar.gz"] = Archive(entries...)
}

// Archive is a .tar.gz of the entries.
func Archive(entries ...Entry) []byte {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Name: e.Name, Mode: 0o644, Typeflag: e.Type, Linkname: e.Link}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
			h.Size = int64(len(e.Body))
		}
		if h.Typeflag == tar.TypeDir {
			h.Mode = 0o755
		}
		_ = tw.WriteHeader(h)
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte(e.Body))
		}
	}
	_ = tw.Close()
	_ = zw.Close()
	return b.Bytes()
}

// Manifest is a package's typst.toml.
func Manifest(name, version, entry string) Entry {
	return Entry{Name: "typst.toml", Body: strings.Join([]string{"[package]", `name = "` + name + `"`, `version = "` + version + `"`,
		`entrypoint = "` + entry + `"`, `authors = ["Test"]`, `license = "MIT"`, `description = "A test package."`}, "\n") + "\n"}
}
