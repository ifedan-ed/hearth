// Package site serves spaces published to the web (internal/spaces
// publish.go) at /p/s/<token>: the space as its members see it, drawn by
// the server for anyone holding the link. The same frame as the app's
// space (frame.go): its navigation with what the link includes, its
// header with the search, and each screen laid out as the app's (a page
// and its blocks, the lists of pages and news, the wiki's tree beside
// its page, a library's folder, a table). No sign-in, no web app and no
// script: one response per page and one stylesheet, readable on a phone
// from the first paint.
//
// The look is the app's own, not a copy: app.css is lifted from the
// app's stylesheets and icons.json from its icons by
// web/scripts/public-site.mjs (its --check runs with the web build and
// lint), and site.html uses the app's class names. site.css holds only
// what the app does with script (the navigation's toggle) and the two
// pages outside the frame (the password, a link that does not work).
//
// The page's policy is its own (default-src 'none': only the link's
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
//	GET  /p/s/<token>/-/pages         a space's pages, listed
//	GET  /p/s/<token>/-/news          its news, as cards (where included)
//	GET  /p/s/<token>/-/wiki          the wiki, at its first page
//	GET  /p/s/<token>/-/tables/<id>   a table the link includes
//	GET  /p/s/<token>/-/files/<lib>/<folder>/   a library's folder (files shown)
//	GET  /p/s/<token>/-/files/<lib>/<file>      a library's file, downloaded
//	GET  /p/s/<token>/-/site.<hash>.css         the stylesheet, kept by the browser
//	POST /p/s/<token>                 the password, remembered by a cookie
//
// Every address on a page is one of the link's own (links.go), but one:
// Sign in on a space's link, which leads to the same place in the space
// itself. What the link does not include answers as a link that does
// not work.
package site

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/publink"
	"hearth/internal/spaces"
)

//go:embed site.html
var siteHTML string

// appCSS is the app's rules for the classes the pages use, and iconsJSON
// its icons' paths (both made by web/scripts/public-site.mjs); siteCSS
// is this package's own small part.
//
//go:embed app.css
var appCSS string

//go:embed site.css
var siteCSS string

//go:embed icons.json
var iconsJSON []byte

// icons are the app's icon paths by name.
var icons = func() map[string]string {
	m := map[string]string{}
	if err := json.Unmarshal(iconsJSON, &m); err != nil {
		panic("site: icons.json: " + err.Error())
	}
	return m
}()

// icon draws one of the app's icons as the app does (ui/icons.tsx): an
// inline path in the text's colour.
func icon(name string, size int) template.HTML {
	n := strconv.Itoa(size)
	return template.HTML(`<svg width="` + n + `" height="` + n + `" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" class="icon"><path d="` +
		template.HTMLEscapeString(icons[name]) + `"/></svg>`)
}

var tmpl = template.Must(template.New("site").Funcs(template.FuncMap{"icon": icon}).Parse(siteHTML))

// The stylesheet is one file named by its content, so a browser keeps
// it for good and a release with new styles is a new address.
var (
	styles     = appCSS + siteCSS
	stylesName = func() string {
		sum := sha256.Sum256([]byte(styles))
		return "site." + hex.EncodeToString(sum[:6]) + ".css"
	}()
)

// policy allows the link's stylesheet, pictures from this server and the
// stylesheet's own (a ticked box's tick), and the password form; nothing else (no script, no inline style).
const policy = "default-src 'none'; style-src 'self'; img-src 'self' data:; " +
	"form-action 'self'; base-uri 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'"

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
	mux.HandleFunc("GET /p/s/{token}/-/{section}", s.serveSection)
	mux.HandleFunc("GET /p/s/{token}/-/tables/{id}", s.serveTable)
	mux.HandleFunc("GET /p/s/{token}/-/files/{lib}/{path...}", s.serveFiles)
}

// navItem is a link to a page: in the wiki's tree, a page's subpages
// and backlinks, the lists. Icon is the page's emoji.
type navItem struct {
	Href, Title, Icon string
	Depth             int
	Current           bool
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
	// Label names the block's section for screen readers.
	Label string
	Links []navItem
	// news: the cards; list and library: the rows, and where the whole
	// table or folder is (More).
	Cards []card
	Rows  []row
	More  string
}

// card is a news post as a card.
type card struct {
	Href, Src, Title, Teaser, Date string
}

// row is a row of a list or library block, a folder's listing or the
// overview: Icon is one of the app's icons, File a file to download,
// Home the space's home page in the list of pages.
type row struct {
	Href, Title, Date, Size, Icon string
	Folder, File, Home            bool
	Download                      string
}

// view is what the template draws; each page uses its part.
type view struct {
	// CSS is the stylesheet's address, Base the link's.
	CSS, Base string
	Title     string
	// The frame (frame.go): the header's name, mark and kind, and the
	// navigation (none for a wiki's or a page's link).
	Name, Logo, Sub string
	Nav             []navGroup
	// SignIn is where Sign in leads: the same place in the space itself
	// ("" on a wiki's or a page's link, which name no space).
	SignIn string
	// A screen's head. Quiet: the title for screen readers only (the
	// space's home, whose name the header says).
	Heading, Icon, Badge, Meta string
	Quiet                      bool
	Description                string
	// A page: its blocks.
	Blocks []block
	// The wiki: its tree, the page's subpages and the pages linking to it.
	Tree             []treeNode
	Children, Linked []navItem
	// A library's folder: where it is, and its rows; the lists of pages
	// and news; a table; the overview's sections.
	Crumbs   []navItem
	Rows     []row
	Cards    []card
	Table    *spaces.PubTable
	Overview []overview
	// Search.
	Query string
	Hits  []hit
	// The password form (Wrong after a wrong one); Message: a link that
	// does not work.
	Wrong   string
	Message string
}

