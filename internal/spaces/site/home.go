package site

import (
	"context"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/spaces"
)

// A page's blocks as the space draws them (web/src/screens/spaces/pages
// blocks.tsx), on the server and in the app's own markup: text, pictures,
// quick links, dividers, and the live ones the link shows (news cards, a
// list's rows, a library's latest files). A live block with nothing to show is left out whole, so
// a visitor never meets an empty heading; one whose data cannot be read
// is left out and logged.

// blocks draws a page's blocks; the live ones are read one after another
// (a home has three or four, each one indexed query).
func (s *Site) blocks(ctx context.Context, p *spaces.Publication, c spaces.PubContent) []block {
	link := func(u string) (string, bool) { return publicHref(p, u) }
	resolve := wikiResolver(p)
	base := "/p/s/" + p.Token
	out := []block{}
	for _, b := range c.Blocks {
		d := block{Kind: b.Kind, Title: b.Title, Label: b.Title, Span: max(1, min(b.Span, 3))}
		if b.Span == 0 {
			d.Span = 3
		}
		switch b.Kind {
		case "text":
			h, err := toHTML(b.Text, resolve, link)
			if err != nil {
				s.log.Warn("published page markdown", "err", err)
				continue
			}
			d.HTML = template.HTML(h) // goldmark's safe output: no raw HTML, no unsafe links
		case "image":
			if b.Path == "" {
				continue
			}
			d.Src = base + "/" + url.PathEscape(c.Page.Slug) + "/img/" + url.PathEscape(b.ID)
			d.Alt, d.Caption = b.Alt, b.Caption
		case "links":
			for _, l := range b.Links {
				if href, ok := link(l.URL); ok {
					d.Links = append(d.Links, navItem{Href: href, Title: l.Title})
				}
			}
			if len(d.Links) == 0 {
				continue
			}
		case "news":
			news, err := s.spaces.PublicNews(ctx, p, b.Limit)
			if err != nil {
				s.log.Warn("published news", "err", err)
				continue
			}
			d.Cards = cards(p, news)
			if len(d.Cards) == 0 {
				continue
			}
		case "list":
			l, err := s.spaces.PublicList(ctx, p, c.Page.ID, b.ID)
			if err != nil {
				if !isNotFound(err) {
					s.log.Warn("published list", "err", err)
				}
				continue
			}
			// A row opens the table's own page, which the link's
			// navigation lists.
			d.Title, d.More = l.Title, tableHref(p, b.ListID)
			for _, r := range l.Rows {
				x := row{Title: r.Title, Href: d.More, Icon: "table"}
				if r.Date != nil {
					x.Date = r.Date.Format("2 Jan 2006")
					if r.Timed {
						x.Date = r.Date.Format("2 Jan 2006, 15:04 MST")
					}
				}
				d.Rows = append(d.Rows, x)
			}
			if len(d.Rows) == 0 {
				continue
			}
		case "library":
			f, err := s.spaces.PublicLibraryBlock(ctx, p, c.Page.ID, b.ID)
			if err != nil {
				if !isNotFound(err) {
					s.log.Warn("published library", "err", err)
				}
				continue
			}
			if d.Title == "" {
				d.Title = f.Library.Title
			}
			d.Rows = docRows(p, f)
			d.More = folderHref(p, f.Library.ID, f.Path)
			if len(d.Rows) == 0 {
				continue
			}
		case "form":
			// A link to the form's own page, which asks who may answer it:
			// a published page never frames another page of Hearth's.
			if b.FormToken == "" {
				continue
			}
			title := b.Title
			if title == "" {
				title = "Open the form"
			}
			d.Rows = []row{{Title: title, Href: "/p/f/" + url.PathEscape(b.FormToken), Icon: "link"}}
		case "divider":
		default:
			continue
		}
		if d.Label == "" {
			d.Label = blockNames[b.Kind]
		}
		out = append(out, d)
	}
	return out
}

// blockNames name a block with no title for screen readers, as the app
// does.
var blockNames = map[string]string{"links": "Quick links", "news": "News", "library": "Document library", "list": "List", "form": "Form"}

// cards are news posts as cards, each with its first picture where it
// has one and the day it was published.
func cards(p *spaces.Publication, news []spaces.PubNews) []card {
	out := []card{}
	for _, n := range news {
		x := card{Href: pageHref(p, &n.Page), Title: n.Page.Title, Teaser: n.Teaser}
		if n.Picture != "" {
			x.Src = pageHref(p, &n.Page) + "/img/" + url.PathEscape(n.Picture)
		}
		if n.Page.PublishedAt != nil {
			x.Date = n.Page.PublishedAt.Format("2 Jan 2006")
		}
		out = append(out, x)
	}
	return out
}

