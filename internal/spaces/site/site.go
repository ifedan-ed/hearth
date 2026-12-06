// Package site serves spaces published to the web (internal/spaces
// publish.go) at /p/s/<token>: the published pages as plain HTML, with
// the link's navigation and a search of its pages, for anyone holding the
// link. No sign-in, no web app and no script: one response per page,
// the stylesheet inlined, readable on a phone from the first paint.
//
// The page's policy is its own (default-src 'none': only the inlined
// stylesheet, the space's pictures from this server and nothing else),
// no Referer leaves the page (the address is the secret), and search
// engines are asked not to list it. Everything shown is chosen by
// internal/spaces from the pages as they are now: this package only
// draws it.
//
// Addresses, under the link's own /p/s/<token>:
//
//	GET  /p/s/<token>                 the front: the link's page, or its contents
//	GET  /p/s/<token>?q=words         search in the link's pages
//	GET  /p/s/<token>/<slug>          a page
//	GET  /p/s/<token>/<slug>/img/<id> a picture block's picture
//	GET  /p/s/<token>/-/files/<lib>/<folder>/   a library's folder (files shown)
//	GET  /p/s/<token>/-/files/<lib>/<file>      a library's file, downloaded
//	POST /p/s/<token>                 the password, remembered by a cookie
//
// A page is laid out as the space's own (home.go): its blocks in thirds
// of the row, the home without its "Home" title, news as cards with
// their pictures, a list's rows and a library's latest files where the
// link shows them; every address on it is one of the link's own
// (links.go).
package site

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/publink"
	"hearth/internal/spaces"
)

//go:embed site.html
var siteHTML string

//go:embed site.css
var siteCSS string

var tmpl = template.Must(template.New("site").Parse(siteHTML))

// policy allows the inlined stylesheet by its hash, pictures from this
// server, and the password form; nothing else.
var policy = func() string {
	sum := sha256.Sum256([]byte(siteCSS))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; img-src 'self'; " +
		"form-action 'self'; base-uri 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'"
}()

// Site serves published spaces.
type Site struct {
	spaces *spaces.Service
	log    *slog.Logger
	secure bool
}

// New makes the Site; secure marks its cookie Secure (an https origin).
func New(s *spaces.Service, log *slog.Logger, secure bool) *Site {
	return &Site{spaces: s, log: log, secure: secure}
}

// Mount adds the addresses to the server's mux.
func (s *Site) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /p/s/{token}", s.serveFront)
	mux.HandleFunc("POST /p/s/{token}", s.serveUnlock)
	mux.HandleFunc("GET /p/s/{token}/{slug}", s.servePage)
	mux.HandleFunc("GET /p/s/{token}/{slug}/img/{block}", s.servePicture)
	mux.HandleFunc("GET /p/s/{token}/-/files/{lib}/{path...}", s.serveFiles)
}

// navItem is a link in the navigation or a list of pages.
type navItem struct {
	Href, Title, Icon string
	Depth             int
	Current           bool
}

// section is a heading of the navigation and its pages.
type section struct {
	Name  string
	Items []navItem
}

// block is a page's block as drawn: Span is its thirds of the row.
type block struct {
	Kind    string
	Span    int
	HTML    template.HTML
	Src     string
	Alt     string
	Caption string
	Title   string
	Links   []navItem
	// news: the cards; list and library: the rows, and where the
	// library's whole folder is (More).
	Cards []card
	Rows  []row
	More  string
}

// card is a news post as a card.
type card struct {
	Href, Src, Title, Teaser, Date string
}

// row is a row of a list or library block (Href "" for a list's row).
type row struct {
	Href, Title, Date string
	Folder            bool
}

// view is what the template draws; each page uses its part.
type view struct {
	CSS       template.CSS
	Base      string
	SiteTitle string
	Title     string
	Sections  []section
	// A page. Quiet: the space's home, which reads as the space itself
	// (its title for screen readers only, no date), as in the space.
	Icon, Heading, Meta string
	Quiet               bool
	Blocks              []block
	// A library's folder: where it is, and its rows.
	Crumbs           []navItem
	Rows             []row
	Children, Linked []navItem
	// The contents (no front page).
	Contents    bool
	Description string
	// Search.
	Searched bool
	Query    string
	Hits     []hit
	// The password form; Wrong after a wrong one.
	Password bool
	Wrong    string
	// Message: a link that does not work.
	Message string
}

