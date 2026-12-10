package site

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"hearth/internal/publink"
	"hearth/internal/spaces"
)

// The frame of a published space, as the app's space
// (web/src/screens/spaces/SpacesScreen.tsx, SpaceNav and SpaceHeader):
// the navigation with the space's mark and name, Home, then Files, Pages
// and Tables with what the link includes, and the header with the mark,
// the name, the kind and the search. Nothing a visitor cannot use is in
// it: no Forms, Members, Links, Contents, Settings or All spaces, and no
// row for a part the link leaves out. Sign in (signIn) leads members to
// the same place in the space itself.
//
// A wiki's or a page's link has no navigation: its pages are the wiki's
// tree beside the page.

// navGroup is a group of the navigation under its caption ("" for the
// rows above the first caption).
type navGroup struct {
	Caption string
	Rows    []navRow
}

// navRow is a row of the navigation; Icon is one of the app's icons.
type navRow struct {
	Href, Name, Icon string
	Active           bool
}

// overview is a section of a space's overview: links to its parts.
type overview struct {
	Title string
	Rows  []row
}

// The app's icon and word for each kind of page (SpaceSearch.tsx).
var (
	kindIcon = map[string]string{"page": "pageEdit", "news": "news", "wiki": "wiki"}
	kindName = map[string]string{"page": "Page", "news": "News", "wiki": "Wiki"}
)

// The lists' addresses; "-" is never a page's address (links.go).
func sectionHref(p *spaces.Publication, section string) string {
	return "/p/s/" + p.Token + "/-/" + section
}

func tableHref(p *spaces.Publication, id int64) string {
	return sectionHref(p, "tables/"+strconv.FormatInt(id, 10))
}

// frame is the parts every page of a link has: its address, stylesheet,
// header and navigation. at names the open row: home, page, news, wiki,
// files, a table ("table:<id>"), or "" for none (a search).
func (s *Site) frame(p *spaces.Publication, at string) view {
	v := view{Base: "/p/s/" + p.Token, CSS: sectionHref(p, stylesName), Name: p.Title}
	if p.Kind != publink.KindSpace {
		v.Logo = initial(v.Name)
		return v
	}
	v.Name, v.Logo, v.Sub = p.SpaceTitle, initial(p.SpaceTitle), "Space"
	v.signIn(p, "")
	if p.SpaceKind == "team" {
		v.Sub = "Team space"
	}
	v.Nav = []navGroup{{Rows: []navRow{{Href: v.Base, Name: "Home", Icon: "home", Active: at == "home"}}}}
	if f := p.Folder; f != nil {
		v.Nav = append(v.Nav, navGroup{Caption: "Files", Rows: []navRow{
			{Href: folderHref(p, f.LibraryID, f.Path), Name: f.Title, Icon: "library", Active: at == "files"}}})
	}
	pages := navGroup{Caption: "Pages", Rows: []navRow{{Href: sectionHref(p, "pages"), Name: "Pages", Icon: "pageEdit", Active: at == "page"}}}
	if p.News {
		pages.Rows = append(pages.Rows, navRow{Href: sectionHref(p, "news"), Name: "News", Icon: "news", Active: at == "news"})
	}
	pages.Rows = append(pages.Rows, navRow{Href: sectionHref(p, "wiki"), Name: "Wiki", Icon: "wiki", Active: at == "wiki"})
	v.Nav = append(v.Nav, pages)
	if len(p.Lists) > 0 {
		g := navGroup{Caption: "Tables"}
		for _, l := range p.Lists {
			g.Rows = append(g.Rows, navRow{Href: tableHref(p, l.ID), Name: l.Title, Icon: "table", Active: at == "table:"+strconv.FormatInt(l.ID, 10)})
		}
		v.Nav = append(v.Nav, g)
	}
	return v
}

// signIn points Sign in at a place in the space itself (rest: the
// app's path under the space, "" for its home): the app asks who one is
// there and stays at that address. A space's link only.
func (v *view) signIn(p *spaces.Publication, rest string) {
	if p.Kind == publink.KindSpace {
		v.SignIn = "/spaces/" + p.SpaceSlug + rest
	}
}

// initial is a name's first letter, the space's mark.
func initial(name string) string {
	r, _ := utf8.DecodeRuneInString(strings.TrimSpace(name))
	if r == utf8.RuneError {
		return ""
	}
	return strings.ToUpper(string(r))
}

// treeNode is a wiki page in the tree with the pages under it.
type treeNode struct {
	navItem
	Kids []treeNode
}

// wikiItems are the link's wiki pages in the tree's order, current
// marked.
func (s *Site) wikiItems(p *spaces.Publication, current int64) []navItem {
	out := []navItem{}
	for _, x := range p.Pages {
		if x.Kind == "wiki" {
			out = append(out, s.item(p, x, current))
		}
	}
	return out
}

// tree nests pages listed parents first with their depths.
func tree(items []navItem) []treeNode {
	var build func(depth int) []treeNode
	i := 0
	build = func(depth int) []treeNode {
		out := []treeNode{}
		for i < len(items) && items[i].Depth >= depth {
			n := treeNode{navItem: items[i]}
			i++
			if i < len(items) && items[i].Depth > n.Depth {
				n.Kids = build(n.Depth + 1)
			}
			out = append(out, n)
		}
		return out
	}
	if len(items) == 0 {
		return nil
	}
	return build(items[0].Depth)
}

