// Package standin is a stand-in ArchiveBox 0.9.72 for tests: the part of
// it that Saved pages uses, over a made-up collection. It answers as the
// real one was seen to (an empty one filled with made-up pages, asked the
// same questions): an API that takes a key, files that take a session
// only, changes taken only under its own host name, 401 for a wrong and
// an ended key alike, a list in no promised order (as the pages were put
// in) and a feed that is in order but goes on from a second only.
package standin

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Key is the test key.
const Key = "standin-archivebox-key"

// Version is the version it says.
const Version = "0.9.72rc97"

// File is one file of a page.
type File struct {
	Mime string
	Body []byte
}

// Page is a made-up page; Files are by plugin, then name.
type Page struct {
	ID     uuid.UUID
	URL    string
	Title  string
	Tags   []string
	Status string
	Saved  time.Time
	Files  map[string]map[string]File
}

// Options are a stand-in's choices.
type Options struct {
	// Host is the name it takes changes under ("": any).
	Host string
	// KeyEnds is when the key ends (zero: never).
	KeyEnds time.Time
	// Video is a playable file for the page that has one.
	Video []byte
	// SaveIn is how long an added address takes to be saved.
	SaveIn time.Duration
}

// Server is the stand-in.
type Server struct {
	mu       sync.Mutex
	opt      Options
	pages    []*Page
	sessions map[string]bool
	down     bool
	log      []string
	mux      *http.ServeMux
}

// New makes one with the made-up collection (sample.go).
func New(o Options) *Server {
	s := &Server{opt: o, sessions: map[string]bool{}, mux: http.NewServeMux()}
	s.pages = sample(o.Video)
	s.mux.HandleFunc("GET /api/v1/openapi.json", s.openapi)
	s.mux.HandleFunc("GET /api/v1/core/snapshots", s.withKey(s.list))
	s.mux.HandleFunc("GET /api/v1/core/snapshots.rss", s.withKey(s.feed))
	s.mux.HandleFunc("GET /api/v1/core/tags", s.withKey(s.tags))
	s.mux.HandleFunc("GET /api/v1/core/snapshot/{id}", s.withKey(s.one))
	s.mux.HandleFunc("POST /api/v1/auth/browser_session", s.withKey(s.session))
	s.mux.HandleFunc("POST /api/v1/cli/add", s.withKey(s.add))
	s.mux.HandleFunc("GET /snapshot/{id}/{path...}", s.file)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.log = append(s.log, r.Method+" "+r.URL.Path)
	down, host := s.down, s.opt.Host
	s.mu.Unlock()
	if down {
		// A server that is there and never answers in time would hold every
		// test; one that breaks the connection is as down.
		panic(http.ErrAbortHandler)
	}
	if r.Method != http.MethodGet && host != "" && r.Host != host {
		http.Error(w, "ArchiveBox is running with the control plane disabled on this host.", http.StatusForbidden)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// Pages are the pages it has.
func (s *Server) Pages() []*Page { s.mu.Lock(); defer s.mu.Unlock(); return s.pages }

// Requests are the requests so far ("GET /path"), and forgets them.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.log
	s.log = nil
	return l
}

// SetDown makes it break every connection, or answer again.
func (s *Server) SetDown(on bool) { s.mu.Lock(); defer s.mu.Unlock(); s.down = on }

// SetKeyEnds changes when the key ends.
func (s *Server) SetKeyEnds(t time.Time) { s.mu.Lock(); defer s.mu.Unlock(); s.opt.KeyEnds = t }

// EndSessions signs every session out.
func (s *Server) EndSessions() { s.mu.Lock(); defer s.mu.Unlock(); clear(s.sessions) }

// Edit changes the pages under the lock.
func (s *Server) Edit(f func(pages []*Page) []*Page) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages = f(s.pages)
}

