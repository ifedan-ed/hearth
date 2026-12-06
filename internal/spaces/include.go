package spaces

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/publink"
)

// What a whole space's public link includes beyond its pages and wiki,
// as its manager chose in the Publish dialog (docs/manual/spaces.md,
// "Publishing to the web"):
//
//   - news: the news posts, in the navigation and as the home's cards
//     (on unless turned off);
//   - one folder of one of the space's libraries (off unless chosen):
//     listed and downloadable, read-only, nothing outside it;
//   - the tables the space's home shows, one by one (off unless chosen).
//
// It is kept on the link (public_links.shows, a text array) as words:
// "news", "files:<library id>:<folder>", "list:<table id>". A link made
// by a release before this one holds the column's default, {news}: what
// it showed then. The choice is checked when made and again at every
// opening (a library or table that has since got permissions of its own
// shows nothing), so nothing beyond what readers of the space see leaks.

// Include is what a whole space's link shows beyond its pages and wiki.
type Include struct {
	News bool `json:"news"`
	// Files: the shared folder (nil: no files).
	Files *IncludeFolder `json:"files,omitempty"`
	// Lists: the home's tables shown, by id.
	Lists []int64 `json:"lists" required:"false"`
}

// IncludeFolder is a link's shared folder: a library and a folder in it
// ("/" for the whole library).
type IncludeFolder struct {
	LibraryID int64  `json:"libraryId"`
	Path      string `json:"path" maxLength:"1024"`
}

// IncludeOf reads a link's stored words (unknown words are left out, so
// a word a later release adds shows nothing here).
func IncludeOf(words []string) Include {
	in := Include{Lists: []int64{}}
	for _, w := range words {
		switch {
		case w == "news":
			in.News = true
		case strings.HasPrefix(w, "files:"):
			id, folder, ok := strings.Cut(strings.TrimPrefix(w, "files:"), ":")
			if n, err := strconv.ParseInt(id, 10, 64); ok && err == nil && in.Files == nil {
				in.Files = &IncludeFolder{LibraryID: n, Path: folder}
			}
		case strings.HasPrefix(w, "list:"):
			if n, err := strconv.ParseInt(strings.TrimPrefix(w, "list:"), 10, 64); err == nil && !slices.Contains(in.Lists, n) {
				in.Lists = append(in.Lists, n)
			}
		}
	}
	return in
}

// words is the choice as stored.
func (in Include) words() []string {
	out := []string{}
	if in.News {
		out = append(out, "news")
	}
	if in.Files != nil {
		out = append(out, "files:"+strconv.FormatInt(in.Files.LibraryID, 10)+":"+in.Files.Path)
	}
	for _, id := range in.Lists {
		out = append(out, "list:"+strconv.FormatInt(id, 10))
	}
	return out
}

// cleanFolder is a folder's path as kept: "/" and names, no "." or "..".
func cleanFolder(p string) string {
	return path.Clean("/" + strings.Trim(p, "/"))
}

// within says whether a library path is the folder or under it.
func within(folder, p string) bool {
	return folder == "/" || p == folder || strings.HasPrefix(p, folder+"/")
}

// LinkPart is a library or a table a link may include.
type LinkPart struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// LinkParts is what a space's link may include: the libraries that use
// the space's permissions, and the tables its home shows that do (and
// whose people see every row).
type LinkParts struct {
	Libraries []LinkPart `json:"libraries"`
	Lists     []LinkPart `json:"lists"`
}

// PublicLinkParts answers the Publish dialog (one who may publish the
// space).
func (s *Service) PublicLinkParts(ctx context.Context, actor Actor, spaceID int64) (LinkParts, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return LinkParts{}, err
	}
	if !mayPublish(a, nil) {
		return LinkParts{}, fault.Forbidden
	}
	return s.linkParts(ctx, q, a.space)
}

func (s *Service) linkParts(ctx context.Context, q *store.Queries, space store.Space) (LinkParts, error) {
	out := LinkParts{Libraries: []LinkPart{}, Lists: []LinkPart{}}
	libs, err := q.ListLibraries(ctx, space.ID)
	if err != nil {
		return out, err
	}
	for _, l := range libs {
		if l.ScopeID == nil {
			out.Libraries = append(out.Libraries, LinkPart{ID: l.ID, Title: l.Title})
		}
	}
	ids, err := homeLists(ctx, q, space)
	if err != nil {
		return out, err
	}
	for _, id := range ids {
		t, err := q.GetSpaceTable(ctx, store.GetSpaceTableParams{ID: id, SpaceID: &space.ID})
		if err != nil || !publicTable(t) {
			continue
		}
		out.Lists = append(out.Lists, LinkPart{ID: t.ID, Title: t.Title})
	}
	return out, nil
}

// publicTable: a table a link may show, the space's permissions and
// every row readable by its readers.
func publicTable(t store.TblTable) bool { return t.ScopeID == nil && t.ItemRead != "own" }

// homeLists are the tables the space's published home shows, in its
// order.
func homeLists(ctx context.Context, q *store.Queries, space store.Space) ([]int64, error) {
	out := []int64{}
	if space.HomePageID == nil {
		return out, nil
	}
	r, err := q.PublishedPage(ctx, store.PublishedPageParams{ID: *space.HomePageID, SpaceID: space.ID})
	if err != nil {
		return out, notFound(err)
	}
	var c Content
	if err := json.Unmarshal(r.PubContent, &c); err != nil {
		return out, err
	}
	for _, b := range c.Blocks {
		if b.Kind == "list" && b.ListID != 0 && !slices.Contains(out, b.ListID) {
			out = append(out, b.ListID)
		}
	}
	return out, nil
}

// checkInclude checks a choice for a link of a kind, made by one with
// access a: only a whole space's link includes anything; the folder is
// a folder of one of the space's own libraries; the tables are the
// home's. nil for a space's link is the dialog's default: news only.
func (s *Service) checkInclude(ctx context.Context, q *store.Queries, a access, kind string, in *Include) (Include, error) {
	if kind != publink.KindSpace {
		if in != nil && (in.News || in.Files != nil || len(in.Lists) > 0) {
			return Include{}, fault.Invalid("link_include", "Only a whole space's link includes news, files and tables")
		}
		return Include{Lists: []int64{}}, nil
	}
	if in == nil {
		return Include{News: true, Lists: []int64{}}, nil
	}
	out := Include{News: in.News, Lists: []int64{}}
	parts, err := s.linkParts(ctx, q, a.space)
	if err != nil {
		return Include{}, err
	}
	for _, id := range in.Lists {
		if !slices.ContainsFunc(parts.Lists, func(p LinkPart) bool { return p.ID == id }) {
			return Include{}, fault.Invalid("link_include", "Not a table of the home page")
		}
		if !slices.Contains(out.Lists, id) {
			out.Lists = append(out.Lists, id)
		}
	}
	if in.Files != nil {
		if !slices.ContainsFunc(parts.Libraries, func(p LinkPart) bool { return p.ID == in.Files.LibraryID }) {
			return Include{}, fault.Invalid("link_include", "Not a library of the space")
		}
		f := IncludeFolder{LibraryID: in.Files.LibraryID, Path: cleanFolder(in.Files.Path)}
		o, err := s.openLibrary(ctx, q, a.actor, a.space.ID, f.LibraryID, acl.Read)
		if err != nil {
			return Include{}, err
		}
		n, err := s.files.Stat(ctx, o.fu, f.Path)
		if err != nil || !n.IsDir {
			return Include{}, fault.Invalid("link_include", "No such folder")
		}
		out.Files = &f
	}
	return out, nil
}