type hit struct {
	Item    navItem
	Icon    string
	Where   string
	Snippet string
}

func (s *Site) render(w http.ResponseWriter, status int, name string, v view) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", policy)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(status)
	if err := tmpl.ExecuteTemplate(w, name, v); err != nil {
		s.log.Warn("published space page", "page", name, "err", err)
	}
}

// outside is the view of a page outside the frame (the password, a
// link that does not work), which still needs the link's stylesheet.
func outside(token, title string) view {
	return view{Title: title, Base: "/p/s/" + token, CSS: "/p/s/" + token + "/-/" + stylesName}
}

// gone answers a link that does not work, for any reason, alike.
func (s *Site) gone(w http.ResponseWriter, r *http.Request) {
	v := outside(r.PathValue("token"), "Not available")
	v.Message = "This link does not work"
	s.render(w, http.StatusNotFound, "message", v)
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
		s.render(w, http.StatusOK, "password", outside(token, "Password"))
		return nil
	case err != nil:
		if !isNotFound(err) {
			s.log.Warn("published space", "err", err)
		}
		s.gone(w, r)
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
			v := outside(token, "Password")
			v.Wrong = f.Message
			s.render(w, f.Status, "password", v)
			return
		}
		s.gone(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: publink.CookieName(token), Value: value, Path: "/p/s/" + token, HttpOnly: true,
		Secure: s.secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/p/s/"+token, http.StatusSeeOther)
}

// serveFront is the link's front page, its overview, or a search.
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
	// A wiki's link opens at its first page, as the app's Wiki does.
	if p.Kind == publink.KindWiki {
		s.wiki(w, r, p)
		return
	}
	s.overview(w, r, p)
}

func (s *Site) servePage(w http.ResponseWriter, r *http.Request) {
	p := s.open(w, r)
	if p == nil {
		return
	}
	pg := p.BySlug(r.PathValue("slug"))
	if pg == nil {
		s.gone(w, r)
		return
	}
	s.page(w, r, p, pg.ID)
}

// page draws one shown page: a wiki page beside the wiki's tree, any
// other as its blocks.
func (s *Site) page(w http.ResponseWriter, r *http.Request, p *spaces.Publication, id int64) {
	c, err := s.spaces.PublicationContent(r.Context(), p, id)
	if err != nil {
		if !isNotFound(err) {
			s.log.Warn("published page", "err", err)
		}
		s.gone(w, r)
		return
	}
	at := c.Page.Kind
	if p.Kind == publink.KindSpace && id == p.Front {
		at = "home"
	}
	v := s.frame(p, at)
	v.Title, v.Heading = c.Page.Title, c.Page.Title
	if c.Page.PublishedAt != nil {
		v.Meta = c.Page.PublishedAt.Format("2 January 2006")
	}
	v.Blocks = s.blocks(r.Context(), p, c)
	switch {
	case at == "home":
	case c.Page.Kind == "wiki":
		v.signIn(p, "/wiki/"+strconv.FormatInt(id, 10))
	default:
		v.signIn(p, "/pages/"+strconv.FormatInt(id, 10))
	}
	if c.Page.Kind == "wiki" {
		v.Icon = c.Page.Icon
		v.Tree = tree(s.wikiItems(p, id))
		for _, x := range c.Children {
			v.Children = append(v.Children, s.item(p, x, 0))
		}
		for _, x := range c.Backlinks {
			v.Linked = append(v.Linked, s.item(p, x, 0))
		}
		s.render(w, http.StatusOK, "wiki", v)
		return
	}
	switch {
	case at == "home":
		// The home reads as the space itself: no "Home" title or date
		// over it, as in the space.
		v.Quiet, v.Meta, v.Title, v.Heading = true, "", p.SpaceTitle, p.SpaceTitle
	case p.Kind == publink.KindPage:
		// A page's link: the header says the page's name already.
		v.Quiet = true
	case c.Page.Kind == "news":
		v.Badge = "News"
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
	return navItem{Href: pageHref(p, &x), Title: x.Title, Icon: x.Icon, Depth: x.Depth, Current: x.ID == current}
}

// search lists the link's pages holding the words, as the space's own
// search screen: the field, then each hit with its kind and its words.
func (s *Site) search(w http.ResponseWriter, r *http.Request, p *spaces.Publication, words string) {
	v := s.frame(p, "")
	v.Title, v.Heading, v.Query = "Search", "Search", strings.TrimSpace(words)
	if v.Query != "" {
		v.Heading = "Results for \u201c" + v.Query + "\u201d"
	}
	hits, err := s.spaces.SearchPublication(r.Context(), p, words)
	if err != nil {
		s.log.Warn("published space search", "err", err)
		s.gone(w, r)
		return
	}
	for _, h := range hits {
		v.Hits = append(v.Hits, hit{Item: s.item(p, h.Page, 0), Icon: kindIcon[h.Page.Kind], Where: kindName[h.Page.Kind], Snippet: plainWords(h.Snippet)})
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
		s.gone(w, r)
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