func (s *Server) withKey(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		ends := s.opt.KeyEnds
		s.mu.Unlock()
		if r.Header.Get("X-ArchiveBox-API-Key") != Key || (!ends.IsZero() && !ends.After(time.Now())) {
			answer(w, http.StatusUnauthorized, map[string]any{"detail": "Unauthorized"})
			return
		}
		said := "Never"
		if !ends.IsZero() {
			said = ends.UTC().Format("2006-01-02T15:04:05.000000-07:00")
		}
		w.Header().Set("X-ArchiveBox-Auth-Expires", said)
		h(w, r)
	}
}

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) openapi(w http.ResponseWriter, _ *http.Request) {
	answer(w, 200, map[string]any{"openapi": "3.1.0", "info": map[string]any{"title": "ArchiveBox API", "version": Version}, "paths": map[string]any{}})
}

// settle turns added pages saved when their time has come.
func (s *Server) settle() {
	for _, p := range s.pages {
		if p.Status == "queued" && time.Since(p.Saved) >= s.opt.SaveIn {
			p.Status, p.Title = "sealed", "A page just saved"
			p.Files = article("A page just saved", "This page was saved while you watched.")
		}
	}
}

const stamp = "2006-01-02T15:04:05.000Z"

func hex(id uuid.UUID) string { return strings.ReplaceAll(id.String(), "-", "") }

