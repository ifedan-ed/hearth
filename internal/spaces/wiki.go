package spaces

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// The wiki (docs/plans/spaces-collectives.md):
// the tree in the writers' own order (moved by drag or by Move), an emoji
// per page, templates new pages start from, and a trash that keeps
// deleted pages for TrashDays before they go for good.

// TrashDays is how long a deleted page stays in the trash.
const TrashDays = 30

// look is what a page shows besides its text: its emoji, and whether it
// is a template.
type look struct {
	icon     string
	template bool
}

// cleanIcon allows "" or one short emoji (at most 4 characters: a flag
// or a joined sequence), never letters or markup: it is shown as text
// beside the title, in the app and on published pages.
func cleanIcon(icon string) (string, error) {
	icon = strings.TrimSpace(icon)
	if icon == "" {
		return "", nil
	}
	bad := fault.Invalid("page_icon", "Use one emoji")
	if len(icon) > 16 || utf8.RuneCountInString(icon) > 4 {
		return "", bad
	}
	for _, r := range icon {
		// The emoji planes (pictographs, flags, skin tones), the older
		// symbol blocks (arrows to dingbats), and the joiner and variation
		// selector that build sequences; letters and markup never pass.
		emoji := r >= 0x1F000 && r <= 0x1FAFF || r >= 0x2190 && r <= 0x2BFF || r == 0x200D || r == 0xFE0F
		if !emoji {
			return "", bad
		}
	}
	return icon, nil
}

// builtIn are the templates every wiki offers (Markdown), as Collectives'
// and Confluence's: short outlines, never filler text.
var builtIn = map[string]string{
	"meeting":  "## Date\n\n## Attendees\n\n- \n\n## Agenda\n\n1. \n\n## Notes\n\n## Decisions\n\n## Action items\n\n- [ ] \n",
	"decision": "## Status\n\nProposed\n\n## Context\n\n## Options\n\n1. \n\n## Decision\n\n## Consequences\n",
	"howto":    "## Before you start\n\n- \n\n## Steps\n\n1. \n\n## Check it worked\n\n## Related\n\n- \n",
	"project":  "## Goal\n\n## Scope\n\n## People\n\n- \n\n## Milestones\n\n| What | When | Who |\n| --- | --- | --- |\n|  |  |  |\n\n## Risks\n",
}

// wikiText is a wiki page's content: its one text block.
func wikiText(text string) Content {
	return Content{Blocks: []Block{{ID: "wiki", Kind: "text", Span: 3, Text: text}}}
}

// startFrom is a new wiki page's content: a template's (a built-in one,
// or a template page of the same space the person can read), else what
// was sent.
func (s *Service) startFrom(ctx context.Context, q *store.Queries, a access, n NewPage) (Content, error) {
	switch {
	case n.Template != "":
		text, ok := builtIn[n.Template]
		if !ok {
			return Content{}, fault.Invalid("page_template", "Unknown template")
		}
		return wikiText(text), nil
	case n.FromID != 0:
		t, err := q.GetPage(ctx, store.GetPageParams{ID: n.FromID, SpaceID: a.space.ID})
		if db.NotFound(err) || err == nil && (t.Kind != "wiki" || !t.IsTemplate || a.at(t.ScopeID) < acl.Read) {
			return Content{}, fault.Invalid("page_template", "Not a template of this space")
		}
		if err != nil {
			return Content{}, err
		}
		var c Content
		return c, json.Unmarshal(t.Content, &c)
	}
	return n.Content, nil
}

// PageLook is a page's emoji and template mark.
type PageLook struct {
	Icon       string `json:"icon,omitempty" maxLength:"16"`
	IsTemplate bool   `json:"isTemplate,omitempty"`
}

// SetPageLook sets a page's emoji and, for a wiki page, whether it is a
// template (editors). Neither is a new version: the text is unchanged.
func (s *Service) SetPageLook(ctx context.Context, actor Actor, spaceID, id int64, l PageLook) (Page, error) {
	icon, err := cleanIcon(l.Icon)
	if err != nil {
		return Page{}, err
	}
	var out Page
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, r, err := s.editable(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if l.IsTemplate && r.Kind != "wiki" {
			return fault.Invalid("page_template", "Only wiki pages are templates")
		}
		if l.IsTemplate && a.space.HomePageID != nil && *a.space.HomePageID == id {
			return fault.Conflict("home_page", "The home page cannot be a template")
		}
		if err := q.SetPageLook(ctx, store.SetPageLookParams{ID: id, SpaceID: spaceID, Icon: icon, IsTemplate: l.IsTemplate}); err != nil {
			return err
		}
		r.Icon, r.IsTemplate = icon, l.IsTemplate
		out, err = s.pageOut(ctx, q, a, r)
		return err
	})
	if err == nil {
		// Readers see the emoji, and a template leaves their tree.
		s.changed(ctx, Change{SpaceID: spaceID, PageID: id})
	}
	return out, err
}