// Published pages are script-free. PDFs open in the browser's reader;
// the original download stays available independently.
func docRows(p *spaces.Publication, f spaces.Folder) []row {
	out := []row{}
	for _, d := range f.Items {
		x := row{Title: d.Name, Date: d.MTime.Format("2 Jan 2006"), Folder: d.IsDir, File: !d.IsDir, Icon: "file"}
		if d.IsDir {
			x.Href, x.Icon = folderHref(p, f.Library.ID, d.Path), "folder"
		} else {
			x.Href, x.Size = fileHref(p, f.Library.ID, d.Path), fileSize(d.Size)
			if d.Mime == "application/pdf" {
				x.Download, x.Href, x.File = x.Href, x.Href+"?view=1", false
			}
		}
		out = append(out, x)
	}
	return out
}

// fileSize is a file's size as the app writes it: bytes, then KB, MB
// and GB to one place.
func fileSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	v, names := float64(n)/unit, []string{"KB", "MB", "GB", "TB"}
	i := 0
	for v >= unit && i < len(names)-1 {
		v, i = v/unit, i+1
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + names[i]
}

// serveFiles is a listed library's folder (an address ending in a slash)
// or file (downloaded), for a link that shows files.
func (s *Site) serveFiles(w http.ResponseWriter, r *http.Request) {
	p := s.open(w, r)
	if p == nil {
		return
	}
	lib, err := strconv.ParseInt(r.PathValue("lib"), 10, 64)
	f := p.Shared(lib)
	if err != nil || f == nil {
		s.gone(w, r)
		return
	}
	path := "/" + strings.Trim(r.PathValue("path"), "/")
	if r.PathValue("path") == "" || strings.HasSuffix(r.URL.Path, "/") {
		s.folder(w, r, p, f, path)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	body, n, err := s.spaces.PublicDownload(ctx, p, lib, path)
	if err != nil {
		if !isNotFound(err) {
			s.log.Warn("published file", "err", err)
		}
		s.gone(w, r)
		return
	}
	defer body.Close()
	h := w.Header()
	// Only the explicitly requested PDF representation may open inline.
	// The same publication and included-folder check precedes both actions.
	disposition := "attachment"
	if r.URL.Query().Get("view") == "1" && n.Mime == "application/pdf" {
		disposition = "inline"
	}
	h.Set("Content-Type", "application/octet-stream")
	if n.Mime != "" && !strings.Contains(n.Mime, "html") && !strings.Contains(n.Mime, "svg") && !strings.Contains(n.Mime, "xml") {
		h.Set("Content-Type", n.Mime)
	}
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": n.Name}))
	h.Set("Content-Length", strconv.FormatInt(n.Size, 10))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	_, _ = io.Copy(w, body)
}

// folder draws a folder in the shared folder: the way back up to the
// shared folder, then its folders and files.
func (s *Site) folder(w http.ResponseWriter, r *http.Request, p *spaces.Publication, f *spaces.PubFolder, at string) {
	d, err := s.spaces.PublicFolder(r.Context(), p, f.LibraryID, at, 0, 0)
	if err != nil {
		if !isNotFound(err) {
			s.log.Warn("published folder", "err", err)
		}
		s.gone(w, r)
		return
	}
	v := s.frame(p, "files")
	// The same folder in the library (the app's ?path=).
	rest := "/libraries/" + strconv.FormatInt(f.LibraryID, 10)
	if d.Path != "/" {
		rest += "?path=" + url.QueryEscape(d.Path)
	}
	v.signIn(p, rest)
	v.Title, v.Heading = f.Title, f.Title
	if d.Path != f.Path {
		// Below the shared folder: the way back up, as the library's
		// own crumbs, the open folder last.
		v.Crumbs = append(v.Crumbs, navItem{Href: folderHref(p, f.LibraryID, f.Path), Title: f.Title})
		rel := strings.Split(strings.Trim(strings.TrimPrefix(d.Path, strings.TrimSuffix(f.Path, "/")), "/"), "/")
		for i, n := range rel {
			v.Crumbs = append(v.Crumbs, navItem{Href: folderHref(p, f.LibraryID, strings.TrimSuffix(f.Path, "/")+"/"+strings.Join(rel[:i+1], "/")),
				Title: n, Current: i == len(rel)-1})
		}
		v.Title = rel[len(rel)-1]
	}
	v.Rows = docRows(p, d)
	s.render(w, http.StatusOK, "folder", v)
}