type hit struct {
	Item    navItem
	Snippet string
}

func (s *Site) render(w http.ResponseWriter, status int, name string, v view) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", policy)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	v.CSS = template.CSS(siteCSS)
	w.WriteHeader(status)
	if err := tmpl.ExecuteTemplate(w, name, v); err != nil {
		s.log.Warn("published space page", "page", name, "err", err)
	}
}

// gone answers a link that does not work, for any reason, alike.
func (s *Site) gone(w http.ResponseWriter) {
	s.render(w, http.StatusNotFound, "message", view{Title: "Not available", Message: "This link does not work"})
}

// open opens the request's link; it has answered (and returns nil) when
// the link is gone or needs its password.
func (s *Site) open(w http.ResponseWriter, r *http.Request) *spaces.Publication {
	token := r.PathValue("token")
	cookie := ""
	if c, err := r.Cookie(publink.CookieName(token)); err == nil {
		cookie = c.Value
	}
	p, err := s.spaces.OpenPublication(r.Context(), token, cookie)
	switch {
	case errors.Is(err, spaces.ErrLinkPassword):
		s.render(w, http.StatusOK, "password", view{Title: "Password", Base: "/p/s/" + token, Password: true})
		return nil
	case err != nil:
		if !isNotFound(err) {
			s.log.Warn("published space", "err", err)
		}
		s.gone(w)
		return nil
	}
	return p
}

func isNotFound(err error) bool {
	f, ok := fault.As(err)
	return ok && f.Status == http.StatusNotFound
}

