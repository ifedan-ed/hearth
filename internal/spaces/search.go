package spaces

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables/cols"
)

// Search within a space: its pages (title and words), list items (any
// value) and library files (name), each filtered by what the person may
// read, as the rest of Spaces is.

// SpaceHit is one search result.
type SpaceHit struct {
	Kind    string `json:"kind" enum:"page,item,file"`
	Title   string `json:"title"`
	Snippet string `json:"snippet,omitempty"`
	// Where: the page's kind, the list's or library's title.
	Where string `json:"where"`
	// Address within the web app.
	Link string `json:"link"`
}

// Search finds pages, items and files of a space.
func (s *Service) Search(ctx context.Context, actor Actor, spaceID int64, text string) ([]SpaceHit, error) {
	text = strings.ToLower(strings.TrimSpace(text))
	if len([]rune(text)) < 2 {
		return nil, fault.Invalid("search", "Type at least two letters")
	}
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return nil, err
	}
	base := "/spaces/" + a.space.Slug
	out := []SpaceHit{}
	like := likeEscape(text)

	// Pages: editors search the latest words, readers the published ones.
	for _, editor := range []bool{true, false} {
		scopes := []int64{}
		for id, lv := range a.levels {
			if lv >= acl.Read && editor == (lv >= acl.Edit) {
				scopes = append(scopes, id)
			}
		}
		rows, err := q.SearchPages(ctx, store.SearchPagesParams{SpaceID: spaceID, SpaceScope: a.space.ScopeID, Scopes: scopes, Editor: editor, Q: like})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			title := r.Title
			if !editor && r.PubTitle != nil {
				title = *r.PubTitle
			}
			out = append(out, SpaceHit{Kind: "page", Title: title, Snippet: teaser(r.Snippet, 160), Where: r.Kind,
				Link: base + "/pages/" + itoa(r.ID)})
		}
	}

	// List items, through the same query as views (so item permissions,
	// own-items-only and content approval apply), a few per list.
	lists, err := q.SpaceTables(ctx, &spaceID)
	if err != nil {
		return nil, err
	}
	for _, l := range lists {
		page, err := s.Items(ctx, actor, spaceID, l.ID, ItemQuery{Q: text, Limit: 10, Filters: []cols.Filter{}, Sort: []cols.Sort{}})
		if errors.Is(err, fault.NotFound) || errors.Is(err, fault.Forbidden) {
			continue // not readable
		}
		if err != nil {
			return nil, err
		}
		for _, it := range page.Items {
			out = append(out, SpaceHit{Kind: "item", Title: titleOf(it.Data, l.Title), Where: l.Title,
				Link: base + "/lists/" + itoa(l.ID) + "?item=" + itoa(it.ID)})
		}
	}

	// Files of the libraries one may read, by name.
	libs, err := q.ListLibraries(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	keys, byKey := libraryKeys(a, libs)
	if len(keys) > 0 {
		rows, err := q.SearchLibraryFiles(ctx, store.SearchLibraryFilesParams{Keys: keys, Q: like})
		if err != nil {
			return nil, err
		}
		// The same visibility decision as the library listing, including
		// the interval between a file write and its observer.
		var controlled []int64
		for _, r := range rows {
			lib := byKey[r.StorageKey]
			if !r.IsDir && lib.ContentApproval && a.at(lib.ScopeID) < acl.Edit {
				controlled = append(controlled, r.ID)
			}
		}
		selected, err := approvedFiles(ctx, q, controlled)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			lib := byKey[r.StorageKey]
			if !r.IsDir && lib.ContentApproval && a.at(lib.ScopeID) < acl.Edit {
				v, ok := selected[r.ID]
				if !ok || v.LibraryID != lib.ID || v.Etag != r.Etag {
					continue
				}
			}
			dir := ""
			if i := strings.LastIndexByte(r.Path, '/'); i >= 0 {
				dir = r.Path[:i]
			}
			link := base + "/libraries/" + itoa(lib.ID) + "?path=" + url.QueryEscape("/"+dir)
			if !r.IsDir {
				link += "&file=" + url.QueryEscape(r.Name) + "&expectedFileId=" + itoa(r.ID)
			} else {
				link = base + "/libraries/" + itoa(lib.ID) + "?path=" + url.QueryEscape("/"+r.Path)
			}
			out = append(out, SpaceHit{Kind: "file", Title: r.Name, Where: lib.Title, Link: link})
		}
	}
	return out, nil
}

// likeEscape makes text match itself in a LIKE pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