// PageMove is where a wiki page goes: under a parent (0: the top), at a
// place among that parent's children (0 first; past the end, or -1,
// last).
type PageMove struct {
	ParentID int64 `json:"parentId"`
	Index    int   `json:"index" minimum:"-1"`
}

// MovePage puts a wiki page under another parent, at a place among its
// children (editors). The order is stored as each child's number, all
// renumbered in one statement.
func (s *Service) MovePage(ctx context.Context, actor Actor, spaceID, id int64, m PageMove) ([]PageInfo, error) {
	var out []PageInfo
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, r, err := s.editable(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if r.Kind != "wiki" {
			return fault.Invalid("page_kind", "Only wiki pages are moved in the tree")
		}
		if err := lockTree(ctx, q, spaceID); err != nil {
			return err
		}
		parent, err := s.checkParent(ctx, q, spaceID, r.Kind, m.ParentID, r.ID)
		if err != nil {
			return err
		}
		if err := q.SetPageParent(ctx, store.SetPageParentParams{ID: id, SpaceID: spaceID, ParentID: parent}); err != nil {
			return err
		}
		if err := s.placeAt(ctx, q, spaceID, parent, id, m.Index); err != nil {
			return err
		}
		out, err = s.pages(ctx, q, a, "wiki")
		return err
	})
	return out, err
}

// lockTree lets one page of a space be given a parent, or go to the trash
// with what is under it, at a time: two moves that each put the other's
// page above their own would both pass checkParent and leave a loop, and a
// page put under one being deleted would be out of sight there. Taken before a page's own lock, as SetUp
// takes them.
func lockTree(ctx context.Context, q *store.Queries, spaceID int64) error {
	_, err := q.LockSpaceSetUp(ctx, spaceID)
	if db.NotFound(err) {
		return fault.NotFound
	}
	return err
}

// placeAt numbers a parent's children with id at index (-1 or past the
// end: last).
func (s *Service) placeAt(ctx context.Context, q *store.Queries, spaceID int64, parent *int64, id int64, index int) error {
	ids, err := q.WikiSiblings(ctx, store.WikiSiblingsParams{SpaceID: spaceID, ParentID: parent})
	if err != nil {
		return err
	}
	order := make([]int64, 0, len(ids))
	for _, x := range ids {
		if x != id {
			order = append(order, x)
		}
	}
	if index < 0 || index > len(order) {
		index = len(order)
	}
	order = append(order[:index], append([]int64{id}, order[index:]...)...)
	return q.SetSortOrder(ctx, store.SetSortOrderParams{Ids: order, SpaceID: spaceID})
}

