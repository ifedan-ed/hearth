package dropbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/storage"
	"hearth/internal/storage/fakecloud"
	"hearth/internal/storage/oauthtoken"
	"hearth/internal/storage/storagetest"
)

// fakeDropbox serves the part of Dropbox API v2 the backend calls, with
// the request and answer shapes and error summaries of Dropbox's
// documentation (developers.dropbox.com/documentation/http/documentation),
// over an in-memory tree. Not the real service.
type fakeDropbox struct {
	tree     *fakecloud.Tree
	oauth    *fakecloud.OAuth
	mu       sync.Mutex
	sessions map[string][]byte
	n        int
	// pageSize is small, so listings need list_folder/continue.
	pageSize int
	cursors  map[string][]metadata
}

func newFake() (*fakeDropbox, *httptest.Server) {
	f := &fakeDropbox{tree: fakecloud.New(true), oauth: fakecloud.NewOAuth("refresh-0"), sessions: map[string][]byte{},
		pageSize: 3, cursors: map[string][]metadata{}}
	return f, httptest.NewServer(f)
}

func (f *fakeDropbox) fail(w http.ResponseWriter, status int, summary string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error_summary":%q,"error":{}}`, summary)
}

func (f *fakeDropbox) meta(n *fakecloud.Node) metadata {
	if n.IsDir {
		return metadata{Tag: "folder", Name: n.Name}
	}
	return metadata{Tag: "file", Name: n.Name, Size: int64(len(n.Data)), Modified: n.Modified.Format(time.RFC3339),
		Rev: "r" + strconv.Itoa(n.Rev) + n.ID}
}

func (f *fakeDropbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/oauth2/token" {
		f.oauth.ServeHTTP(w, r)
		return
	}
	if !f.oauth.Authorized(r) {
		f.fail(w, 401, "invalid_access_token/")
		return
	}
	var arg map[string]any
	if a := r.Header.Get("Dropbox-API-Arg"); a != "" {
		json.Unmarshal([]byte(a), &arg)
	} else if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		json.NewDecoder(r.Body).Decode(&arg)
	}
	str := func(k string) string { s, _ := arg[k].(string); return s }
	t := f.tree
	t.Lock()
	defer t.Unlock()
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	lookup := func(p string) *fakecloud.Node {
		if p == "" {
			return t.Get("root")
		}
		return t.Lookup(p)
	}
	parentOf := func(p string) (*fakecloud.Node, string) {
		i := strings.LastIndex(p, "/")
		return lookup(p[:i]), p[i+1:]
	}
	switch strings.TrimPrefix(r.URL.Path, "/2/") {
	case "files/get_metadata":
		p := str("path")
		if p == "" || p == "/" {
			f.fail(w, 400, "Error in call to API function: request body: path: 'path' did not match pattern")
			return
		}
		n := lookup(p)
		if n == nil {
			f.fail(w, 409, "path/not_found/..")
			return
		}
		reply(f.meta(n))
	case "files/list_folder":
		n := lookup(str("path"))
		if n == nil {
			f.fail(w, 409, "path/not_found/..")
			return
		}
		if !n.IsDir {
			f.fail(w, 409, "path/not_folder/..")
			return
		}
		var all []metadata
		for _, c := range t.Children(n.ID) {
			all = append(all, f.meta(c))
		}
		f.page(w, all)
	case "files/list_folder/continue":
		f.mu.Lock()
		rest, ok := f.cursors[str("cursor")]
		f.mu.Unlock()
		if !ok {
			f.fail(w, 409, "reset/")
			return
		}
		f.page(w, rest)
	case "files/create_folder_v2":
		p := str("path")
		if lookup(p) != nil {
			f.fail(w, 409, "path/conflict/folder/")
			return
		}
		parent, name := parentOf(p)
		if parent == nil {
			// Dropbox creates missing parents; the backend never relies on it.
			f.fail(w, 409, "path/not_found/")
			return
		}
		reply(map[string]any{"metadata": f.meta(t.Add(parent.ID, name, true, nil))})
	case "files/delete_v2":
		n := lookup(str("path"))
		if n == nil || n.ID == "root" {
			f.fail(w, 409, "path_lookup/not_found/")
			return
		}
		m := f.meta(n)
		t.Remove(n)
		reply(map[string]any{"metadata": m})
	case "files/move_v2", "files/copy_v2":
		src := lookup(str("from_path"))
		if src == nil {
			f.fail(w, 409, "from_lookup/not_found/")
			return
		}
		to := str("to_path")
		if lookup(to) != nil {
			f.fail(w, 409, "to/conflict/file/")
			return
		}
		parent, name := parentOf(to)
		if parent == nil {
			f.fail(w, 409, "to/not_found/")
			return
		}
		if t.Within(parent, src) {
			f.fail(w, 409, "cant_move_folder_into_itself/")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/2/files/move") {
			src.ParentID, src.Name = parent.ID, name
			reply(map[string]any{"metadata": f.meta(src)})
			return
		}
		reply(map[string]any{"metadata": f.meta(t.Copy(src, parent.ID, name))})
	case "files/download":
		n := lookup(str("path"))
		if n == nil || n.IsDir {
			f.fail(w, 409, "path/not_found/")
			return
		}
		data := n.Data
		if rg := r.Header.Get("Range"); rg != "" {
			off, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
			if off > len(data) {
				off = len(data)
			}
			data = data[off:]
			w.WriteHeader(http.StatusPartialContent)
		}
		w.Write(data)
	case "files/upload":
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return // the upload broke off: nothing is stored
		}
		f.commit(w, str("path"), body)
	case "files/upload_session/start":
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.n++
		id := "s" + strconv.Itoa(f.n)
		f.sessions[id] = body
		f.mu.Unlock()
		reply(map[string]any{"session_id": id})
	case "files/upload_session/append_v2", "files/upload_session/finish":
		cur, _ := arg["cursor"].(map[string]any)
		id, _ := cur["session_id"].(string)
		off, _ := cur["offset"].(float64)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		f.mu.Lock()
		data, ok := f.sessions[id]
		if ok && int(off) == len(data) {
			data = append(data, body...)
			f.sessions[id] = data
		}
		f.mu.Unlock()
		if !ok || int(off) != len(data)-len(body) {
			f.fail(w, 409, "lookup_failed/incorrect_offset/")
			return
		}
		if strings.HasSuffix(r.URL.Path, "finish") {
			commit, _ := arg["commit"].(map[string]any)
			p, _ := commit["path"].(string)
			f.commit(w, p, data)
			return
		}
		w.Write([]byte("null"))
	default:
		f.fail(w, 400, "unknown endpoint "+r.URL.Path)
	}
}

