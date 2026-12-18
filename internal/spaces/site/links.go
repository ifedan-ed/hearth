package site

import (
	"net/url"
	"path"
	"strconv"
	"strings"

	"hearth/internal/publink"
	"hearth/internal/spaces"
)

// A page's writer links the space as its members reach it
// (/spaces/<slug>/wiki, /spaces/<slug>/libraries/<id>...): addresses
// behind the sign-in. On a public page each becomes the link's own
// address of the same thing (a page, the lists of pages and news, the
// wiki, the shared folder, an included table), when the link shows it, and is left out
// otherwise; links to the web and to mail stay as they are. Nothing a
// visitor can click leads to a sign-in.

// publicHref is where an address of a page's links leads on the link's
// pages (false: nowhere the link shows).
func publicHref(p *spaces.Publication, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "#") {
		return raw, true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto":
		return raw, true
	case "":
	default:
		return "", false
	}
	if u.Host != "" || !strings.HasPrefix(u.Path, "/") {
		// //host/... and paths relative to who knows where.
		return "", false
	}
	base := "/p/s/" + p.Token
	if u.Path == base || strings.HasPrefix(u.Path, base+"/") {
		return raw, true
	}
	rest, ok := strings.CutPrefix(u.Path, "/spaces/"+p.SpaceSlug)
	if !ok || rest != "" && !strings.HasPrefix(rest, "/") {
		return "", false
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	switch {
	case parts[0] == "":
		return base, true
	case parts[0] == "wiki":
		// A wiki page by id, else the wiki (a page's link: the first
		// wiki page it shows).
		if len(parts) > 1 {
			if pg := pageByID(p, parts[1]); pg != nil {
				return pageHref(p, pg), true
			}
		}
		if p.Kind != publink.KindPage {
			return sectionHref(p, "wiki"), true
		}
		for _, x := range p.Pages {
			if x.Kind == "wiki" {
				return pageHref(p, &x), true
			}
		}
	case parts[0] == "pages" && len(parts) > 1:
		if pg := pageByID(p, parts[1]); pg != nil {
			return pageHref(p, pg), true
		}
	case parts[0] == "pages" && p.Kind == publink.KindSpace:
		return sectionHref(p, "pages"), true
	case parts[0] == "news" && p.Kind == publink.KindSpace && p.News:
		return sectionHref(p, "news"), true
	case parts[0] == "news" || parts[0] == "pages":
		// No list of them on this link: its front.
		return base, true
	case parts[0] == "lists" && len(parts) > 1:
		// A table the link includes (never its form or one of its rows'
		// own pages: the table itself).
		if id, err := strconv.ParseInt(parts[1], 10, 64); err == nil && p.ListShown(id) {
			return tableHref(p, id), true
		}
	case parts[0] == "libraries" && len(parts) > 1:
		// The shared folder, or a folder in it the link names.
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if f := p.Shared(id); err == nil && f != nil {
			at := path.Clean("/" + strings.Trim(u.Query().Get("path"), "/"))
			if f.Path != "/" && at != f.Path && !strings.HasPrefix(at, f.Path+"/") {
				at = f.Path
			} else if name := u.Query().Get("file"); name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) {
				return fileHref(p, id, path.Join(at, name)) + "?view=1", true
			}
			return folderHref(p, id, at), true
		}
	}
	return "", false
}

func pageByID(p *spaces.Publication, s string) *spaces.PubPage {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return p.Page(id)
}

func pageHref(p *spaces.Publication, x *spaces.PubPage) string {
	return "/p/s/" + p.Token + "/" + url.PathEscape(x.Slug)
}

// libraryBase is where a library's folders and files are on the link's
// pages. "-" is never a page's address (addresses are letters and
// digits joined by dashes), so no page can hide it.
func libraryBase(p *spaces.Publication, lib int64) string {
	return "/p/s/" + p.Token + "/-/files/" + strconv.FormatInt(lib, 10)
}

// escapePath escapes each name of a library path.
func escapePath(path string) string {
	names := strings.Split(strings.Trim(path, "/"), "/")
	for i, n := range names {
		names[i] = url.PathEscape(n)
	}
	return strings.Join(names, "/")
}

// folderHref is a folder's page (path "" or "/" for the library's top);
// a folder's address ends in a slash, a file's does not.
func folderHref(p *spaces.Publication, lib int64, path string) string {
	e := escapePath(path)
	if e == "" {
		return libraryBase(p, lib) + "/"
	}
	return libraryBase(p, lib) + "/" + e + "/"
}

// fileHref downloads a file.
func fileHref(p *spaces.Publication, lib int64, path string) string {
	return libraryBase(p, lib) + "/" + escapePath(path)
}