// TrashedPage is a deletion in a space's trash: the page deleted, and how
// many pages went with it (itself included).
type TrashedPage struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind" enum:"page,news,wiki"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon,omitempty"`
	Pages     int64     `json:"pages"`
	DeletedAt time.Time `json:"deletedAt"`
	DeletedBy string    `json:"deletedBy"`
	// PurgeAt: when it goes for good.
	PurgeAt time.Time `json:"purgeAt"`
}

// Trash lists a space's deleted pages one may edit (editors).
func (s *Service) Trash(ctx context.Context, actor Actor, spaceID int64) ([]TrashedPage, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return nil, err
	}
	if err := acl.Need(a.at(), acl.Edit); err != nil {
		return nil, err
	}
	rows, err := q.TrashedPages(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	out := []TrashedPage{}
	for _, r := range rows {
		if a.at(r.ScopeID) < acl.Edit {
			continue
		}
		out = append(out, TrashedPage{ID: r.ID, Kind: r.Kind, Title: r.Title, Icon: r.Icon, Pages: r.Pages, DeletedAt: r.DeletedAt,
			DeletedBy: r.DeletedByName, PurgeAt: r.DeletedAt.Add(TrashDays * 24 * time.Hour)})
	}
	return out, nil
}

// trashed opens a page in the trash for one who may edit it.
func (s *Service) trashed(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64, want acl.Level) (access, store.SpacePage, error) {
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return access{}, store.SpacePage{}, err
	}
	r, err := q.GetTrashedPage(ctx, store.GetTrashedPageParams{ID: id, SpaceID: spaceID})
	if db.NotFound(err) {
		return access{}, store.SpacePage{}, fault.NotFound
	}
	if err != nil {
		return access{}, store.SpacePage{}, err
	}
	// As editable: a reader of the page is refused, one who never saw it
	// (no rights, or a page never published) does not learn it exists.
	lv := a.at(r.ScopeID)
	if lv < acl.Edit && r.PubContent == nil {
		lv = acl.None
	}
	return a, r, acl.Need(lv, want)
}

// RestorePage brings a deleted page back with the pages deleted with it
// (editors). Under a parent still in the trash, it comes back at the top.
func (s *Service) RestorePage(ctx context.Context, actor Actor, spaceID, id int64) error {
	var back []int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if _, _, err := s.trashed(ctx, q, actor, spaceID, id, acl.Edit); err != nil {
			return err
		}
		var err error
		if back, err = q.RestorePageTree(ctx, store.RestorePageTreeParams{ID: id, SpaceID: spaceID}); err != nil {
			return err
		}
		return q.DetachFromTrashedParent(ctx, id)
	})
	if err == nil {
		for _, b := range back {
			s.changed(ctx, Change{SpaceID: spaceID, PageID: b})
		}
	}
	return err
}

// PurgePage deletes a page in the trash for good, with the pages under it
// and their public links (full control, of those too).
func (s *Service) PurgePage(ctx context.Context, actor Actor, spaceID, id int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, _, err := s.trashed(ctx, q, actor, spaceID, id, acl.Full)
		if err != nil {
			return err
		}
		gone, err := s.purge(ctx, q, spaceID, id)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(gone, func(g store.PurgePageTreeRow) bool { return a.at(g.ScopeID) < acl.Full }) {
			return errPagesBelow
		}
		return nil
	})
}

// purge deletes a trashed page's tree and its pages' public links, and
// returns the pages.
func (s *Service) purge(ctx context.Context, q *store.Queries, spaceID, id int64) ([]store.PurgePageTreeRow, error) {
	gone, err := q.PurgePageTree(ctx, store.PurgePageTreeParams{ID: id, SpaceID: spaceID})
	if err != nil || len(gone) == 0 {
		return nil, err
	}
	ids := make([]int64, len(gone))
	for i, g := range gone {
		ids[i] = g.ID
	}
	return gone, q.DeletePagePublicLinks(ctx, ids)
}

// purgeExpired deletes what has been in the trash longer than TrashDays
// (the daily "spaces.trash" job), a few hundred deletions a run.
func (s *Service) purgeExpired(ctx context.Context) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		before := time.Now().Add(-TrashDays * 24 * time.Hour)
		rows, err := q.ExpiredPageTrash(ctx, &before)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := s.purge(ctx, q, r.SpaceID, r.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// registerTrashJob empties old trash once a day.
func (s *Service) registerTrashJob() {
	s.jobs.Register(jobs.Kind{Name: "spaces.trash", Every: 24 * time.Hour, Timeout: 10 * time.Minute,
		Handler: func(ctx context.Context, _ json.RawMessage) error { return s.purgeExpired(ctx) }})
}

// ExportPage is a page as Markdown, as the person sees it (an editor
// their latest version, a reader the published one): its title as the
// first heading and its text blocks; with subpages, a wiki page's pages
// under it follow in the tree's order, each under its own heading, so
// a part of the wiki prints or saves as one document.
func (s *Service) ExportPage(ctx context.Context, actor Actor, spaceID, id int64, subpages bool) (string, string, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return "", "", err
	}
	p, err := s.page(ctx, q, a, id, false)
	if err != nil {
		return "", "", err
	}
	var b strings.Builder
	write := func(p Page, level int) {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(strings.Repeat("#", level) + " " + strings.TrimSpace(p.Icon+" "+p.Title) + "\n\n")
		for _, bl := range p.Content.Blocks {
			if bl.Kind == "text" && strings.TrimSpace(bl.Text) != "" {
				b.WriteString(strings.TrimSpace(bl.Text) + "\n\n")
			}
		}
	}
	write(p, 1)
	if subpages && p.Kind == "wiki" {
		all, err := s.pages(ctx, q, a, "wiki")
		if err != nil {
			return "", "", err
		}
		kids := map[int64][]PageInfo{}
		for _, x := range all {
			if !x.IsTemplate {
				kids[x.ParentID] = append(kids[x.ParentID], x)
			}
		}
		for _, k := range kids {
			sortTree(k)
		}
		// Each page once: a loop made before moves waited for each other
		// (lockTree) may still be stored.
		written := map[int64]bool{p.ID: true}
		var walk func(parent int64, level int) error
		walk = func(parent int64, level int) error {
			for _, k := range kids[parent] {
				if written[k.ID] {
					continue
				}
				written[k.ID] = true
				c, err := s.page(ctx, q, a, k.ID, false)
				if err != nil {
					return err
				}
				write(c, min(level, 6))
				if err := walk(k.ID, level+1); err != nil {
					return err
				}
			}
			return nil
		}
		if err := walk(p.ID, 2); err != nil {
			return "", "", err
		}
	}
	return p.Title, strings.TrimRight(b.String(), "\n") + "\n", nil
}

// sortTree orders siblings as the tree shows them: their place, then
// the title.
func sortTree(ps []PageInfo) {
	slices.SortStableFunc(ps, func(x, y PageInfo) int {
		if x.Order != y.Order {
			return x.Order - y.Order
		}
		return strings.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title))
	})
}