func body(p *Page, results bool) map[string]any {
	var title any
	if p.Title != "" {
		title = p.Title
	}
	list := []any{}
	if results {
		for plugin, files := range p.Files {
			m := map[string]any{}
			for name, f := range files {
				m[name] = map[string]any{"mimetype": f.Mime, "size": len(f.Body)}
			}
			list = append(list, map[string]any{"plugin": plugin, "status": "succeeded", "output_files": m})
		}
		list = append(list, map[string]any{"plugin": "gallerydl", "status": "failed", "output_files": map[string]any{}})
	}
	tags := slices.Clone(p.Tags)
	slices.Sort(tags)
	return map[string]any{"TYPE": "core.models.Snapshot", "id": hex(p.ID), "url": p.URL, "title": title, "tags": append([]string{}, tags...), "status": p.Status,
		"bookmarked_at": p.Saved.UTC().Format(stamp), "created_at": p.Saved.UTC().Format(stamp), "modified_at": p.Saved.UTC().Format(stamp),
		"num_archiveresults": len(p.Files), "archiveresults": list}
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settle()
	q := r.URL.Query()
	var bounds [2]time.Time
	for i, k := range []string{"bookmarked_at__gte", "bookmarked_at__lt"} {
		if v := q.Get(k); v != "" {
			var err error
			if bounds[i], err = time.Parse(time.RFC3339Nano, v); err != nil {
				answer(w, http.StatusUnprocessableEntity, map[string]any{"detail": k})
				return
			}
		}
	}
	words, tag, address := strings.ToLower(q.Get("search")), q.Get("tag"), q.Get("url")
	var found []*Page
	for _, p := range s.pages {
		switch {
		case p.Saved.Before(bounds[0]), !bounds[1].IsZero() && !p.Saved.Before(bounds[1]):
		case tag != "" && !slices.Contains(p.Tags, tag), address != "" && p.URL != address:
		case words != "" && !p.has(words, q.Get("search_mode") == "meta"):
		default:
			found = append(found, p)
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	limit = min(max(limit, 1), 500)
	offset, _ := strconv.Atoi(q.Get("offset"))
	items := []any{}
	for i := offset; i < min(offset+limit, len(found)); i++ {
		items = append(items, body(found[i], false))
	}
	answer(w, 200, map[string]any{"count": len(found), "total_items": len(found), "limit": limit, "offset": offset, "num_items": len(items), "items": items})
}

// has says whether a search finds the page: the words as typed, together,
// in its title, address or tags; unless meta, in its text too.
func (p *Page) has(words string, meta bool) bool {
	in := append([]string{p.Title, p.URL}, p.Tags...)
	if !meta {
		in = append(in, string(p.Files["htmltotext"]["htmltotext.txt"].Body))
	}
	return slices.ContainsFunc(in, func(s string) bool { return strings.Contains(strings.ToLower(s), words) })
}

// feed is the pages by the day saved, the newest first, up to a time.
func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settle()
	before, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("before"))
	if err != nil {
		answer(w, http.StatusBadRequest, map[string]any{"detail": "before"})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	pages := slices.DeleteFunc(slices.Clone(s.pages), func(p *Page) bool { return p.Saved.After(before) })
	slices.SortStableFunc(pages, func(a, b *Page) int { return b.Saved.Compare(a.Saved) })
	type item struct {
		Title string   `xml:"title"`
		Link  string   `xml:"link"`
		About string   `xml:"description"`
		Date  string   `xml:"pubDate"`
		ID    string   `xml:"guid"`
		Tags  []string `xml:"category"`
	}
	var out struct {
		XMLName xml.Name `xml:"rss"`
		Items   []item   `xml:"channel>item"`
	}
	for _, p := range pages[:min(len(pages), max(1, min(limit, 500)))] {
		it := item{Title: p.Title, Link: "https://archive.example.org/" + hex(p.ID), ID: p.ID.String(), Date: p.Saved.UTC().Format(time.RFC1123Z),
			About: "Original URL: " + p.URL + "\nArchived snapshot: https://archive.example.org/" + hex(p.ID), Tags: p.Tags}
		if it.Title == "" {
			it.Title = p.URL
		}
		out.Items = append(out.Items, it)
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	_ = xml.NewEncoder(w).Encode(out)
}

func (s *Server) tags(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := map[string]int{"unused": 0}
	for _, p := range s.pages {
		for _, t := range p.Tags {
			n[t]++
		}
	}
	items := []any{}
	for t, k := range n {
		items = append(items, map[string]any{"name": t, "num_snapshots": k})
	}
	answer(w, 200, map[string]any{"total_items": len(items), "items": items})
}

func (s *Server) find(raw string) *Page {
	id, err := uuid.Parse(raw)
	if err != nil {
		return nil
	}
	for _, p := range s.pages {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func (s *Server) one(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settle()
	p := s.find(r.PathValue("id"))
	if p == nil {
		answer(w, http.StatusNotFound, map[string]any{"succeeded": false, "message": "DoesNotExist: Snapshot matching query does not exist."})
		return
	}
	answer(w, 200, body(p, true))
}

const cookie = "archivebox_sessionid_standin"

func (s *Server) session(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := uuid.NewString()
	s.sessions[v] = true
	answer(w, 200, map[string]any{"admin_url": "/admin/", "cookie": map[string]any{"name": cookie, "value": v,
		"expires": float64(time.Now().Add(14*24*time.Hour).UnixMilli()) / 1000, "secure": true}})
}

func (s *Server) add(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URLs []string `json:"urls"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		answer(w, http.StatusUnprocessableEntity, map[string]any{"detail": "body"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range in.URLs {
		if !slices.ContainsFunc(s.pages, func(p *Page) bool { return p.URL == u }) {
			now := time.Now()
			s.pages = append(s.pages, &Page{ID: uuid.New(), URL: u, Status: "queued", Saved: now})
		}
	}
	answer(w, 200, map[string]any{"success": true, "errors": []string{}, "result": map[string]any{"num_snapshots": 0, "queued_urls": in.URLs}})
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	c, err := r.Cookie(cookie)
	in := err == nil && s.sessions[c.Value]
	p := s.find(r.PathValue("id"))
	s.mu.Unlock()
	if p == nil {
		http.NotFound(w, r)
		return
	}
	if !in {
		http.Redirect(w, r, "/admin/core/snapshot/replay-auth/?snapshot="+hex(p.ID)+"&next="+url.QueryEscape("/"+r.PathValue("path")), http.StatusFound)
		return
	}
	plugin, name, _ := strings.Cut(r.PathValue("path"), "/")
	f, ok := p.Files[plugin][name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.Mime)
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(f.Body)))
}

// String names a page in a test's message.
func (p *Page) String() string { return fmt.Sprintf("%s %q", p.URL, p.Title) }
