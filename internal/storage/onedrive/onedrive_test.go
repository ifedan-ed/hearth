package onedrive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/storage"
	"hearth/internal/storage/fakecloud"
	"hearth/internal/storage/names"
	"hearth/internal/storage/oauthtoken"
	"hearth/internal/storage/storagetest"
)

// fakeGraph serves the part of Microsoft Graph's drive API the backend
// calls, in the shapes of Microsoft's documentation
// (learn.microsoft.com/graph/api/resources/driveitem), over an in-memory
// tree: addressing by path, paging with @odata.nextLink, the content
// redirect, upload sessions with Content-Range, the copy monitor, and
// OneDrive's refusal of : * ? " < > | in names. Not the real service.
type fakeGraph struct {
	tree    *fakecloud.Tree
	oauth   *fakecloud.OAuth
	srv     *httptest.Server
	mu      sync.Mutex
	uploads map[string]*upload
	n       int
	page    int
}

type upload struct {
	parent, name string
	data         []byte
}

func newFake() *fakeGraph {
	f := &fakeGraph{tree: fakecloud.New(true), oauth: fakecloud.NewOAuth("refresh-0"), uploads: map[string]*upload{}, page: 3}
	f.srv = httptest.NewServer(f)
	return f
}

func (f *fakeGraph) fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"code":%q,"message":"fake"}}`, code)
}

func (f *fakeGraph) item(n *fakecloud.Node) map[string]any {
	m := map[string]any{"id": n.ID, "name": n.Name, "lastModifiedDateTime": n.Modified.Format("2006-01-02T15:04:05.000Z"),
		"eTag": fmt.Sprintf(`"{%s},%d"`, n.ID, n.Rev)}
	if n.IsDir {
		m["folder"] = map[string]any{"childCount": len(f.tree.Children(n.ID))}
		m["size"] = 0
	} else {
		m["file"] = map[string]any{}
		m["size"] = len(n.Data)
		m["cTag"] = fmt.Sprintf(`"c:{%s},%d"`, n.ID, n.Rev)
	}
	return m
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// pickedDrive is the drive a mount with a drive ID shows (the same tree
// here).
const pickedDrive = "b!picked"

// split parses /me/drive/root[:/a/b:][/action], or the same under
// /drives/{pickedDrive}, into the item path and the action.
func split(escaped string) (string, string, bool) {
	rest, ok := strings.CutPrefix(escaped, "/me/drive/root")
	if !ok {
		rest, ok = strings.CutPrefix(escaped, "/drives/"+url.PathEscape(pickedDrive)+"/root")
	}
	if !ok {
		return "", "", false
	}
	var p string
	if strings.HasPrefix(rest, ":/") {
		end := strings.Index(rest[2:], ":")
		if end < 0 {
			return "", "", false
		}
		raw := rest[2 : 2+end]
		segs := strings.Split(raw, "/")
		for i, s := range segs {
			segs[i], _ = url.PathUnescape(s)
		}
		p = strings.Join(segs, "/")
		rest = rest[2+end+1:]
	}
	return p, strings.TrimPrefix(rest, "/"), true
}

func badName(n string) bool { return strings.ContainsAny(n, names.Forbidden) }

func (f *fakeGraph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/token":
		f.oauth.ServeHTTP(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/upload/"):
		f.uploadPart(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/monitor/"):
		reply(w, 200, map[string]any{"status": "completed"})
		return
	case strings.HasPrefix(r.URL.Path, "/download/"):
		f.download(w, r)
		return
	}
	if !f.oauth.Authorized(r) {
		f.fail(w, 401, "InvalidAuthenticationToken")
		return
	}
	p, action, ok := split(r.URL.EscapedPath())
	if !ok {
		f.fail(w, 400, "invalidRequest")
		return
	}
	t := f.tree
	t.Lock()
	defer t.Unlock()
	n := t.Lookup(p)
	parentAndName := func() (*fakecloud.Node, string) {
		i := strings.LastIndex(p, "/")
		if i < 0 {
			return t.Get("root"), p
		}
		return t.Lookup(p[:i]), p[i+1:]
	}
	switch {
	case action == "" && r.Method == http.MethodGet:
		if n == nil {
			f.fail(w, 404, "itemNotFound")
			return
		}
		reply(w, 200, f.item(n))
	case action == "children" && r.Method == http.MethodGet:
		if n == nil || !n.IsDir {
			f.fail(w, 404, "itemNotFound")
			return
		}
		kids := t.Children(n.ID)
		start, _ := strconv.Atoi(r.URL.Query().Get("$skiptoken"))
		end := min(start+f.page, len(kids))
		var vals []map[string]any
		for _, k := range kids[start:end] {
			vals = append(vals, f.item(k))
		}
		page := map[string]any{"value": vals}
		if end < len(kids) {
			q := r.URL.Query()
			q.Set("$skiptoken", strconv.Itoa(end))
			page["@odata.nextLink"] = f.srv.URL + r.URL.EscapedPath() + "?" + q.Encode()
		}
		reply(w, 200, page)
	case action == "children" && r.Method == http.MethodPost:
		var body struct {
			Name string `json:"name"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if n == nil || !n.IsDir {
			f.fail(w, 404, "itemNotFound")
			return
		}
		if badName(body.Name) {
			f.fail(w, 400, "invalidRequest")
			return
		}
		if t.Child(n.ID, body.Name) != nil {
			f.fail(w, 409, "nameAlreadyExists")
			return
		}
		reply(w, 201, f.item(t.Add(n.ID, body.Name, true, nil)))
	case action == "content" && r.Method == http.MethodGet:
		if n == nil || n.IsDir {
			f.fail(w, 404, "itemNotFound")
			return
		}
		w.Header().Set("Location", f.srv.URL+"/download/"+n.ID)
		w.WriteHeader(http.StatusFound)
	case action == "content" && r.Method == http.MethodPut:
		parent, name := parentAndName()
		if parent == nil {
			f.fail(w, 404, "itemNotFound")
			return
		}
		if badName(name) {
			f.fail(w, 400, "invalidRequest")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		reply(w, 201, f.item(t.Put(parent.ID, name, body)))
	case action == "createUploadSession":
		parent, name := parentAndName()
		if parent == nil {
			f.fail(w, 404, "itemNotFound")
			return
		}
		f.mu.Lock()
		f.n++
		id := strconv.Itoa(f.n)
		f.uploads[id] = &upload{parent: parent.ID, name: name}
		f.mu.Unlock()
		reply(w, 200, map[string]any{"uploadUrl": f.srv.URL + "/upload/" + id})
	case action == "" && r.Method == http.MethodDelete:
		if n == nil || n.ID == "root" {
			f.fail(w, 404, "itemNotFound")
			return
		}
		t.Remove(n)
		w.WriteHeader(http.StatusNoContent)
	case (action == "" && r.Method == http.MethodPatch) || action == "copy":
		var body struct {
			Name   string `json:"name"`
			Parent struct {
				Path    string `json:"path"`
				DriveID string `json:"driveId"`
				ID      string `json:"id"`
			} `json:"parentReference"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if n == nil {
			f.fail(w, 404, "itemNotFound")
			return
		}
		dest := t.Lookup(strings.TrimPrefix(strings.TrimPrefix(body.Parent.Path, "/drive/root:"), "/"))
		if strings.HasPrefix(r.URL.Path, "/drives/") {
			// A path names no drive: here only the two ids do.
			dest = nil
			if body.Parent.DriveID == pickedDrive {
				dest = t.Get(body.Parent.ID)
			}
		}
		if dest == nil {
			f.fail(w, 404, "itemNotFound")
			return
		}
		if badName(body.Name) {
			f.fail(w, 400, "invalidRequest")
			return
		}
		if t.Within(dest, n) {
			f.fail(w, 400, "invalidRequest")
			return
		}
		if old := t.Child(dest.ID, body.Name); old != nil {
			if !strings.Contains(r.URL.RawQuery, "conflictBehavior=replace") {
				f.fail(w, 409, "nameAlreadyExists")
				return
			}
			t.Remove(old)
		}
		if action == "copy" {
			t.Copy(n, dest.ID, body.Name)
			w.Header().Set("Location", f.srv.URL+"/monitor/1")
			w.WriteHeader(http.StatusAccepted)
			return
		}
		n.ParentID, n.Name = dest.ID, body.Name
		reply(w, 200, f.item(n))
	default:
		f.fail(w, 400, "invalidRequest "+r.Method+" "+action)
	}
}

func (f *fakeGraph) download(w http.ResponseWriter, r *http.Request) {
	f.tree.Lock()
	n := f.tree.Get(strings.TrimPrefix(r.URL.Path, "/download/"))
	f.tree.Unlock()
	if n == nil {
		f.fail(w, 404, "itemNotFound")
		return
	}
	if r.Header.Get("Authorization") != "" {
		f.fail(w, 400, "the download link must be used without a token")
		return
	}
	data := n.Data
	if rg := r.Header.Get("Range"); rg != "" {
		off, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
		data = data[min(off, len(data)):]
		w.WriteHeader(http.StatusPartialContent)
	}
	w.Write(data)
}

func (f *fakeGraph) uploadPart(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/upload/")
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.uploads[id]
	if u == nil {
		f.fail(w, 404, "itemNotFound")
		return
	}
	if r.Method == http.MethodDelete {
		delete(f.uploads, id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var from, to, total int
	if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &from, &to, &total); err != nil || from != len(u.data) {
		f.fail(w, 416, "invalidRange")
		return
	}
	if (to-from+1)%(320<<10) != 0 && to+1 != total {
		f.fail(w, 400, "parts must be multiples of 320 KiB")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	u.data = append(u.data, body...)
	if len(u.data) < total {
		reply(w, 202, map[string]any{"nextExpectedRanges": []string{fmt.Sprintf("%d-", len(u.data))}})
		return
	}
	delete(f.uploads, id)
	f.tree.Lock()
	n := f.tree.Put(u.parent, u.name, u.data)
	item := f.item(n)
	f.tree.Unlock()
	reply(w, 201, item)
}

func (f *fakeGraph) endpoints() Endpoints {
	return Endpoints{Graph: f.srv.URL, AuthURL: f.srv.URL + "/authorize", TokenURL: f.srv.URL + "/token"}
}

func (f *fakeGraph) backend(t *testing.T, root string) storage.Backend {
	b, err := New(context.Background(), Config{Root: root, Endpoints: f.endpoints(),
		OAuth: oauthtoken.Config{ClientID: "id", ClientSecret: "s", RefreshToken: f.oauth.Refresh()}})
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
		root := fmt.Sprintf("t%d", n)
		f.tree.Lock()
		f.tree.Add("root", root, true, nil)
		f.tree.Unlock()
		return f.backend(t, root)
	})
}

func TestForbiddenCharactersStoredMapped(t *testing.T) {
	f := newFake()
	defer f.srv.Close()
	b := f.backend(t, "")
	if _, err := b.Write(context.Background(), `what?.txt`, strings.NewReader("x"), 1); err != nil {
		t.Fatal(err)
	}
	f.tree.Lock()
	stored := f.tree.Children("root")[0].Name
	f.tree.Unlock()
	if stored != names.Encode("what?.txt") {
		t.Fatalf("stored as %q", stored)
	}
	list, _ := b.List(context.Background(), "")
	if len(list) != 1 || list[0].Name != "what?.txt" {
		t.Fatalf("listed %+v", list)
	}
}

func TestLargeAndUnknownSizeUseSessions(t *testing.T) {
	f := newFake()
	defer f.srv.Close()
	b := f.backend(t, "")
	data := strings.Repeat("y", part+(3<<20))
	for _, size := range []int64{int64(len(data)), -1} {
		if _, err := b.Write(context.Background(), "big", strings.NewReader(data), size); err != nil {
			t.Fatal(err)
		}
		in, err := b.Stat(context.Background(), "big")
		if err != nil || in.Size != int64(len(data)) {
			t.Fatalf("%+v %v", in, err)
		}
	}
}

// TestPickedDrive: a mount of a drive picked by its ID moves and copies
// within that drive.
func TestPickedDrive(t *testing.T) {
	f := newFake()
	defer f.srv.Close()
	ctx := context.Background()
	b, err := New(ctx, Config{DriveID: pickedDrive, Endpoints: f.endpoints(),
		OAuth: oauthtoken.Config{ClientID: "id", ClientSecret: "s", RefreshToken: f.oauth.Refresh()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.MakeDir(ctx, "d"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, "a.txt", strings.NewReader("x"), 1); err != nil {
		t.Fatal(err)
	}
	if err := b.Rename(ctx, "a.txt", "d/b.txt"); err != nil {
		t.Errorf("move: %v", err)
	}
	if err := b.Copy(ctx, "d/b.txt", "c.txt"); err != nil {
		t.Errorf("copy: %v", err)
	}
	for _, p := range []string{"d/b.txt", "c.txt"} {
		if _, err := b.Stat(ctx, p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// TestSlowDownloadIsNotCutOff: only the wait for an answer to begin has a
// limit, not the download.
func TestSlowDownloadIsNotCutOff(t *testing.T) {
	was := answerWait
	answerWait = 300 * time.Millisecond
	defer func() { answerWait = was }()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/silent" {
			<-r.Context().Done()
			return
		}
		for range 10 {
			_, _ = io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer slow.Close()
	f := newFake()
	defer f.srv.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/content") && r.Method == http.MethodGet {
			to := "/slow"
			if strings.Contains(r.URL.Path, "silent") {
				to = "/silent"
			}
			http.Redirect(w, r, slow.URL+to, http.StatusFound)
			return
		}
		f.ServeHTTP(w, r)
	}))
	defer front.Close()
	ctx := context.Background()
	b, err := New(ctx, Config{Endpoints: Endpoints{Graph: front.URL, AuthURL: front.URL + "/authorize", TokenURL: front.URL + "/token"},
		OAuth: oauthtoken.Config{ClientID: "id", ClientSecret: "s", RefreshToken: f.oauth.Refresh()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a.txt", "silent.txt"} {
		if _, err := b.Write(ctx, p, strings.NewReader("0123456789"), 10); err != nil {
			t.Fatal(err)
		}
	}
	r, err := b.Read(ctx, "a.txt", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	r.Close()
	if err != nil || len(got) != 10 {
		t.Errorf("%d bytes of a slow download: %v", len(got), err)
	}
	if r, err := b.Read(ctx, "silent.txt", 0, -1); err == nil {
		r.Close()
		t.Error("an address that never answers was waited for")
	}
}
