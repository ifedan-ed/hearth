package spaces

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"hearth/internal/acl"
	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/publink"
)

// Publishing to the web (docs/plans/spaces-collectives.md): a public,
// read-only link to a whole space, its wiki, or one page with the wiki
// pages under it, with an optional password and end, taken down at any
// time. The link is a row of public_links (internal/publink checks its
// token, end, password and its maker's sharing policy); the pages are
// served by internal/spaces/site as plain HTML under /p/s/<token>.
//
// What a link shows is decided here, at every request, from the pages as
// they are now, and is never more than readers of the space see:
//
//   - only published versions (pub_content), never a draft, a page
//     waiting for approval, a template or a page in the trash;
//   - only pages that use the space's permissions: a page with its own
//     (a private page) is left out with everything under it, unless it
//     is the page the link was made for; under that one, nothing its
//     maker could not publish with the space's permissions;
//   - text, pictures, quick links and dividers of those pages; and what
//     a whole space's link includes as its manager chose (include.go):
//     news (posts and news blocks), one folder of a library (library
//     blocks of it), the home's tables (their list blocks); never a
//     people, calendar or embed block, and of a library nothing a reader
//     would not see (an unapproved file, a library with its own
//     permissions);
//   - and only while the link's maker may still publish it: one who
//     loses Can manage (or the space's "members may share"), is disabled
//     or deleted takes their links down with them.

// mayPublish says whether one may publish what lies at a scope: managers,
// and editors where the space lets members share. Guests never.
func mayPublish(a access, scope *int64) bool {
	if a.actor.Guest {
		return false
	}
	lv := a.at(scope)
	return lv >= acl.Full || lv >= acl.Edit && a.space.MembersShare
}