// serveSection is one of a space's lists (pages, news, the wiki), or the
// stylesheet.
func (s *Site) serveSection(w http.ResponseWriter, r *http.Request) {
	section := r.PathValue("section")
	if section == stylesName {
		// The app's styles, no secret: served without opening the link,
		// so the password page has them too.
		h := w.Header()
		h.Set("Content-Type", "text/css; charset=utf-8")
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		_, _ = w.Write([]byte(styles))
		return
	}
	p := s.open(w, r)
	if p == nil {
		return
	}
	switch {
	case section == "wiki" && p.Kind != publink.KindPage:
		s.wiki(w, r, p)
	case section == "pages" && p.Kind == publink.KindSpace:
		s.pages(w, p)
	case section == "news" && p.Kind == publink.KindSpace && p.News:
		s.news(w, r, p)
	default:
		s.gone(w, r)
	}
}

// wiki opens the wiki at its first page; with no page, it says so.
func (s *Site) wiki(w http.ResponseWriter, r *http.Request, p *spaces.Publication) {
	for _, x := range p.Pages {
		if x.Kind == "wiki" {
			s.page(w, r, p, x.ID)
			return
		}
	}
	v := s.frame(p, "wiki")
	v.signIn(p, "/wiki")
	v.Title, v.Heading = "Wiki", "Wiki"
	s.render(w, http.StatusOK, "wiki", v)
}

// pages lists a space's pages by title, the home first, with the day
// each was published.
func (s *Site) pages(w http.ResponseWriter, p *spaces.Publication) {
	v := s.frame(p, "page")
	v.signIn(p, "/pages")
	v.Title, v.Heading = "Pages", "Pages"
	for _, x := range p.Pages {
		if x.Kind != "page" {
			continue
		}
		row := row{Href: pageHref(p, &x), Title: x.Title, Icon: "pageEdit", Home: x.ID == p.Front}
		if x.ID == p.Front {
			row.Href = v.Base
		}
		if x.PublishedAt != nil {
			row.Date = x.PublishedAt.Format("2 Jan 2006")
		}
		v.Rows = append(v.Rows, row)
	}
	s.render(w, http.StatusOK, "pages", v)
}

// news lists a space's news posts as cards, newest first.
func (s *Site) news(w http.ResponseWriter, r *http.Request, p *spaces.Publication) {
	v := s.frame(p, "news")
	v.signIn(p, "/news")
	v.Title, v.Heading = "News", "News"
	news, err := s.spaces.PublicNews(r.Context(), p, 50)
	if err != nil {
		s.log.Warn("published news", "err", err)
		s.gone(w, r)
		return
	}
	v.Cards = cards(p, news)
	s.render(w, http.StatusOK, "news", v)
}

// serveTable is a table the link includes, as a plain table.
func (s *Site) serveTable(w http.ResponseWriter, r *http.Request) {
	p := s.open(w, r)
	if p == nil {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || !p.ListShown(id) {
		s.gone(w, r)
		return
	}
	t, err := s.spaces.PublicTable(r.Context(), p, id)
	if err != nil {
		if !isNotFound(err) {
			s.log.Warn("published table", "err", err)
		}
		s.gone(w, r)
		return
	}
	v := s.frame(p, "table:"+strconv.FormatInt(id, 10))
	v.signIn(p, "/lists/"+strconv.FormatInt(id, 10))
	v.Title, v.Heading, v.Description, v.Table = t.Title, t.Title, t.Description, &t
	s.render(w, http.StatusOK, "table", v)
}

// overview is the front of a space with no home page, as the app's
// (Overview.tsx): its description, then what the link includes as short
// lists of links.
func (s *Site) overview(w http.ResponseWriter, _ *http.Request, p *spaces.Publication) {
	v := s.frame(p, "home")
	v.Title, v.Heading, v.Description = p.Title, p.Title, p.Description
	if f := p.Folder; f != nil {
		v.Overview = append(v.Overview, overview{Title: "Files", Rows: []row{{Href: folderHref(p, f.LibraryID, f.Path), Title: f.Title, Icon: "library"}}})
	}
	pages := overview{Title: "Pages"}
	for _, x := range p.Pages {
		row := row{Href: pageHref(p, &x), Title: x.Title, Icon: kindIcon[x.Kind]}
		if x.PublishedAt != nil {
			row.Date = x.PublishedAt.Format("2 Jan 2006")
		}
		pages.Rows = append(pages.Rows, row)
	}
	if len(pages.Rows) > 0 {
		v.Overview = append(v.Overview, pages)
	}
	if len(p.Lists) > 0 {
		tables := overview{Title: "Tables"}
		for _, l := range p.Lists {
			tables.Rows = append(tables.Rows, row{Href: tableHref(p, l.ID), Title: l.Title, Icon: "table"})
		}
		v.Overview = append(v.Overview, tables)
	}
	s.render(w, http.StatusOK, "overview", v)
}
