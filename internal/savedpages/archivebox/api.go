package archivebox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"hearth/internal/files"
	"hearth/internal/savedpages"
)

const (
	// perPart is how many pages one part of a list has: under a tenth of a
	// second's work for ArchiveBox (measured with 10,400 pages).
	perPart = 50
	// sortUpTo is how many found pages are asked for at once and put in
	// order; ArchiveBox gives them in none. More than that come as they are.
	sortUpTo = 200
	// tagsMost is how many tags are listed.
	tagsMost = 500
)

// snapshot is a page as ArchiveBox's API has it.
type snapshot struct {
	ID           uuid.UUID `json:"id"`
	URL          string    `json:"url"`
	Title        *string   `json:"title"`
	Tags         []string  `json:"tags"`
	Status       string    `json:"status"`
	BookmarkedAt time.Time `json:"bookmarked_at"`
	Results      []outcome `json:"archiveresults"`
}

// outcome is what one of its extractors made of a page.
type outcome struct {
	Plugin string `json:"plugin"`
	Status string `json:"status"`
	Files  map[string]struct {
		Mime string `json:"mimetype"`
		Size int64  `json:"size"`
		Root bool   `json:"root_relative"`
	} `json:"output_files"`
}

type listing struct {
	Items []snapshot `json:"items"`
	Total *int       `json:"total_items"`
}

const deleting = "deleting"

func (c *Client) list(ctx context.Context, q url.Values) (listing, error) {
	var l listing
	if err := c.call(ctx, http.MethodGet, "/api/v1/core/snapshots", q, nil, &l); err != nil {
		return l, err
	}
	if l.Total == nil {
		return l, savedpages.ErrUnread
	}
	return l, nil
}

// page is a snapshot as Hearth shows it.
func (s snapshot) page() savedpages.Page {
	p := savedpages.Page{ID: s.ID, URL: s.URL, Tags: s.Tags, SavedAt: s.BookmarkedAt, Pending: s.Status != "sealed"}
	if s.Title != nil {
		p.Title = *s.Title
	}
	return p
}

// pages are a listing's pages, those being deleted left out.
func (l listing) pages() []savedpages.Page {
	out := make([]savedpages.Page, 0, len(l.Items))
	for _, s := range l.Items {
		if s.Status != deleting {
			out = append(out, s.page())
		}
	}
	return out
}

func newestFirst(p []savedpages.Page) {
	slices.SortStableFunc(p, func(a, b savedpages.Page) int {
		if c := b.SavedAt.Compare(a.SavedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID.String(), a.ID.String())
	})
}

// Find searches titles, addresses and tags (ArchiveBox's "meta" search).
// Few enough are all asked for and put newest first.
func (c *Client) Find(ctx context.Context, words, tag string, offset int) (savedpages.Batch, error) {
	q := url.Values{"limit": {strconv.Itoa(sortUpTo)}, "offset": {strconv.Itoa(offset)}}
	if words != "" {
		q.Set("search", words)
		q.Set("search_mode", "meta")
	}
	if tag != "" {
		q.Set("tag", tag)
	}
	l, err := c.list(ctx, q)
	if err != nil {
		return savedpages.Batch{}, err
	}
	b := savedpages.Batch{Pages: l.pages(), Total: *l.Total}
	newestFirst(b.Pages)
	if end := offset + len(l.Items); len(l.Items) > 0 && end < *l.Total {
		b.Offset = end
	}
	return b, nil
}

// Inside asks ArchiveBox's own full-text search.
func (c *Client) Inside(ctx context.Context, words string) (savedpages.Batch, error) {
	l, err := c.list(ctx, url.Values{"limit": {strconv.Itoa(perPart)}, "search": {words}})
	if err != nil {
		return savedpages.Batch{}, err
	}
	return savedpages.Batch{Pages: l.pages(), Total: *l.Total}, nil
}

// ByAddress is the page saved from exactly this address.
func (c *Client) ByAddress(ctx context.Context, address string) (savedpages.Page, bool, error) {
	l, err := c.list(ctx, url.Values{"limit": {"5"}, "url": {address}})
	if err != nil {
		return savedpages.Page{}, false, err
	}
	p := l.pages()
	newestFirst(p)
	// An archive that knows no such filter would answer with other pages.
	if len(p) == 0 || p[0].URL != address {
		return savedpages.Page{}, false, nil
	}
	return p[0], true, nil
}