func (f *fakeDropbox) commit(w http.ResponseWriter, p string, body []byte) {
	t := f.tree
	i := strings.LastIndex(p, "/")
	parent := t.Lookup(p[:i])
	if parent == nil {
		f.fail(w, 409, "path/not_found/")
		return
	}
	if n := t.Child(parent.ID, p[i+1:]); n != nil && n.IsDir {
		f.fail(w, 409, "path/conflict/folder/")
		return
	}
	n := t.Put(parent.ID, p[i+1:], body)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(f.meta(n))
}

func (f *fakeDropbox) page(w http.ResponseWriter, all []metadata) {
	n := min(f.pageSize, len(all))
	resp := map[string]any{"entries": all[:n], "has_more": n < len(all), "cursor": ""}
	if n < len(all) {
		f.mu.Lock()
		f.n++
		c := "c" + strconv.Itoa(f.n)
		f.cursors[c] = all[n:]
		f.mu.Unlock()
		resp["cursor"] = c
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func endpoints(u string) Endpoints {
	return Endpoints{API: u, Content: u, AuthURL: u + "/oauth2/authorize", TokenURL: u + "/oauth2/token"}
}

func TestContractAgainstFake(t *testing.T) {
	f, srv := newFake()
	defer srv.Close()
	n := 0
	storagetest.Run(t, func(t *testing.T) storage.Backend {
		n++
		root := fmt.Sprintf("t%d", n)
		f.tree.Lock()
		f.tree.Add("root", root, true, nil)
		f.tree.Unlock()
		b, err := New(context.Background(), Config{Root: root, Endpoints: endpoints(srv.URL),
			OAuth: oauthConfig(f)})
		if err != nil {
			t.Fatal(err)
		}
		return b
	})
}

// oauthConfig hands the fake's current refresh token and keeps the new
// one, as Hearth's mount store does.
func oauthConfig(f *fakeDropbox) (cfg oauthtoken.Config) {
	cfg.ClientID, cfg.ClientSecret, cfg.RefreshToken = "id", "secret", f.oauth.Refresh()
	return cfg
}

func TestRefreshTokenRotationIsSaved(t *testing.T) {
	f, srv := newFake()
	defer srv.Close()
	var saved []string
	cfg := oauthConfig(f)
	cfg.Save = func(rt string) error { saved = append(saved, rt); return nil }
	b, err := New(context.Background(), Config{Endpoints: endpoints(srv.URL), OAuth: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0] != f.oauth.Refresh() {
		t.Fatalf("saved %v, the server now wants %q", saved, f.oauth.Refresh())
	}
	// The old refresh token no longer works; the saved one does.
	cfg.RefreshToken, cfg.Save = saved[0], nil
	b2, _ := New(context.Background(), Config{Endpoints: endpoints(srv.URL), OAuth: cfg})
	if _, err := b2.Stat(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
}

func TestLargeUploadUsesASession(t *testing.T) {
	f, srv := newFake()
	defer srv.Close()
	b, _ := New(context.Background(), Config{Endpoints: endpoints(srv.URL), OAuth: oauthConfig(f)})
	data := strings.Repeat("x", chunk*2+5)
	if _, err := b.Write(context.Background(), "big", strings.NewReader(data), -1); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	sessions := len(f.sessions)
	f.mu.Unlock()
	if sessions != 1 {
		t.Fatalf("%d upload sessions", sessions)
	}
	in, err := b.Stat(context.Background(), "big")
	if err != nil || in.Size != int64(len(data)) {
		t.Fatalf("%+v %v", in, err)
	}
}

// TestShortUploadKeepsTheOldFile: a large upload whose body ends before
// its size leaves the file that was there.
func TestShortUploadKeepsTheOldFile(t *testing.T) {
	f, srv := newFake()
	defer srv.Close()
	ctx := context.Background()
	b, _ := New(ctx, Config{Endpoints: endpoints(srv.URL), OAuth: oauthConfig(f)})
	if _, err := b.Write(ctx, "big", strings.NewReader("the old one"), 11); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, "big", strings.NewReader("short"), singleMax+1); err == nil {
		t.Error("a short body was taken as the whole file")
	}
	if in, err := b.Stat(ctx, "big"); err != nil || in.Size != 11 {
		t.Errorf("the old file: %+v %v", in, err)
	}
}

func TestNotConnected(t *testing.T) {
	if _, err := New(context.Background(), Config{}); err == nil {
		t.Fatal("a mount without a refresh token was made")
	}
}

func TestHeaderEscaping(t *testing.T) {
	if got := asciiJSON([]byte("{\"path\":\"/日本 🔥\"}")); got != "{\"path\":\"/\\u65e5\\u672c \\ud83d\\udd25\"}" {
		t.Fatal(got)
	}
}