// PublicLink is a link to a space's part as those who may take it down
// see it.
type PublicLink struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
	// Path is the link's address on this server (/p/s/<token>).
	Path string `json:"path"`
	// Kind: space, wiki, or page (a page and the wiki pages under it).
	Kind     string `json:"kind" enum:"space,wiki,page"`
	TargetID int64  `json:"targetId"`
	// Title names what it shows: the space's, "Wiki", or the page's.
	Title       string     `json:"title"`
	HasPassword bool       `json:"hasPassword"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	CreatedBy   string     `json:"createdBy"`
	// Include is what a whole space's link shows beyond its pages and
	// wiki (include.go); nothing for a wiki's or a page's link.
	Include Include `json:"include"`
}

// PublicPath is a public link's address.
func PublicPath(token string) string { return "/p/s/" + token }

// NewPublicLink is what publishing takes.
type NewPublicLink struct {
	Kind string `json:"kind" enum:"space,wiki,page"`
	// PageID: the page, for a page's link.
	PageID   int64      `json:"pageId,omitempty"`
	Password string     `json:"password,omitempty" maxLength:"200"`
	Expires  *time.Time `json:"expiresAt,omitempty"`
	// Include (a whole space's link only); none: news only.
	Include *Include `json:"include,omitempty"`
}

// LinkInclude is a space link's new choice of what it includes.
type LinkInclude struct {
	Include Include `json:"include"`
}

// linkTarget is the scope a link's thing uses, its title and its audit
// target: the space's for a space or its wiki, a page's own for a page.
func (s *Service) linkTarget(ctx context.Context, q *store.Queries, a access, kind string, pageID int64) (*int64, string, audit.Target, error) {
	switch kind {
	case publink.KindSpace:
		return nil, a.space.Title, audit.Target{Type: "space", ID: a.space.ID, Name: a.space.Title}, nil
	case publink.KindWiki:
		return nil, "Wiki", audit.Target{Type: "space", ID: a.space.ID, Name: a.space.Title + ": Wiki"}, nil
	case publink.KindPage:
		r, err := q.GetPage(ctx, store.GetPageParams{ID: pageID, SpaceID: a.space.ID})
		if db.NotFound(err) || err == nil && a.at(r.ScopeID) < acl.Read {
			return nil, "", audit.Target{}, fault.NotFound
		}
		if err != nil {
			return nil, "", audit.Target{}, err
		}
		if r.PubContent == nil || r.IsTemplate {
			return nil, "", audit.Target{}, fault.Invalid("page_unpublished", "Publish the page first")
		}
		return r.ScopeID, *r.PubTitle, audit.Target{Type: "page", ID: r.ID, Name: *r.PubTitle}, nil
	}
	return nil, "", audit.Target{}, fault.Invalid("link_kind", "Unknown kind")
}

// PublicLinks lists a space's public links (pageID 0) for one who may
// publish the space, or one page's links for one who may publish it. The
// link opens the page to whoever holds it, so those of pages with
// permissions of their own are only for who may publish these.
func (s *Service) PublicLinks(ctx context.Context, actor Actor, spaceID, pageID int64) ([]PublicLink, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return nil, err
	}
	scope := (*int64)(nil)
	if pageID != 0 {
		r, err := q.GetPage(ctx, store.GetPageParams{ID: pageID, SpaceID: spaceID})
		if db.NotFound(err) || err == nil && a.at(r.ScopeID) < acl.Read {
			return nil, fault.NotFound
		}
		if err != nil {
			return nil, err
		}
		scope = r.ScopeID
	}
	if !mayPublish(a, scope) {
		return nil, fault.Forbidden
	}
	rows, err := q.SpacePublicLinks(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	out := []PublicLink{}
	for _, r := range rows {
		if pageID != 0 && (r.Kind != publink.KindPage || r.TargetID != pageID) || !mayPublish(a, r.PageScope) {
			continue
		}
		l := PublicLink{ID: r.ID, Token: r.Token, Path: PublicPath(r.Token), Kind: r.Kind, TargetID: r.TargetID, HasPassword: r.HasPassword,
			ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt, CreatedBy: r.Maker, Title: r.PageTitle, Include: IncludeOf(r.Shows)}
		switch r.Kind {
		case publink.KindSpace:
			l.Title = a.space.Title
		case publink.KindWiki:
			l.Title = "Wiki"
		}
		out = append(out, l)
	}
	return out, nil
}

// Publish makes a public link (one who may publish it, under their
// organisation's sharing policy), recorded in the audit log.
func (s *Service) Publish(ctx context.Context, actor Actor, spaceID int64, n NewPublicLink) (PublicLink, error) {
	if s.links == nil {
		return PublicLink{}, fault.NotFound
	}
	var out PublicLink
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		scope, title, at, err := s.linkTarget(ctx, q, a, n.Kind, n.PageID)
		if err != nil {
			return err
		}
		if !mayPublish(a, scope) {
			return fault.Forbidden
		}
		inc, err := s.checkInclude(ctx, q, a, n.Kind, n.Include)
		if err != nil {
			return err
		}
		target := spaceID
		if n.Kind == publink.KindPage {
			target = n.PageID
		}
		l, err := s.links.Create(ctx, q, n.Kind, target, actor.ID, n.Password, n.Expires)
		if err != nil {
			return err
		}
		// Always written: the column's default ({news}) is for links an
		// earlier release makes.
		if err := q.SetPublicLinkShows(ctx, store.SetPublicLinkShowsParams{ID: l.ID, Shows: inc.words()}); err != nil {
			return err
		}
		out = PublicLink{ID: l.ID, Token: l.Token, Path: PublicPath(l.Token), Kind: l.Kind, TargetID: l.TargetID, Title: title,
			HasPassword: l.HasPassword, ExpiresAt: l.ExpiresAt, CreatedAt: l.CreatedAt, CreatedBy: actor.Name, Include: inc}
		return audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, audit.WebPublished, at,
			map[string]any{"kind": l.Kind, "link": l.ID, "password": l.HasPassword, "expires": l.ExpiresAt, "include": inc.words()})
	})
	return out, err
}

// Unpublish takes a public link down (one who may publish its thing),
// recorded in the audit log.
func (s *Service) Unpublish(ctx context.Context, actor Actor, spaceID, linkID int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		rows, err := q.SpacePublicLinks(ctx, spaceID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rows, func(r store.SpacePublicLinksRow) bool { return r.ID == linkID })
		if i < 0 {
			return fault.NotFound
		}
		r := rows[i]
		at := audit.Target{Type: "space", ID: spaceID, Name: a.space.Title}
		scope := (*int64)(nil)
		if r.Kind == publink.KindPage {
			at = audit.Target{Type: "page", ID: r.TargetID, Name: r.PageTitle}
			// A page in the trash is still the space's: its links can go.
			if p, err := q.GetPage(ctx, store.GetPageParams{ID: r.TargetID, SpaceID: spaceID}); err == nil {
				scope = p.ScopeID
			}
		}
		if !mayPublish(a, scope) {
			return fault.Forbidden
		}
		if err := s.links.Delete(ctx, q, r.Kind, r.TargetID, r.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, audit.WebUnpublished, at,
			map[string]any{"kind": r.Kind, "link": r.ID})
	})
}

// SetLinkInclude changes what a whole space's link includes (one who may
// publish the space), recorded in the audit log as a publishing: the
// link's address stays, so one already handed out or printed shows the
// new choice at its next opening.
func (s *Service) SetLinkInclude(ctx context.Context, actor Actor, spaceID, linkID int64, e LinkInclude) (PublicLink, error) {
	var out PublicLink
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		if !mayPublish(a, nil) {
			return fault.Forbidden
		}
		rows, err := q.SpacePublicLinks(ctx, spaceID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rows, func(r store.SpacePublicLinksRow) bool { return r.ID == linkID })
		if i < 0 {
			return fault.NotFound
		}
		r := rows[i]
		inc, err := s.checkInclude(ctx, q, a, r.Kind, &e.Include)
		if err != nil {
			return err
		}
		if err := q.SetPublicLinkShows(ctx, store.SetPublicLinkShowsParams{ID: r.ID, Shows: inc.words()}); err != nil {
			return err
		}
		out = PublicLink{ID: r.ID, Token: r.Token, Path: PublicPath(r.Token), Kind: r.Kind, TargetID: r.TargetID, Title: a.space.Title,
			HasPassword: r.HasPassword, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt, CreatedBy: r.Maker, Include: inc}
		if r.Kind == publink.KindWiki {
			out.Title = "Wiki"
		}
		return audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, audit.WebPublished,
			audit.Target{Type: "space", ID: spaceID, Name: a.space.Title}, map[string]any{"kind": r.Kind, "link": r.ID, "include": inc.words()})
	})
	return out, err
}

// --------------------------------------------------------- the public side --

// Publication is what one public link shows now: the space's name, and
// the pages, in the order the navigation lists them.
type Publication struct {
	Token string
	// Kind: space, wiki or page.
	Kind       string
	SpaceTitle string
	SpaceSlug  string
	// SpaceKind: team or communication, as the space's header says it.
	SpaceKind   string
	Description string
	// What a whole space's link includes (include.go), as checked at
	// this opening: News, the shared folder (nil: none; never under a
	// policy that marks files opened through links, as there is no mark
	// on these) and the tables shown, in the home's order.
	News   bool
	Folder *PubFolder
	Lists  []LinkPart
	// Title: the space's, "Wiki", or the page's.
	Title string
	// Front is the page shown at the link's address (0: the contents).
	Front int64
	Pages []PubPage

	spaceID int64
	maker   Actor
	// access is the maker's in the space now: what the link shows is
	// never more than they may publish.
	access access
	byID   map[int64]int
	bySlug map[string]int64
	// images: may the published pictures be shown (not under a policy
	// that marks pictures opened through links).
	images bool
}

// PubFolder is a link's shared folder: its library and the folder.
type PubFolder struct {
	LibraryID int64
	// Title: the library's, or the folder's name.
	Title string
	Path  string
}

// Shared is the shared folder when it is of library id (nil: none).
func (p *Publication) Shared(id int64) *PubFolder {
	if p.Folder != nil && p.Folder.LibraryID == id {
		return p.Folder
	}
	return nil
}

// ListShown says whether the link shows a table.
func (p *Publication) ListShown(id int64) bool {
	return slices.ContainsFunc(p.Lists, func(l LinkPart) bool { return l.ID == id })
}

// PubPage is a page a link shows.
type PubPage struct {
	ID       int64
	ParentID int64
	Kind     string
	Slug     string
	Title    string
	Icon     string
	// Depth in the wiki's tree under the link's first level (0).
	Depth       int
	PublishedAt *time.Time
}

// Page is a shown page by id (nil: not shown).
func (p *Publication) Page(id int64) *PubPage {
	if i, ok := p.byID[id]; ok {
		return &p.Pages[i]
	}
	return nil
}

// BySlug is a shown page by its address within the space.
func (p *Publication) BySlug(slug string) *PubPage {
	if id, ok := p.bySlug[slug]; ok {
		return p.Page(id)
	}
	return nil
}

// ids are the shown pages' ids.
func (p *Publication) ids() []int64 {
	out := make([]int64, len(p.Pages))
	for i, x := range p.Pages {
		out[i] = x.ID
	}
	return out
}

// publicationKinds are the kinds of link a published space's address
// answers.
var publicationKinds = []string{publink.KindSpace, publink.KindWiki, publink.KindPage}

// ErrLinkPassword answers a link that needs its password first.
var ErrLinkPassword = publink.ErrPassword

// UnlockPublication checks a link's password; the answer is the cookie
// value that remembers it (publink.CookieName names the cookie).
func (s *Service) UnlockPublication(ctx context.Context, ip netip.Addr, token, password string) (string, error) {
	if s.links == nil {
		return "", fault.NotFound
	}
	return s.links.Unlock(ctx, ip, token, password, publicationKinds...)
}

// OpenPublication opens a public link for a visitor holding cookie (""
// for none): ErrLinkPassword when its password is needed, not found for
// anything else that is not a live link of a space its maker may still
// publish.
func (s *Service) OpenPublication(ctx context.Context, token, cookie string) (*Publication, error) {
	if s.links == nil {
		return nil, fault.NotFound
	}
	l, err := s.links.OpenCookie(ctx, token, cookie, publicationKinds...)
	if err != nil {
		return nil, err
	}
	q := store.New(s.pool)
	spaceID := l.TargetID
	if l.Kind == publink.KindPage {
		if spaceID, err = q.PageSpace(ctx, l.TargetID); err != nil {
			return nil, notFound(err)
		}
	}
	maker, err := s.linkMaker(ctx, q, l)
	if err != nil {
		return nil, err
	}
	space, err := q.GetSpace(ctx, spaceID)
	if err != nil {
		return nil, notFound(err)
	}
	a, err := s.openSpace(ctx, q, maker, space)
	if err != nil {
		return nil, notFound(err)
	}
	rows, err := q.PublishedTree(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	p := &Publication{Token: token, Kind: l.Kind, SpaceTitle: space.Title, SpaceSlug: space.Slug, SpaceKind: space.Kind, Description: space.Description,
		spaceID: spaceID, maker: maker, access: a, byID: map[int64]int{}, bySlug: map[string]int64{}, images: true}
	if pol, err := s.links.SharingOf(ctx, maker.ID); err != nil {
		return nil, err
	} else if pol.WatermarkLinks {
		p.images = false
	}
	if l.Kind == publink.KindSpace {
		if err := s.chooseIncluded(ctx, q, p, space, IncludeOf(l.Shows)); err != nil {
			return nil, err
		}
	}
	root := int64(0)
	switch l.Kind {
	case publink.KindSpace:
		p.Title = space.Title
		if !mayPublish(a, nil) {
			return nil, fault.NotFound
		}
	case publink.KindWiki:
		p.Title = "Wiki"
		if !mayPublish(a, nil) {
			return nil, fault.NotFound
		}
	case publink.KindPage:
		root = l.TargetID
		i := slices.IndexFunc(rows, func(r store.PublishedTreeRow) bool { return r.ID == root })
		if i < 0 || rows[i].IsTemplate || !mayPublish(a, rows[i].ScopeID) {
			return nil, fault.NotFound
		}
		p.Title = rows[i].Title
	}
	p.choose(rows, root, space.HomePageID)
	return p, nil
}

// notFound turns a missing row into the link's not found.
func notFound(err error) error {
	if db.NotFound(err) {
		return fault.NotFound
	}
	return err
}

// linkMaker is the link's maker as an Actor, if they still have a live
// account.
func (s *Service) linkMaker(ctx context.Context, q *store.Queries, l publink.Link) (Actor, error) {
	if l.CreatedBy == nil {
		return Actor{}, fault.NotFound
	}
	u, err := q.GetUser(ctx, *l.CreatedBy)
	if err != nil {
		return Actor{}, notFound(err)
	}
	if u.DisabledAt != nil {
		return Actor{}, fault.NotFound
	}
	return Actor{ID: u.ID, Name: u.DisplayName, Guest: u.Kind == "guest"}, nil
}

// choose picks the pages the link shows from the space's published ones
// (in the stored order), as the package comment says: news and pages
// for a space's link, the wiki's tree for a space's or wiki's link, a
// page and its wiki subtree for a page's.
func (p *Publication) choose(rows []store.PublishedTreeRow, root int64, home *int64) {
	// shown: not a template, and the space's permissions (the link's own
	// page may have its own).
	shown := func(r store.PublishedTreeRow) bool { return !r.IsTemplate && (r.ScopeID == nil || r.ID == root) }
	kids := map[int64][]store.PublishedTreeRow{}
	for _, r := range rows {
		if r.Kind == "wiki" {
			parent := int64(0)
			if r.ParentID != nil {
				parent = *r.ParentID
			}
			kids[parent] = append(kids[parent], r)
		}
	}
	add := func(r store.PublishedTreeRow, depth int) {
		pp := PubPage{ID: r.ID, Kind: r.Kind, Slug: r.Slug, Title: r.Title, Icon: r.Icon, Depth: depth, PublishedAt: r.PublishedAt}
		if r.ParentID != nil {
			pp.ParentID = *r.ParentID
		}
		p.byID[r.ID] = len(p.Pages)
		p.bySlug[r.Slug] = r.ID
		p.Pages = append(p.Pages, pp)
	}
	// Each page once: a loop made before moves waited for each other
	// (lockTree) may still be stored.
	var tree func(parent int64, depth int)
	tree = func(parent int64, depth int) {
		for _, r := range kids[parent] {
			if _, added := p.byID[r.ID]; !added && shown(r) {
				add(r, depth)
				tree(r.ID, depth+1)
			}
		}
	}
	switch p.Kind {
	case publink.KindSpace:
		pages, news := []store.PublishedTreeRow{}, []store.PublishedTreeRow{}
		for _, r := range rows {
			switch {
			case !shown(r):
			case r.Kind == "page":
				pages = append(pages, r)
			case r.Kind == "news" && p.News:
				news = append(news, r)
			}
		}
		slices.SortStableFunc(pages, func(a, b store.PublishedTreeRow) int {
			return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		})
		slices.SortStableFunc(news, func(a, b store.PublishedTreeRow) int { return published(b).Compare(published(a)) })
		if home != nil {
			// The home page first, and shown at the link's address.
			if i := slices.IndexFunc(pages, func(r store.PublishedTreeRow) bool { return r.ID == *home }); i >= 0 {
				p.Front = *home
				pages = append(append([]store.PublishedTreeRow{pages[i]}, pages[:i]...), pages[i+1:]...)
			}
		}
		for _, r := range pages {
			add(r, 0)
		}
		for _, r := range news {
			add(r, 0)
		}
		tree(0, 0)
	case publink.KindWiki:
		tree(0, 0)
	case publink.KindPage:
		for _, r := range rows {
			if r.ID == root {
				p.Front = root
				add(r, 0)
				if r.Kind == "wiki" && mayPublish(p.access, nil) {
					tree(r.ID, 1)
				}
			}
		}
	}
}

func published(r store.PublishedTreeRow) time.Time {
	if r.PublishedAt == nil {
		return time.Time{}
	}
	return *r.PublishedAt
}

// PubContent is a shown page's published content: the blocks a public
// page may show, the shown pages that link to it, and its shown children.
type PubContent struct {
	Page        PubPage
	Blocks      []Block
	PublishedBy string
	Backlinks   []PubPage
	Children    []PubPage
}

// publicBlocks are the kinds of block a public page shows: what is the
// page's own (text, pictures, links, lines; a form as a link to its own
// page, where its sharing decides), never another part of the
// space or another server; shownBlock adds the news, library and list
// blocks a link shows.
var publicBlocks = map[string]bool{"text": true, "image": true, "links": true, "divider": true, "form": true}

// shownBlock says whether a link shows a block: the page's own kinds;
// news, a library block of the shared folder's library and a list block
// of a shown table where the link includes them.
func (p *Publication) shownBlock(b Block) bool {
	switch b.Kind {
	case "image":
		return p.images
	case "news":
		return p.News
	case "library":
		return p.Shared(b.LibraryID) != nil
	case "list":
		return p.ListShown(b.ListID)
	}
	return publicBlocks[b.Kind]
}

// PublicationContent is a shown page's published content.
func (s *Service) PublicationContent(ctx context.Context, p *Publication, id int64) (PubContent, error) {
	pg := p.Page(id)
	if pg == nil {
		return PubContent{}, fault.NotFound
	}
	q := store.New(s.pool)
	r, err := q.PublishedPage(ctx, store.PublishedPageParams{ID: id, SpaceID: p.spaceID})
	if err != nil {
		return PubContent{}, notFound(err)
	}
	var c Content
	if err := json.Unmarshal(r.PubContent, &c); err != nil {
		return PubContent{}, err
	}
	out := PubContent{Page: *pg, PublishedBy: r.PublishedBy, Blocks: []Block{}, Backlinks: []PubPage{}, Children: []PubPage{}}
	for _, b := range c.Blocks {
		if p.shownBlock(b) {
			out.Blocks = append(out.Blocks, b)
		}
	}
	if pg.Kind == "wiki" {
		ids, err := q.PublishedBacklinks(ctx, store.PublishedBacklinksParams{Ids: p.ids(), ID: id, Title: pg.Title})
		if err != nil {
			return PubContent{}, err
		}
		for _, x := range p.Pages {
			if slices.Contains(ids, x.ID) {
				out.Backlinks = append(out.Backlinks, x)
			}
			if x.Kind == "wiki" && x.ParentID == id {
				out.Children = append(out.Children, x)
			}
		}
	}
	return out, nil
}

// PubHit is a search hit among a link's pages.
type PubHit struct {
	Page    PubPage
	Snippet string
}

// SearchPublication finds words in the published title and text of the pages a link
// shows (and nothing else).
func (s *Service) SearchPublication(ctx context.Context, p *Publication, words string) ([]PubHit, error) {
	words = strings.ToLower(strings.TrimSpace(words))
	if words == "" || len(p.Pages) == 0 {
		return []PubHit{}, nil
	}
	if r := []rune(words); len(r) > 200 {
		words = string(r[:200])
	}
	rows, err := store.New(s.pool).SearchPublished(ctx, store.SearchPublishedParams{Ids: p.ids(), Q: likeEscape(words)})
	if err != nil {
		return nil, err
	}
	out := make([]PubHit, 0, len(rows))
	for _, r := range rows {
		if pg := p.Page(r.ID); pg != nil {
			out = append(out, PubHit{Page: *pg, Snippet: r.Snippet})
		}
	}
	return out, nil
}

// PublicPicture is a picture block of a shown page, as a preview no
// larger than size: the library's file the block names, read as the
// link's maker with a reader's rights, and only when a reader would see
// it (in a library under content approval, its last approved version).
func (s *Service) PublicPicture(ctx context.Context, p *Publication, pageID int64, blockID string, size int) ([]byte, string, error) {
	c, err := s.PublicationContent(ctx, p, pageID)
	if err != nil {
		return nil, "", err
	}
	i := slices.IndexFunc(c.Blocks, func(b Block) bool { return b.ID == blockID && b.Kind == "image" })
	if i < 0 {
		return nil, "", fault.NotFound
	}
	b := c.Blocks[i]
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, p.maker, p.spaceID, b.LibraryID, acl.Read)
	// A library with permissions of its own is not the space's to show,
	// whatever its maker may read there (the rule publichome.go's
	// libraries follow).
	if err != nil || o.lib.ScopeID != nil {
		return nil, "", fault.NotFound
	}
	// A reader's rights, whatever the maker's own.
	o.lv = acl.Read
	if o.fu, err = s.files.StorageUser(ctx, p.maker.files(), o.lib.StorageKey, files.PermRead); err != nil {
		return nil, "", err
	}
	d, err := s.doc(ctx, q, o, b.Path)
	if err != nil || d.IsDir || !strings.HasPrefix(d.Mime, "image/") {
		return nil, "", fault.NotFound
	}
	data, mime, _, err := s.preview(ctx, q, o, b.Path, size, size, d.ID, "")
	if err != nil {
		return nil, "", fault.NotFound
	}
	return data, mime, nil
}