// Tags are ArchiveBox's tags, by name.
func (c *Client) Tags(ctx context.Context) ([]savedpages.Tag, error) {
	var l struct {
		Items []struct {
			Name  string `json:"name"`
			Pages int64  `json:"num_snapshots"`
		} `json:"items"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/v1/core/tags", url.Values{"limit": {strconv.Itoa(tagsMost)}}, nil, &l); err != nil {
		return nil, err
	}
	out := make([]savedpages.Tag, 0, len(l.Items))
	for _, t := range l.Items {
		out = append(out, savedpages.Tag{Name: t.Name, Pages: t.Pages})
	}
	slices.SortFunc(out, func(a, b savedpages.Tag) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// Add asks for an address to be saved. ArchiveBox does not save again
// what it has (its ONLY_NEW setting).
func (c *Client) Add(ctx context.Context, address string) error {
	body, err := json.Marshal(map[string]any{"urls": []string{address}, "depth": 0})
	if err != nil {
		return err
	}
	var out struct {
		Success bool `json:"success"`
	}
	if err := c.call(ctx, http.MethodPost, "/api/v1/cli/add", nil, body, &out); err != nil {
		return err
	}
	if !out.Success {
		return savedpages.ErrUnread
	}
	return nil
}

// Page is a page with what the extractors made of it.
func (c *Client) Page(ctx context.Context, id uuid.UUID) (savedpages.Page, savedpages.Copies, error) {
	var s snapshot
	err := c.call(ctx, http.MethodGet, "/api/v1/core/snapshot/"+id.String(), nil, nil, &s)
	switch {
	case err != nil:
	case s.ID != id:
		err = savedpages.ErrUnread
	case s.Status == deleting:
		err = &savedpages.StatusError{Code: http.StatusNotFound}
	}
	if err != nil {
		return savedpages.Page{}, savedpages.Copies{}, err
	}
	return s.page(), copies(s.Results), nil
}

// texts are the extractors of a page's own text, the one tried first
// first: the order of how much of a page's words each keeps (their texts'
// sizes over an archive of 10,000 pages; decisions.md, "Saved pages").
var texts = []string{"trafilatura", "defuddle", "readability", "mercury"}

func copies(results []outcome) savedpages.Copies {
	// find is a file an extractor wrote, by its name, never an empty one.
	find := func(plugin, name string) *savedpages.File {
		for _, r := range results {
			if r.Plugin != plugin || r.Status != "succeeded" {
				continue
			}
			for k, f := range r.Files {
				if path.Base(k) == name && f.Size > 0 {
					return &savedpages.File{Path: place(plugin, k, f.Root), Mime: f.Mime, Size: f.Size}
				}
			}
		}
		return nil
	}
	var out savedpages.Copies
	for _, p := range texts {
		t := savedpages.Text{HTML: find(p, "content.html"), Plain: find(p, "content.txt")}
		if t.HTML != nil || t.Plain != nil {
			out.Texts = append(out.Texts, t)
		}
	}
	out.All = find("htmltotext", "htmltotext.txt")
	out.Page = find("singlefile", "singlefile.html")
	out.PDF = find("pdf", "output.pdf")
	out.Picture = find("screenshot", "screenshot.png")
	for _, r := range results {
		if r.Plugin != "ytdlp" || r.Status != "succeeded" {
			continue
		}
		for k, f := range r.Files {
			mime := f.Mime
			if mime == "" {
				// Kinds ArchiveBox leaves unnamed.
				mime = files.MimeOf(k)
			}
			if media[mime] && f.Size > 0 {
				out.Media = append(out.Media, savedpages.File{Path: place(r.Plugin, k, f.Root), Mime: mime, Size: f.Size})
			}
		}
	}
	// A map has no order, and a file is asked for by its place.
	slices.SortFunc(out.Media, func(a, b savedpages.File) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// media are the kinds a browser plays (a .mkv in some browsers only; the
// screen offers the file itself where it does not).
var media = map[string]bool{
	"video/x-matroska": true, "video/mp4": true, "video/webm": true, "video/quicktime": true, "video/ogg": true,
	"audio/mpeg": true, "audio/mp4": true, "audio/x-m4a": true, "audio/webm": true, "audio/ogg": true, "audio/wav": true, "audio/flac": true,
}

// place is a file's path under its page: in its extractor's folder,
// unless it says otherwise or names it already.
func place(plugin, name string, root bool) string {
	if root || strings.HasPrefix(name, plugin+"/") {
		return name
	}
	return plugin + "/" + name
}

// Open reads a file with the session, opening a new one once when
// ArchiveBox no longer knows it.
func (c *Client) Open(ctx context.Context, id uuid.UUID, file, byteRange string) (*savedpages.Stream, error) {
	if file == "" || path.Clean("/"+file) != "/"+file {
		return nil, &savedpages.StatusError{Code: http.StatusNotFound}
	}
	ck, err := c.session(ctx, "")
	if err != nil {
		return nil, err
	}
	for again := true; ; again = false {
		res, err := c.send(ctx, http.MethodGet, "/snapshot/"+id.String()+"/"+file, nil, nil, ck, byteRange)
		if err != nil {
			return nil, err
		}
		switch res.StatusCode {
		case http.StatusOK, http.StatusPartialContent:
			return &savedpages.Stream{Body: res.Body, Size: res.ContentLength, Range: res.Header.Get("Content-Range")}, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		if signin := res.StatusCode/100 == 3 || res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden; !signin {
			return nil, &savedpages.StatusError{Code: res.StatusCode}
		}
		if !again {
			return nil, &savedpages.StatusError{Code: http.StatusForbidden}
		}
		if ck, err = c.session(ctx, ck); err != nil {
			return nil, err
		}
	}
}

// Check reads the version, lists one page with the key and tries that
// page's files with a session.
func (c *Client) Check(ctx context.Context) (savedpages.Health, error) {
	var h savedpages.Health
	var doc struct {
		Info struct {
			Title   string `json:"title"`
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/v1/openapi.json", nil, nil, &doc); err != nil {
		return h, err
	}
	if !strings.Contains(doc.Info.Title, "ArchiveBox") {
		return h, savedpages.ErrUnread
	}
	h.Version = doc.Info.Version
	l, err := c.list(ctx, url.Values{"limit": {"1"}})
	if err != nil {
		return h, err
	}
	h.Pages, h.Key = *l.Total, c.KeyExpires()
	if len(l.Items) == 0 {
		h.Files = true
		return h, nil
	}
	// A file that is not there: signed in, ArchiveBox says so; a proxy or
	// ArchiveBox's own sign-in answers something else.
	st, err := c.Open(ctx, l.Items[0].ID, "hearth/check", "")
	if err == nil {
		st.Body.Close()
	}
	var code *savedpages.StatusError
	switch {
	case errors.As(err, &code):
		h.Files = code.Code == http.StatusNotFound
	case err != nil && !errors.Is(err, savedpages.ErrUnread):
		return h, err
	}
	return h, nil
}
