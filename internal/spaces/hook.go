package spaces

import (
	"context"
	"strconv"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db/store"
)

// What other packages hear and read of Spaces without being a person: the
// content index (internal/index/spacesrc) is the one user. The rules stay
// here: the hook says only that something a reader can find changed, and
// the reads below give the published text as the server (for indexing)
// and the pages a person may see now (for showing a search's hits).

// Change is what a Hook hears: something a reader of a space can find
// changed.
type Change struct {
	SpaceID int64
	// PageID is the page that was published or removed; 0: the whole space
	// (made, with its first pages, or deleted).
	PageID int64
	// Gone: it was deleted.
	Gone bool
}

// Hook runs after a change is committed, in the writer's goroutine: it
// must only take a note (the index's source keeps a list in memory and
// works from a job).
//
// A new write that changes what a reader sees (a published page's text or
// title, a page or space removed) calls changed after its transaction. A
// draft saved, a page waiting for approval and a change of permissions
// are not such writes: readers see none of the first two, and who may see
// a page is asked of Spaces at every search (PagesShown).
//
// A team's space is made inside the team's own transaction
// (TeamCreated), where no "after the commit" exists for Spaces; the
// index's sweep finds its first page within minutes.
type Hook interface {
	Changed(ctx context.Context, c Change)
}

// AddHook adds a hook run after every such change. Call at start-up.
func (s *Service) AddHook(h Hook) { s.hooks = append(s.hooks, h) }

// changed tells the hooks. Never called inside a transaction.
func (s *Service) changed(ctx context.Context, c Change) {
	for _, h := range s.hooks {
		h.Changed(ctx, c)
	}
}

// PublishedPage is a page as readers see it, with where it is: what the
// content index stores and shows.
type PublishedPage struct {
	ID, SpaceID int64
	// Kind: page, news or wiki.
	Kind  string
	Title string
	// Text is the published content as plain text.
	Text        string
	PublishedAt time.Time
	// Version is the published major version: it changes exactly when
	// Title or Text can have.
	Version    int32
	SpaceSlug  string
	SpaceTitle string
	// scope is the scope the page's readers are judged in: its own, else
	// its space's.
	scope int64
}

// Link is where the page opens in the web app.
func (p PublishedPage) Link() string {
	part := "/pages/"
	if p.Kind == "wiki" {
		part = "/wiki/"
	}
	return "/spaces/" + p.SpaceSlug + part + strconv.FormatInt(p.ID, 10)
}

func publishedOf(r store.PublishedPagesRow) PublishedPage {
	p := PublishedPage{ID: r.ID, SpaceID: r.SpaceID, Kind: r.Kind, Text: r.PubText, PublishedAt: r.ModifiedAt, Version: r.Major,
		SpaceSlug: r.SpaceSlug, SpaceTitle: r.SpaceTitle, scope: r.SpaceScope}
	if r.PubTitle != nil {
		p.Title = *r.PubTitle
	}
	if r.PublishedAt != nil {
		p.PublishedAt = *r.PublishedAt
	}
	if r.ScopeID != nil {
		p.scope = *r.ScopeID
	}
	return p
}

// PublishedPages reads pages as the server, for indexing: the published
// title and text of those of the given pages that have been published. A
// draft's text never leaves through here.
func (s *Service) PublishedPages(ctx context.Context, ids []int64) ([]PublishedPage, error) {
	rows, err := store.New(s.pool).PublishedPages(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]PublishedPage, len(rows))
	for i, r := range rows {
		out[i] = publishedOf(r)
	}
	return out, nil
}

// PagesShown keeps the pages a person may read now, by the rule every
// page read follows (pageOut): at least Read in the page's own scope, or
// in its space's when it has none, and published. Two statements whatever
// the number of pages (the person's levels, the pages), so a search's
// check of its hits costs the same for one hit as for thirty.
//
// It always describes the published version, also to an editor (who sees
// the draft in the space): the index holds published text only.
func (s *Service) PagesShown(ctx context.Context, actor Actor, ids []int64) ([]PublishedPage, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q := store.New(s.pool)
	levels, err := s.myScopes(ctx, q, actor)
	if err != nil || len(levels) == 0 {
		return nil, err
	}
	rows, err := q.PublishedPages(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []PublishedPage
	for _, r := range rows {
		if p := publishedOf(r); levels[p.scope] >= acl.Read {
			out = append(out, p)
		}
	}
	return out, nil
}

// ReachableSpaces are the spaces in which a person is granted anything (the
// space itself, or one page, list or library of it): where a search may
// look before PagesShown judges each hit. One statement.
func (s *Service) ReachableSpaces(ctx context.Context, actor Actor) ([]int64, error) {
	return store.New(s.pool).ReachableSpaceIDs(ctx, store.ReachableSpaceIDsParams{UserID: actor.ID, Guest: actor.Guest})
}