// serveUnlock checks the password and remembers it for the link's pages.
func (s *Site) serveUnlock(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	pw := r.PostFormValue("password")
	ip, _ := netip.ParseAddr(audit.OriginOf(r.Context()).IP)
	value, err := s.spaces.UnlockPublication(r.Context(), ip, token, pw)
	if err != nil {
		if f, ok := fault.As(err); ok && f.Status != http.StatusNotFound {
			s.render(w, f.Status, "password", view{Title: "Password", Base: "/p/s/" + token, Password: true, Wrong: f.Message})
			return
		}
		s.gone(w)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: publink.CookieName(token), Value: value, Path: "/p/s/" + token, HttpOnly: true,
		Secure: s.secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/p/s/"+token, http.StatusSeeOther)
}

// serveFront is the link's front page, its contents, or a search.
func (s *Site) serveFront(w http.ResponseWriter, r *http.Request) {
	p := s.open(w, r)
	if p == nil {
		return
	}
	if q := r.URL.Query(); q.Has("q") {
		s.search(w, r, p, q.Get("q"))
		return
	}
	if p.Front != 0 {
		s.page(w, r, p, p.Front)
		return
	}
	// A wiki's link opens at its first page, as Collectives' landing page:
	// a list of the pages beside the same list in the navigation said
	// nothing new.
	if p.Kind == "wiki" && len(p.Pages) > 0 {
		s.page(w, r, p, p.Pages[0].ID)
		return
	}
	v := s.frame(p, 0)
	v.Title, v.Heading, v.Contents, v.Description = p.Title, p.Title, true, p.Description
	if p.Kind != "space" {
		v.Description = ""
	}
	s.render(w, http.StatusOK, "contents", v)
}

func (s *Site) servePage(w http.ResponseWriter, r *http.Request) {
	p := s.open(w, r)
	if p == nil {
		return
	}
	pg := p.BySlug(r.PathValue("slug"))
	if pg == nil {
		s.gone(w)
		return
	}
	s.page(w, r, p, pg.ID)
}

// page draws one shown page.
func (s *Site) page(w http.ResponseWriter, r *http.Request, p *spaces.Publication, id int64) {
	c, err := s.spaces.PublicationContent(r.Context(), p, id)
	if err != nil {
		if !isNotFound(err) {
			s.log.Warn("published page", "err", err)
		}
		s.gone(w)
		return
	}
	v := s.frame(p, id)
	v.Title, v.Icon, v.Heading = c.Page.Title, c.Page.Icon, c.Page.Title
	if c.Page.PublishedAt != nil {
		v.Meta = c.Page.PublishedAt.Format("2 January 2006")
	}
	if p.Kind == "space" && id == p.Front {
		v.Quiet, v.Meta, v.Title, v.Heading = true, "", p.SpaceTitle, p.SpaceTitle
	}
	v.Blocks = s.blocks(r.Context(), p, c)
	for _, x := range c.Children {
		v.Children = append(v.Children, s.item(p, x, 0))
	}
	for _, x := range c.Backlinks {
		v.Linked = append(v.Linked, s.item(p, x, 0))
	}
	s.render(w, http.StatusOK, "page", v)
}

// wikiResolver opens a [[Title]] link at the shown wiki page of that
// title; "" for one the link does not show.
func wikiResolver(p *spaces.Publication) func(string) string {
	byTitle := map[string]string{}
	for _, x := range p.Pages {
		if x.Kind == "wiki" {
			if _, ok := byTitle[strings.ToLower(x.Title)]; !ok {
				byTitle[strings.ToLower(x.Title)] = "/p/s/" + p.Token + "/" + url.PathEscape(x.Slug)
			}
		}
	}
	return func(t string) string { return byTitle[strings.ToLower(t)] }
}

func (s *Site) item(p *spaces.Publication, x spaces.PubPage, current int64) navItem {
	// The stylesheet indents six levels; deeper pages sit at the sixth.
	return navItem{Href: "/p/s/" + p.Token + "/" + url.PathEscape(x.Slug), Title: x.Title, Icon: x.Icon, Depth: min(x.Depth, 6), Current: x.ID == current}
}

// frame is the parts every page of a link has: its title, its address
// and its navigation, in sections (a space's pages, news and wiki).
func (s *Site) frame(p *spaces.Publication, current int64) view {
	v := view{Base: "/p/s/" + p.Token, SiteTitle: p.Title}
	if p.Kind == "space" {
		v.SiteTitle = p.SpaceTitle
	}
	names := map[string]string{"page": "Pages", "news": "News", "wiki": "Wiki"}
	for _, x := range p.Pages {
		name := ""
		if p.Kind == "space" {
			name = names[x.Kind]
		}
		if len(v.Sections) == 0 || v.Sections[len(v.Sections)-1].Name != name {
			v.Sections = append(v.Sections, section{Name: name})
		}
		sec := &v.Sections[len(v.Sections)-1]
		sec.Items = append(sec.Items, s.item(p, x, current))
	}
	// The shared folder, where the link includes one (current below
	// zero: a folder page, which no page's id is).
	if f := p.Folder; f != nil {
		v.Sections = append(v.Sections, section{Name: "Files",
			Items: []navItem{{Href: folderHref(p, f.LibraryID, f.Path), Title: f.Title, Current: current < 0}}})
	}
	return v
}

// search lists the link's pages holding the words.
func (s *Site) search(w http.ResponseWriter, r *http.Request, p *spaces.Publication, words string) {
	v := s.frame(p, 0)
	v.Title, v.Heading, v.Searched, v.Query = "Search", "Search", true, words
	hits, err := s.spaces.SearchPublication(r.Context(), p, words)
	if err != nil {
		s.log.Warn("published space search", "err", err)
		s.gone(w)
		return
	}
	for _, h := range hits {
		v.Hits = append(v.Hits, hit{Item: s.item(p, h.Page, 0), Snippet: plainWords(h.Snippet)})
	}
	s.render(w, http.StatusOK, "search", v)
}

// mdMarks are the Markdown marks a search snippet leaves out: the
// published text is the page's Markdown, and "## Plots" read as noise.
var mdMarks = strings.NewReplacer("## ", "", "# ", "", "### ", "", "**", "", "__", "", "`", "", "[[", "", "]]", "", "- [ ] ", "", "- [x] ", "", "| ", "", " |", "")

// plainWords is a snippet as words: marks out, lines run together.
func plainWords(s string) string {
	return strings.Join(strings.Fields(mdMarks.Replace(s)), " ")
}

// rasters are the picture types sent (previews are these): never SVG,
// which could carry script.
var rasters = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/avif": true, "image/gif": true}

// servePicture sends a picture block's picture, as a preview.
func (s *Site) servePicture(w http.ResponseWriter, r *http.Request) {
	p := s.open(w, r)
	if p == nil {
		return
	}
	pg := p.BySlug(r.PathValue("slug"))
	if pg == nil {
		s.gone(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	data, mime, err := s.spaces.PublicPicture(ctx, p, pg.ID, r.PathValue("block"), 1600)
	if err != nil || !rasters[mime] {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Cache-Control", "private, max-age=300")
	h.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(data)
}
