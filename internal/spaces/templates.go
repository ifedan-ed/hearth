package spaces

import (
	"context"
	"encoding/json"

	"hearth/internal/db/store"
)

// Space and list templates: what a new space or list starts with, so it is
// useful at once (SharePoint's team space, communication space "Topic" and
// "Showcase", and its list templates).

// validTemplate reports whether a template exists for a kind of space.
func validTemplate(kind, template string) bool {
	switch kind {
	case "team":
		return template == "team"
	case "communication":
		return template == "topic" || template == "showcase" || template == "blank" || isUse(template)
	}
	return false
}

// applyTemplate makes a new space's Documents library and its home page,
// published, in the space's own transaction.
func (s *Service) applyTemplate(ctx context.Context, q *store.Queries, space store.Space, creator *int64) error {
	lib, err := q.CreateLibrary(ctx, store.CreateLibraryParams{SpaceID: space.ID, Title: "Documents", ShowInFiles: true})
	if err != nil {
		return err
	}
	if _, err := q.CreateView(ctx, store.CreateViewParams{LibraryID: lib.ID, Title: "All documents", Columns: []string{"name", "modified", "size"},
		Filters: []byte("[]"), Sort: []byte("[]"), IsDefault: true}); err != nil {
		return err
	}
	welcome := "## Welcome to " + space.Title + "\n\n" + space.Description
	var blocks []Block
	switch space.Template {
	case "team":
		blocks = []Block{
			{ID: "welcome", Kind: "text", Span: 2, Text: welcome},
			{ID: "links", Kind: "links", Span: 1, Title: "Quick links", Links: []Link{{Title: "Documents", URL: "/spaces/" + space.Slug + "/libraries/" + itoa(lib.ID)}}},
			{ID: "news", Kind: "news", Span: 3, Title: "News", Scope: "space", Limit: 4},
			{ID: "docs", Kind: "library", Span: 3, Title: "Documents", LibraryID: lib.ID, Limit: 8},
		}
	case "topic":
		blocks = []Block{
			{ID: "welcome", Kind: "text", Span: 3, Text: welcome},
			{ID: "news", Kind: "news", Span: 2, Title: "News", Scope: "hub", Limit: 6},
			{ID: "links", Kind: "links", Span: 1, Title: "Quick links", Links: []Link{}},
			{ID: "docs", Kind: "library", Span: 3, Title: "Documents", LibraryID: lib.ID, Limit: 5},
		}
	case "showcase":
		blocks = []Block{
			{ID: "welcome", Kind: "text", Span: 3, Text: welcome},
			{ID: "news", Kind: "news", Span: 3, Title: "Stories", Scope: "space", Limit: 6},
		}
	default:
		if isUse(space.Template) {
			// A family, club, project or class (uses.go).
			if blocks, err = s.applyUse(ctx, q, space, space.Template, lib.ID, creator); err != nil {
				return err
			}
			break
		}
		blocks = []Block{{ID: "welcome", Kind: "text", Span: 3, Text: welcome}}
	}
	page, err := s.makePage(ctx, q, space, "page", "Home", 0, Content{Blocks: blocks}, creator, look{})
	if err != nil {
		return err
	}
	if page, err = s.publish(ctx, q, page, creator, ""); err != nil {
		return err
	}
	if err := recordHome(ctx, q, space.Template, page); err != nil {
		return err
	}
	return q.SetSpaceHome(ctx, store.SetSpaceHomeParams{ID: space.ID, HomePageID: &page.ID})
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
