// Package fakecloud is an in-memory file tree for the fake Google Drive,
// OneDrive and Dropbox servers the cloud backends are tested against (each
// backend's tests put that service's HTTP API in front of it, in the shapes
// the official documentation gives). Tests only: there is no live test
// against the real services, and this package says so by existing.
package fakecloud

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Node is one file or folder.
type Node struct {
	ID       string
	Name     string
	ParentID string
	IsDir    bool
	Data     []byte
	Modified time.Time
	Rev      int
	Trashed  bool
	// seq is the order nodes were made in, standing for the creation time
	// the real services sort by (two nodes made in one clock tick still
	// have an order).
	seq int
}

// Tree is the whole drive. The root's id is "root".
type Tree struct {
	mu    sync.Mutex
	nodes map[string]*Node
	next  int
	// CaseInsensitive makes path lookups ignore case, as Dropbox and
	// OneDrive do.
	CaseInsensitive bool
}

// New makes an empty tree.
func New(caseInsensitive bool) *Tree {
	t := &Tree{nodes: map[string]*Node{}, CaseInsensitive: caseInsensitive}
	t.nodes["root"] = &Node{ID: "root", IsDir: true, Modified: time.Now()}
	return t
}

// Lock and Unlock guard every other method; handlers hold the lock for a
// whole request.
func (t *Tree) Lock()   { t.mu.Lock() }
func (t *Tree) Unlock() { t.mu.Unlock() }

// Get returns a node by id (nil if missing or trashed).
func (t *Tree) Get(id string) *Node {
	n := t.nodes[id]
	if n == nil || n.Trashed {
		return nil
	}
	return n
}

func (t *Tree) same(a, b string) bool {
	if t.CaseInsensitive {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Children lists a folder's live children, by name, and those of one name
// in the order they were made. The nodes sit in a map, so without the
// second key two children of one name came back in either order, and a
// test of which one wins passed or failed by chance.
func (t *Tree) Children(id string) []*Node {
	var out []*Node
	for _, n := range t.nodes {
		if n.ParentID == id && n.ID != "root" && !n.Trashed {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].seq < out[j].seq
	})
	return out
}

// ByCreation sorts nodes oldest first, as a service's "order by creation
// time" does.
func ByCreation(nodes []*Node) {
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].seq < nodes[j].seq })
}

// Child finds a child by name.
func (t *Tree) Child(parent, name string) *Node {
	for _, n := range t.Children(parent) {
		if t.same(n.Name, name) {
			return n
		}
	}
	return nil
}

// Lookup resolves a slash path ("" or "/" is the root).
func (t *Tree) Lookup(p string) *Node {
	n := t.nodes["root"]
	for _, part := range strings.Split(strings.Trim(p, "/"), "/") {
		if part == "" {
			continue
		}
		if !n.IsDir {
			return nil
		}
		n = t.Child(n.ID, part)
		if n == nil {
			return nil
		}
	}
	return n
}

// Path is a node's path from the root ("/a/b").
func (t *Tree) Path(n *Node) string {
	var parts []string
	for n != nil && n.ID != "root" {
		parts = append([]string{n.Name}, parts...)
		n = t.nodes[n.ParentID]
	}
	return "/" + strings.Join(parts, "/")
}

// Add creates a node under parent.
func (t *Tree) Add(parent, name string, isDir bool, data []byte) *Node {
	t.next++
	n := &Node{ID: fmt.Sprintf("id%d", t.next), Name: name, ParentID: parent, IsDir: isDir, Data: data,
		Modified: time.Now().UTC(), Rev: 1, seq: t.next}
	t.nodes[n.ID] = n
	return n
}

// Put writes a file's content (a new file, or a new revision).
func (t *Tree) Put(parent, name string, data []byte) *Node {
	if n := t.Child(parent, name); n != nil && !n.IsDir {
		n.Data, n.Modified = data, time.Now().UTC()
		n.Rev++
		return n
	}
	return t.Add(parent, name, false, data)
}

// Remove deletes a node and everything under it.
func (t *Tree) Remove(n *Node) {
	for _, c := range t.Children(n.ID) {
		t.Remove(c)
	}
	delete(t.nodes, n.ID)
}

// Copy copies n (deeply) to parent under name.
func (t *Tree) Copy(n *Node, parent, name string) *Node {
	c := t.Add(parent, name, n.IsDir, append([]byte(nil), n.Data...))
	for _, k := range t.Children(n.ID) {
		t.Copy(k, c.ID, k.Name)
	}
	return c
}

// Within reports whether n is ancestor or ancestor's descendant.
func (t *Tree) Within(n, ancestor *Node) bool {
	for n != nil {
		if n.ID == ancestor.ID {
			return true
		}
		if n.ID == "root" {
			return false
		}
		n = t.nodes[n.ParentID]
	}
	return false
}

// OAuth is a fake token endpoint: it trades the current refresh token for
// an access token and a new refresh token each time (rotation, as
// Microsoft does), and Authorized checks a request's bearer token.
type OAuth struct {
	mu      sync.Mutex
	refresh string
	access  map[string]bool
	n       int
	// Refreshes counts token requests.
	Refreshes int
}

// NewOAuth starts with refresh token rt.
func NewOAuth(rt string) *OAuth { return &OAuth{refresh: rt, access: map[string]bool{}} }

// ServeHTTP answers the token request.
func (o *OAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := r.ParseForm(); err != nil || r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != o.refresh {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_grant"}`))
		return
	}
	o.n++
	o.Refreshes++
	at := fmt.Sprintf("access-%d", o.n)
	o.access[at] = true
	o.refresh = fmt.Sprintf("refresh-%d", o.n)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"access_token":%q,"token_type":"bearer","expires_in":3600,"refresh_token":%q}`, at, o.refresh)
}

// Refresh is the refresh token currently valid.
func (o *OAuth) Refresh() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.refresh
}

// Authorized reports whether r carries a token this server issued.
func (o *OAuth) Authorized(r *http.Request) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && o.access[t]
}

// Raw returns a node by id even when trashed (nil only if gone for good).
func (t *Tree) Raw(id string) *Node { return t.nodes[id] }
