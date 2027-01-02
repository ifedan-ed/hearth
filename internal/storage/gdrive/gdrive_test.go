package gdrive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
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

// fakeDrive serves the part of Google Drive API v3 the backend calls, in
// the shapes of Google's documentation (developers.google.com/drive/api):
// files.list with q and paging, alt=media with Range, resumable uploads
// (308 Resume Incomplete), trash, parents and copy, duplicate names
// allowed. Not the real service.
type fakeDrive struct {
	tree     *fakecloud.Tree
	oauth    *fakecloud.OAuth
	srv      *httptest.Server
	mu       sync.Mutex
	sessions map[string]*session
	n        int
	page     int
}

type session struct {
	update   string // file id, or "" for a new file
	parent   string
	name     string
	data     []byte
	finished bool
}

func newFake() *fakeDrive {
	f := &fakeDrive{tree: fakecloud.New(false), oauth: fakecloud.NewOAuth("refresh-0"), sessions: map[string]*session{}, page: 3}
	f.srv = httptest.NewServer(f)
	return f
}

func (f *fakeDrive) fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"code":%d,"message":%q}}`, status, msg)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (f *fakeDrive) file(n *fakecloud.Node) map[string]any {
	m := map[string]any{"id": n.ID, "name": n.Name, "modifiedTime": n.Modified.Format(time.RFC3339Nano)}
	if n.IsDir {
		m["mimeType"] = folderType
	} else if strings.HasSuffix(n.Name, ".gdoc") {
		m["mimeType"] = "application/vnd.google-apps.document" // no size, no bytes
	} else {
		m["mimeType"] = "application/octet-stream"
		m["size"] = strconv.Itoa(len(n.Data))
		m["md5Checksum"] = fmt.Sprintf("%s-%d", n.ID, n.Rev)
		m["headRevisionId"] = strconv.Itoa(n.Rev)
	}
	return m
}

// query parses q: "'<parent>' in parents and trashed = false[ and name = '<n>']".
var quoted = regexp.MustCompile(`'((?:[^'\\]|\\.)*)'`)

func unquote(s string) string { return strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace(s) }

func (f *fakeDrive) trash(n *fakecloud.Node) {
	n.Trashed = true
	for _, c := range f.tree.Children(n.ID) {
		f.trash(c)
	}
}

