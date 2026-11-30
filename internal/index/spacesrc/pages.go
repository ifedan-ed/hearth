package spacesrc

import (
	"context"
	"strconv"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/index"
	"hearth/internal/spaces"
)

// Space pages: the kind "page".

// loadPage is a page as it is published now, for indexing; a page gone or
// never published has no document.
func (s *Source) loadPage(ctx context.Context, id int64) (index.Loaded, error) {
	pages, err := s.spaces.PublishedPages(ctx, []int64{id})
	if err != nil {
		return index.Loaded{}, err
	}
	if len(pages) == 0 {
		return index.Loaded{}, index.ErrGone
	}
	p := pages[0]
	// The title is part of the text, so a page is found by words of its
	// title's sentence in its body's ranking too, and a page with a title
	// alone still has a text.
	text := p.Title + "\n\n" + p.Text
	return index.Loaded{
		Doc: index.Doc{Kind: KindPage, Ref: ref(p.ID), Scope: Scope(p.SpaceID), Title: p.Title, Path: segment(p.SpaceTitle) + "/" + segment(p.Title),
			Mime: "text/plain", Date: p.PublishedAt, Size: int64(len(text)), Etag: strconv.Itoa(int(p.Version))},
		Text: &text,
	}, nil
}

// checkPages adds to out the candidate pages the person may read now, as
// they see them: where (the space), the title, the link that opens the
// page in its space. spaces.PagesShown is the judge.
func (s *Source) checkPages(ctx context.Context, v index.Viewer, docs []index.Candidate, out map[int64]index.Shown) error {
	ids := make([]int64, 0, len(docs))
	byPage := map[int64]int64{}
	for _, d := range docs {
		id, err := strconv.ParseInt(d.Ref, 10, 64)
		if err != nil || d.Kind != KindPage {
			continue
		}
		ids = append(ids, id)
		byPage[id] = d.ID
	}
	pages, err := s.spaces.PagesShown(ctx, actor(v), ids)
	if err != nil {
		return err
	}
	for _, p := range pages {
		out[byPage[p.ID]] = shownPage(p)
	}
	return nil
}

// shownPage is a page as a search shows it. Its citation is the one the
// Copilot's space tools give a page ("site:page"), so a page found by two
// tools is one source.
func shownPage(p spaces.PublishedPage) index.Shown {
	return index.Shown{Title: p.Title, Path: "/" + segment(p.SpaceTitle) + "/" + segment(p.Title), Link: p.Link(), Date: p.PublishedAt,
		Size: int64(len(p.Title) + len(p.Text)), Mime: "text/plain",
		Cite: strconv.FormatInt(p.SpaceID, 10) + ":" + strconv.FormatInt(p.ID, 10)}
}

// segment is a title as one part of a document's path: the path's parts
// are split at "/" by what shows them (the place, then the title).
func segment(title string) string { return strings.ReplaceAll(title, "/", "-") }

// queueStalePages queues the published pages the index does not hold as
// they are now (all of them when every is set), in pages by id.
func (s *Source) queueStalePages(ctx context.Context, every bool, prio int) error {
	var after int64
	for {
		ids, err := s.q.IndexStalePages(ctx, store.IndexStalePagesParams{After: after, Every: every, Lim: stalePage})
		if err != nil {
			return err
		}
		refs := make([]index.Ref, len(ids))
		for i, id := range ids {
			refs[i] = index.Ref{Kind: KindPage, Ref: ref(id)}
			after = id
		}
		if err := s.x.Queue(ctx, refs, prio); err != nil {
			return err
		}
		if len(ids) < stalePage {
			return nil
		}
	}
}
