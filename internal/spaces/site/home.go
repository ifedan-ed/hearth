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
// blocks.tsx), on the server: text, pictures, quick links, dividers, and
// the live ones the link shows (news cards, a list's rows, a library's
// latest files). A live block with nothing to show is left out whole, so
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
		d := block{Kind: b.Kind, Title: b.Title, Span: max(1, min(b.Span, 3))}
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
			for _, n := range news {
				x := card{Href: pageHref(p, &n.Page), Title: n.Page.Title, Teaser: n.Teaser}
				if n.Picture != "" {
					x.Src = pageHref(p, &n.Page) + "/img/" + url.PathEscape(n.Picture)
				}
				if n.Page.PublishedAt != nil {
					x.Date = n.Page.PublishedAt.Format("2 Jan 2006")
				}
				d.Cards = append(d.Cards, x)
			}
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
			d.Title = l.Title
			for _, r := range l.Rows {
				x := row{Title: r.Title}
				if r.Date != nil {
					x.Date = r.Date.Format("2 Jan 2006")
					if r.Timed {
						x.Date = r.Date.Format("2 Jan 2006, 15:04")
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
		case "divider":
		default:
			continue
		}
		out = append(out, d)
	}
	return out
}

// docRows are a folder's items as rows: a folder opens its page, a file
// downloads.
func docRows(p *spaces.Publication, f spaces.Folder) []row {
	out := []row{}
	for _, d := range f.Items {
		x := row{Title: d.Name, Date: d.MTime.Format("2 Jan 2006"), Folder: d.IsDir}
		if d.IsDir {
			x.Href = folderHref(p, f.Library.ID, d.Path)
		} else {
			x.Href = fileHref(p, f.Library.ID, d.Path)
		}
		out = append(out, x)
	}
	return out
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
		s.gone(w)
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
		s.gone(w)
		return
	}
	defer body.Close()
	h := w.Header()
	// Always a download, in a sandbox, never sniffed: a visitor's file is
	// never a page of this server's origin.
	h.Set("Content-Type", "application/octet-stream")
	if n.Mime != "" && !strings.Contains(n.Mime, "html") && !strings.Contains(n.Mime, "svg") && !strings.Contains(n.Mime, "xml") {
		h.Set("Content-Type", n.Mime)
	}
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": n.Name}))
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
		s.gone(w)
		return
	}
	v := s.frame(p, -1)
	v.Title, v.Heading = f.Title, f.Title
	if d.Path != f.Path {
		// The crumbs from the shared folder down to this one's parent.
		v.Crumbs = append(v.Crumbs, navItem{Href: folderHref(p, f.LibraryID, f.Path), Title: f.Title})
		rel := strings.Split(strings.Trim(strings.TrimPrefix(d.Path, strings.TrimSuffix(f.Path, "/")), "/"), "/")
		for i, n := range rel[:len(rel)-1] {
			v.Crumbs = append(v.Crumbs, navItem{Href: folderHref(p, f.LibraryID, strings.TrimSuffix(f.Path, "/")+"/"+strings.Join(rel[:i+1], "/")), Title: n})
		}
		v.Heading = rel[len(rel)-1]
		v.Title = v.Heading
	}
	v.Rows = docRows(p, d)
	s.render(w, http.StatusOK, "folder", v)
}