func (f *fakeDrive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/token" {
		f.oauth.ServeHTTP(w, r)
		return
	}
	if !f.oauth.Authorized(r) {
		f.fail(w, 401, "Invalid Credentials")
		return
	}
	t := f.tree
	t.Lock()
	defer t.Unlock()
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/session/"):
		f.uploadPart(w, r)
	case path == "/files" && r.Method == http.MethodGet:
		m := quoted.FindAllStringSubmatch(r.URL.Query().Get("q"), -1)
		if len(m) == 0 {
			f.fail(w, 400, "bad query")
			return
		}
		parent := unquote(m[0][1])
		var name *string
		if len(m) > 1 {
			n := unquote(m[1][1])
			name = &n
		}
		var all []*fakecloud.Node
		for _, c := range t.Children(parent) {
			if name == nil || c.Name == *name {
				all = append(all, c)
			}
		}
		// Drive orders by creation when asked to (the backend always
		// asks: the oldest of two items of one name stands for them).
		if r.URL.Query().Get("orderBy") == "createdTime" {
			fakecloud.ByCreation(all)
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
		end := min(start+f.page, len(all))
		files := []map[string]any{}
		for _, c := range all[start:end] {
			files = append(files, f.file(c))
		}
		out := map[string]any{"files": files}
		if end < len(all) {
			out["nextPageToken"] = strconv.Itoa(end)
		}
		reply(w, 200, out)
	case path == "/files" && r.Method == http.MethodPost:
		var body struct {
			Name     string   `json:"name"`
			MimeType string   `json:"mimeType"`
			Parents  []string `json:"parents"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		parent := t.Get(body.Parents[0])
		if parent == nil {
			f.fail(w, 404, "File not found")
			return
		}
		reply(w, 200, f.file(t.Add(parent.ID, body.Name, body.MimeType == folderType, nil)))
	case strings.HasPrefix(path, "/upload/files"):
		id := strings.TrimPrefix(strings.TrimPrefix(path, "/upload/files"), "/")
		var body struct {
			Name    string   `json:"name"`
			Parents []string `json:"parents"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		s := &session{update: id}
		if id == "" {
			if len(body.Parents) == 0 || t.Get(body.Parents[0]) == nil {
				f.fail(w, 404, "File not found")
				return
			}
			s.parent, s.name = body.Parents[0], body.Name
		} else if t.Get(id) == nil {
			f.fail(w, 404, "File not found")
			return
		}
		f.mu.Lock()
		f.n++
		sid := strconv.Itoa(f.n)
		f.sessions[sid] = s
		f.mu.Unlock()
		w.Header().Set("Location", f.srv.URL+"/session/"+sid)
		w.WriteHeader(200)
	case strings.HasPrefix(path, "/files/"):
		rest := strings.TrimPrefix(path, "/files/")
		id, action, _ := strings.Cut(rest, "/")
		if id == "root" {
			reply(w, 200, map[string]any{"id": "root", "name": "My Drive", "mimeType": folderType})
			return
		}
		n := t.Get(id)
		if n == nil {
			f.fail(w, 404, "File not found: "+id)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Query().Get("alt") == "media":
			data := n.Data
			if rg := r.Header.Get("Range"); rg != "" {
				off, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
				data = data[min(off, len(data)):]
				w.WriteHeader(http.StatusPartialContent)
			}
			w.Write(data)
		case r.Method == http.MethodPatch:
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if tr, _ := body["trashed"].(bool); tr {
				f.trash(n)
			}
			if name, ok := body["name"].(string); ok {
				n.Name = name
			}
			q := r.URL.Query()
			if add := q.Get("addParents"); add != "" {
				if q.Get("removeParents") != n.ParentID || t.Get(add) == nil {
					f.fail(w, 400, "bad parents")
					return
				}
				n.ParentID = add
			}
			reply(w, 200, f.file(n))
		case r.Method == http.MethodPost && action == "copy":
			var body struct {
				Name    string   `json:"name"`
				Parents []string `json:"parents"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if n.IsDir {
				f.fail(w, 403, "folders cannot be copied")
				return
			}
			reply(w, 200, f.file(t.Copy(n, body.Parents[0], body.Name)))
		default:
			f.fail(w, 400, "unknown "+r.Method+" "+path)
		}
	default:
		f.fail(w, 400, "unknown "+r.Method+" "+path)
	}
}

// uploadPart takes one part of a resumable upload (the tree lock is held).
func (f *fakeDrive) uploadPart(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	s := f.sessions[strings.TrimPrefix(r.URL.Path, "/session/")]
	f.mu.Unlock()
	if s == nil || s.finished {
		f.fail(w, 404, "no such upload")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	var from, to int
	var total string
	cr := r.Header.Get("Content-Range")
	if strings.HasPrefix(cr, "bytes */") {
		total = strings.TrimPrefix(cr, "bytes */")
		from = len(s.data)
	} else if _, err := fmt.Sscanf(cr, "bytes %d-%d/%s", &from, &to, &total); err != nil || from != len(s.data) || to-from+1 != len(body) {
		f.fail(w, 400, "bad Content-Range "+cr)
		return
	}
	s.data = append(s.data, body...)
	if total == "*" || strconv.Itoa(len(s.data)) != total {
		if len(body)%(256<<10) != 0 {
			f.fail(w, 400, "parts must be multiples of 256 KiB")
			return
		}
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(s.data)-1))
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	s.finished = true
	var n *fakecloud.Node
	if s.update != "" {
		n = f.tree.Get(s.update)
		n.Data, n.Modified = s.data, time.Now().UTC()
		n.Rev++
	} else {
		n = f.tree.Add(s.parent, s.name, false, s.data)
	}
	reply(w, 200, f.file(n))
}

func (f *fakeDrive) backend(t *testing.T, root string) storage.Backend {
	b, err := New(context.Background(), Config{Root: root,
		Endpoints: Endpoints{API: f.srv.URL, Upload: f.srv.URL + "/upload", AuthURL: f.srv.URL + "/auth", TokenURL: f.srv.URL + "/token"},
		OAuth:     oauthtoken.Config{ClientID: "id", ClientSecret: "s", RefreshToken: f.oauth.Refresh()}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestContractAgainstFake(t *testing.T) {
	f := newFake()
	defer f.srv.Close()
	n := 0
	storagetest.Run(t, func(t *testing.T) storage.Backend {
		n++
		root := fmt.Sprintf("mounts/t%d", n)
		f.tree.Lock()
		m := f.tree.Child("root", "mounts")
		if m == nil {
			m = f.tree.Add("root", "mounts", true, nil)
		}
		f.tree.Add(m.ID, fmt.Sprintf("t%d", n), true, nil)
		f.tree.Unlock()
		return f.backend(t, root)
	})
}

func TestDuplicatesAndDocsLeftOut(t *testing.T) {
	f := newFake()
	defer f.srv.Close()
	f.tree.Lock()
	f.tree.Add("root", "same.txt", false, []byte("first"))
	f.tree.Unlock()
	f.tree.Lock()
	f.tree.Add("root", "same.txt", false, []byte("second"))
	f.tree.Unlock()
	b := f.backend(t, "")
	list, err := b.List(context.Background(), "")
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	r, err := b.Read(context.Background(), "same.txt", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	if string(got) != "first" {
		t.Fatalf("got %q, want the oldest", got)
	}
}

// TestLeavesOut: a folder says so when it, or one below it, holds a Docs
// document or a second item of one name, and not otherwise.
func TestLeavesOut(t *testing.T) {
	f := newFake()
	defer f.srv.Close()
	f.tree.Lock()
	plain := f.tree.Add("root", "plain", true, nil)
	f.tree.Add(f.tree.Add(plain.ID, "sub", true, nil).ID, "a.pdf", false, []byte("a"))
	docs := f.tree.Add("root", "docs", true, nil)
	f.tree.Add(f.tree.Add(docs.ID, "sub", true, nil).ID, "plan.gdoc", false, nil)
	twins := f.tree.Add("root", "twins", true, nil)
	f.tree.Add(twins.ID, "same.txt", false, []byte("first"))
	f.tree.Add(twins.ID, "same.txt", false, []byte("second"))
	f.tree.Unlock()
	b := f.backend(t, "").(storage.LeavesOut)
	for dir, want := range map[string]bool{"plain": false, "docs": true, "twins": true} {
		if got, err := b.LeavesOut(context.Background(), dir); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", dir, got, err, want)
		}
	}
}

func TestDeleteGoesToDrivesTrash(t *testing.T) {
	f := newFake()
	defer f.srv.Close()
	b := f.backend(t, "")
	if _, err := b.Write(context.Background(), "x", strings.NewReader("1"), 1); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	f.tree.Lock()
	defer f.tree.Unlock()
	var found *fakecloud.Node
	for i := 1; i < 10; i++ {
		if n := f.tree.Raw(fmt.Sprintf("id%d", i)); n != nil && n.Name == "x" {
			found = n
		}
	}
	if found == nil || !found.Trashed {
		t.Fatalf("the file is not in Drive's trash: %+v", found)
	}
}
