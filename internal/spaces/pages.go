package spaces

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Pages, news and wiki pages, with SharePoint's drafts and versions:
// saving keeps a minor version (0.1, 1.1...) that only editors see;
// publishing makes a major one (1.0, 2.0) that readers see. Where the space
// asks for page approval, an editor without full control submits the page
// and an owner's approval publishes it. Wiki pages publish on every save,
// with no approval, as a wiki should.

// PageInfo is a page in a list of pages.
type PageInfo struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind" enum:"page,news,wiki"`
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	ParentID int64  `json:"parentId,omitempty"`
	// State: draft (changed since published, or never published), pending
	// (waiting for approval) or published.
	State       string     `json:"state" enum:"draft,pending,published"`
	Version     string     `json:"version"`
	Published   bool       `json:"published"`
	PublishedAt *time.Time `json:"publishedAt,omitempty"`
	ModifiedAt  time.Time  `json:"modifiedAt"`
	// Unique: the page has permissions of its own.
	Unique bool `json:"unique"`
	// Icon: an emoji shown before the title ("" for none).
	Icon string `json:"icon,omitempty"`
	// IsTemplate: a wiki page new pages can start from; only editors
	// see templates.
	IsTemplate bool `json:"isTemplate,omitempty"`
	// Order: its place among its siblings in the wiki's tree.
	Order int `json:"order"`
}

// Page is one page with the content one may see: editors the latest
// version, readers the published one.
type Page struct {
	PageInfo
	Content Content `json:"content"`
	// Draft: the content shown is not the published one.
	Draft      bool       `json:"draft"`
	Level      string     `json:"level" enum:"none,read,edit,full"`
	IsHome     bool       `json:"isHome"`
	ModifiedBy string     `json:"modifiedBy"`
	Backlinks  []PageInfo `json:"backlinks,omitempty"`
	// ApprovalID: the pending approval of its publishing, if any.
	ApprovalID int64 `json:"approvalId,omitempty"`
}

// PageVersion is one kept version.
type PageVersion struct {
	Version   string    `json:"version"`
	Title     string    `json:"title"`
	Published bool      `json:"published"`
	Comment   string    `json:"comment"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"createdAt"`
	// Content is set when one version is asked for.
	Content *Content `json:"content,omitempty"`
}

func version(major, minor int32) string {
	return strconv.Itoa(int(major)) + "." + strconv.Itoa(int(minor))
}

// ParseVersion reads "1.2".
func ParseVersion(v string) (int32, int32, error) {
	a, b, ok := strings.Cut(v, ".")
	major, err1 := strconv.Atoi(a)
	minor, err2 := strconv.Atoi(b)
	if !ok || err1 != nil || err2 != nil || major < 0 || minor < 0 {
		return 0, 0, fault.Invalid("version", "Not a version")
	}
	return int32(major), int32(minor), nil
}

func infoOf(r store.SpacePage) PageInfo {
	p := PageInfo{ID: r.ID, Kind: r.Kind, Slug: r.Slug, Title: r.Title, State: r.State, Version: version(r.Major, r.Minor),
		Published: r.PubContent != nil, PublishedAt: r.PublishedAt, ModifiedAt: r.ModifiedAt, Unique: r.ScopeID != nil,
		Icon: r.Icon, IsTemplate: r.IsTemplate, Order: int(r.SortOrder)}
	if r.ParentID != nil {
		p.ParentID = *r.ParentID
	}
	return p
}

// pages lists a space's pages of a kind ("" all) one may see: editors see
// drafts, readers only what has been published (under its published
// title).
func (s *Service) pages(ctx context.Context, q *store.Queries, a access, kind string) ([]PageInfo, error) {
	rows, err := q.ListPages(ctx, store.ListPagesParams{SpaceID: a.space.ID, Kind: kind})
	if err != nil {
		return nil, err
	}
	out := []PageInfo{}
	for _, r := range rows {
		lv := a.at(r.ScopeID)
		if lv < acl.Read || (lv < acl.Edit && (!r.HasPublished || r.IsTemplate)) {
			continue
		}
		p := PageInfo{ID: r.ID, Kind: r.Kind, Slug: r.Slug, Title: r.Title, State: r.State, Version: version(r.Major, r.Minor),
			Published: r.HasPublished, PublishedAt: r.PublishedAt, ModifiedAt: r.ModifiedAt, Unique: r.ScopeID != nil,
			Icon: r.Icon, IsTemplate: r.IsTemplate, Order: int(r.SortOrder)}
		if r.ParentID != nil {
			p.ParentID = *r.ParentID
		}
		if lv < acl.Edit && r.PubTitle != nil {
			p.Title, p.State = *r.PubTitle, "published"
		}
		out = append(out, p)
	}
	return out, nil
}

// Pages lists a space's pages of a kind ("" for all).
func (s *Service) Pages(ctx context.Context, actor Actor, spaceID int64, kind string) ([]PageInfo, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return nil, err
	}
	return s.pages(ctx, q, a, kind)
}

// page is one page as one may see it; published forces the published
// version even for an editor (the space's home as readers see it is not
// needed: editors see their draft everywhere, as SharePoint does).
func (s *Service) page(ctx context.Context, q *store.Queries, a access, id int64, _ bool) (Page, error) {
	r, err := q.GetPage(ctx, store.GetPageParams{ID: id, SpaceID: a.space.ID})
	if db.NotFound(err) {
		return Page{}, fault.NotFound
	}
	if err != nil {
		return Page{}, err
	}
	return s.pageOut(ctx, q, a, r)
}

func (s *Service) pageOut(ctx context.Context, q *store.Queries, a access, r store.SpacePage) (Page, error) {
	lv := a.at(r.ScopeID)
	if lv < acl.Read || (lv < acl.Edit && r.PubContent == nil) {
		return Page{}, fault.NotFound
	}
	out := Page{PageInfo: infoOf(r), Level: lv.String(), IsHome: a.space.HomePageID != nil && *a.space.HomePageID == r.ID}
	raw := r.Content
	if lv < acl.Edit {
		raw, out.Title, out.State = r.PubContent, *r.PubTitle, "published"
	} else {
		out.Draft = r.State != "published"
	}
	if err := json.Unmarshal(raw, &out.Content); err != nil {
		return Page{}, err
	}
	who := r.ModifiedBy
	if lv < acl.Edit {
		who = r.PublishedBy
	}
	if who != nil {
		if u, err := q.GetUser(ctx, *who); err == nil {
			out.ModifiedBy = u.DisplayName
			if out.ModifiedBy == "" {
				out.ModifiedBy = u.Username
			}
		}
	}
	if r.State == "pending" && lv >= acl.Edit {
		if ap, err := q.PendingApprovalFor(ctx, store.PendingApprovalForParams{Target: "page", TargetID: r.ID, Purpose: "publish"}); err == nil {
			out.ApprovalID = ap.ID
		}
	}
	if r.Kind == "wiki" {
		rows, err := q.WikiBacklinks(ctx, store.WikiBacklinksParams{SpaceID: a.space.ID, ID: r.ID, Title: r.Title})
		if err != nil {
			return Page{}, err
		}
		out.Backlinks = []PageInfo{}
		for _, b := range rows {
			if lv := a.at(b.ScopeID); lv >= acl.Edit || lv >= acl.Read && !b.IsTemplate {
				out.Backlinks = append(out.Backlinks, PageInfo{ID: b.ID, Kind: "wiki", Slug: b.Slug, Title: b.Title, Icon: b.Icon})
			}
		}
	}
	return out, nil
}

// Page is one page by id.
func (s *Service) Page(ctx context.Context, actor Actor, spaceID, id int64) (Page, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return Page{}, err
	}
	return s.page(ctx, q, a, id, false)
}

// PageAt is one page by its address within the space.
func (s *Service) PageAt(ctx context.Context, actor Actor, spaceID int64, slug string) (Page, error) {
	q := store.New(s.pool)
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return Page{}, err
	}
	r, err := q.GetPageBySlug(ctx, store.GetPageBySlugParams{SpaceID: spaceID, Slug: slug})
	if db.NotFound(err) {
		return Page{}, fault.NotFound
	}
	if err != nil {
		return Page{}, err
	}
	return s.pageOut(ctx, q, a, r)
}

// NewPage is what making a page takes.
type NewPage struct {
	Kind  string `json:"kind" enum:"page,news,wiki"`
	Title string `json:"title" maxLength:"200"`
	// ParentID: a wiki page's parent (0: at the top).
	ParentID int64   `json:"parentId,omitempty"`
	Content  Content `json:"content,omitempty"`
	// Icon: an emoji before the title.
	Icon string `json:"icon,omitempty" maxLength:"16"`
	// A wiki page may start from a template: one of the space's template
	// pages (FromID) or a built-in one (Template, wiki.go); its text
	// takes the place of Content.
	FromID   int64  `json:"fromId,omitempty"`
	Template string `json:"template,omitempty" enum:"meeting,decision,howto,project,"`
	// IsTemplate makes the new page a template.
	IsTemplate bool `json:"isTemplate,omitempty"`
}

func cleanTitle(t string) (string, error) {
	t = strings.TrimSpace(t)
	if t == "" || len([]rune(t)) > 200 {
		return "", fault.Invalid("page_title", "Use 1 to 200 characters")
	}
	return t, nil
}

// CreatePage makes a page as a first draft (0.1); a wiki page is
// published at once (1.0). Editors make pages.
func (s *Service) CreatePage(ctx context.Context, actor Actor, spaceID int64, n NewPage) (Page, error) {
	title, err := cleanTitle(n.Title)
	if err != nil {
		return Page{}, err
	}
	var out Page
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Edit); err != nil {
			return err
		}
		icon, err := cleanIcon(n.Icon)
		if err != nil {
			return err
		}
		if n.Kind == "wiki" {
			if n.Content, err = s.startFrom(ctx, q, a, n); err != nil {
				return err
			}
		} else if n.FromID != 0 || n.Template != "" || n.IsTemplate {
			return fault.Invalid("page_template", "Only wiki pages use templates")
		}
		r, err := s.makePage(ctx, q, a.space, n.Kind, title, n.ParentID, n.Content, &actor.ID, look{icon: icon, template: n.IsTemplate})
		if err != nil {
			return err
		}
		if n.Kind == "wiki" {
			if r, err = s.publish(ctx, q, r, &actor.ID, ""); err != nil {
				return err
			}
		}
		out, err = s.pageOut(ctx, q, a, r)
		return err
	})
	if err == nil && n.Kind == "wiki" {
		s.changed(ctx, Change{SpaceID: spaceID, PageID: out.ID})
	}
	return out, err
}

// makePage writes a new page and its first version (no permission check:
// callers have made theirs; templates use it too).
func (s *Service) makePage(ctx context.Context, q *store.Queries, space store.Space, kind, title string, parentID int64, c Content, author *int64, lk look) (store.SpacePage, error) {
	if kind != "page" && kind != "news" && kind != "wiki" {
		return store.SpacePage{}, fault.Invalid("page_kind", "Unknown kind")
	}
	if parentID != 0 {
		// The parent stays out of the trash until this page is under it.
		if err := lockTree(ctx, q, space.ID); err != nil {
			return store.SpacePage{}, err
		}
	}
	parent, err := s.checkParent(ctx, q, space.ID, kind, parentID, 0)
	if err != nil {
		return store.SpacePage{}, err
	}
	if err := s.checkContent(ctx, q, space.ID, &c); err != nil {
		return store.SpacePage{}, err
	}
	slug, err := freePageSlug(ctx, q, space.ID, title)
	if err != nil {
		return store.SpacePage{}, err
	}
	raw, _ := json.Marshal(c)
	r, err := q.CreatePage(ctx, store.CreatePageParams{SpaceID: space.ID, Kind: kind, ParentID: parent, Slug: slug, Title: title,
		Content: raw, DraftText: plainText(c), CreatedBy: author, Icon: lk.icon, IsTemplate: lk.template})
	if err != nil {
		return store.SpacePage{}, err
	}
	return r, q.AddPageVersion(ctx, store.AddPageVersionParams{PageID: r.ID, Major: r.Major, Minor: r.Minor, Title: title,
		Content: raw, Published: false, AuthorID: author})
}

// checkParent allows a parent only for wiki pages, from the same space's
// wiki, and never the page itself or one below it.
func (s *Service) checkParent(ctx context.Context, q *store.Queries, spaceID int64, kind string, parentID, self int64) (*int64, error) {
	if parentID == 0 {
		return nil, nil
	}
	bad := fault.Invalid("page_parent", "The parent must be another wiki page of this space")
	if kind != "wiki" || parentID == self {
		return nil, bad
	}
	for id, depth := parentID, 0; id != 0; depth++ {
		p, err := q.GetPage(ctx, store.GetPageParams{ID: id, SpaceID: spaceID})
		if err != nil || p.Kind != "wiki" || p.ID == self || depth > 50 {
			return nil, bad
		}
		id = 0
		if p.ParentID != nil {
			id = *p.ParentID
		}
	}
	return &parentID, nil
}

// PageEdit is a saved draft.
type PageEdit struct {
	Title string `json:"title" maxLength:"200"`
	// ParentID is a wiki page's parent (0: at the top); nil leaves it
	// where it is.
	ParentID *int64  `json:"parentId,omitempty"`
	Content  Content `json:"content,omitempty"`
	Comment  string  `json:"comment,omitempty" maxLength:"500"`
	// Over, when set, is the version ("1.2") the edit was made from: the
	// save is refused when the page has moved on since, in the same
	// transaction as the save, so a change is never written over someone
	// else's unseen (the editors', and the Copilot's edit_space_page).
	Over string `json:"version,omitempty" maxLength:"32"`
}

// ErrPageChanged refuses a save over a version not the latest (Over).
var ErrPageChanged = fault.Conflict("page_changed", "The page changed meanwhile")

// SavePage keeps a new minor version (editors). A page waiting for
// approval goes back to draft and its approval is withdrawn. A wiki page
// is published at once.
func (s *Service) SavePage(ctx context.Context, actor Actor, spaceID, id int64, e PageEdit) (Page, error) {
	title, err := cleanTitle(e.Title)
	if err != nil {
		return Page{}, err
	}
	var out Page
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if e.ParentID != nil && *e.ParentID != 0 {
			if err := lockTree(ctx, q, spaceID); err != nil {
				return err
			}
		}
		a, r, err := s.lockEditable(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if e.Over != "" && e.Over != version(r.Major, r.Minor) {
			return ErrPageChanged
		}
		was := r.ParentID
		if r, err = s.saveDraft(ctx, q, a, r, title, e.ParentID, e.Content, e.Comment); err != nil {
			return err
		}
		if r.Kind == "wiki" && !samePtr(was, r.ParentID) {
			// Moved under another parent by the editor: last there.
			if err := s.placeAt(ctx, q, spaceID, r.ParentID, r.ID, -1); err != nil {
				return err
			}
		}
		if r.Kind == "wiki" {
			if r, err = s.publish(ctx, q, r, &actor.ID, e.Comment); err != nil {
				return err
			}
		}
		out, err = s.pageOut(ctx, q, a, r)
		return err
	})
	if err == nil && out.Kind == "wiki" {
		s.changed(ctx, Change{SpaceID: spaceID, PageID: id})
	}
	return out, err
}

// lockEditable serialises changes with votes and withdrawals. Read the
// version and pending state after taking the page lock, since a vote
// ahead of us may have published the draft while we waited.
func (s *Service) lockEditable(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64) (access, store.SpacePage, error) {
	if _, err := q.LockApprovalPage(ctx, store.LockApprovalPageParams{ID: id, SpaceID: spaceID}); err != nil {
		if db.NotFound(err) {
			err = fault.NotFound
		}
		return access{}, store.SpacePage{}, err
	}
	return s.editable(ctx, q, actor, spaceID, id)
}

func (s *Service) editable(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64) (access, store.SpacePage, error) {
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return access{}, store.SpacePage{}, err
	}
	r, err := q.GetPage(ctx, store.GetPageParams{ID: id, SpaceID: spaceID})
	if db.NotFound(err) {
		return access{}, store.SpacePage{}, fault.NotFound
	}
	if err != nil {
		return access{}, store.SpacePage{}, err
	}
	lv := a.at(r.ScopeID)
	if lv < acl.Edit && r.PubContent == nil {
		lv = acl.None
	}
	return a, r, acl.Need(lv, acl.Edit)
}

func (s *Service) saveDraft(ctx context.Context, q *store.Queries, a access, r store.SpacePage, title string, parentID *int64, c Content, comment string) (store.SpacePage, error) {
	parent := r.ParentID
	if parentID != nil {
		var err error
		if parent, err = s.checkParent(ctx, q, a.space.ID, r.Kind, *parentID, r.ID); err != nil {
			return r, err
		}
	}
	if err := s.checkContent(ctx, q, a.space.ID, &c); err != nil {
		return r, err
	}
	// Both SavePage and SetUp already hold the page lock.
	if r.State == "pending" {
		if err := q.CancelApprovalsFor(ctx, store.CancelApprovalsForParams{Target: "page", TargetID: r.ID}); err != nil {
			return r, err
		}
	}
	raw, _ := json.Marshal(c)
	next, err := q.SaveDraft(ctx, store.SaveDraftParams{ID: r.ID, SpaceID: a.space.ID, Title: title, Content: raw, DraftText: plainText(c),
		ParentID: parent, Major: r.Major, Minor: r.Minor + 1, ModifiedBy: &a.actor.ID})
	if err != nil {
		return r, err
	}
	return next, q.AddPageVersion(ctx, store.AddPageVersionParams{PageID: r.ID, Major: next.Major, Minor: next.Minor, Title: title,
		Content: raw, Published: false, AuthorID: &a.actor.ID, Comment: strings.TrimSpace(comment)})
}

// publish makes the latest version the next major one, which readers see.
func (s *Service) publish(ctx context.Context, q *store.Queries, r store.SpacePage, by *int64, comment string) (store.SpacePage, error) {
	return s.publishOf(ctx, q, r, by, by, comment)
}

// publishOf is publish for a page writer wrote and by let through: readers
// see the writer's name, the versions say who approved.
func (s *Service) publishOf(ctx context.Context, q *store.Queries, r store.SpacePage, writer, by *int64, comment string) (store.SpacePage, error) {
	next, err := q.PublishPage(ctx, store.PublishPageParams{ID: r.ID, SpaceID: r.SpaceID, Major: r.Major + 1, PublishedBy: writer})
	if err != nil {
		return r, err
	}
	return next, q.AddPageVersion(ctx, store.AddPageVersionParams{PageID: r.ID, Major: next.Major, Minor: 0, Title: next.Title,
		Content: next.Content, Published: true, AuthorID: by, Comment: strings.TrimSpace(comment)})
}

// PublishPage publishes a page's latest version (editors), or, where the
// space asks for page approval and one has no full control, submits it for
// approval by the page's owners.
func (s *Service) PublishPage(ctx context.Context, actor Actor, spaceID, id int64, comment string) (Page, error) {
	var out Page
	var tell func()
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, r, err := s.lockEditable(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if r.State == "pending" {
			return fault.Conflict("page_pending", "The page is waiting for approval")
		}
		if r.State == "published" {
			return fault.Conflict("page_published", "Nothing new to publish")
		}
		if a.space.PageApproval && r.Kind != "wiki" && a.at(r.ScopeID) < acl.Full {
			if err := q.SetPageState(ctx, store.SetPageStateParams{ID: r.ID, SpaceID: spaceID, State: "pending"}); err != nil {
				return err
			}
			scope := r.ScopeID
			if scope == nil {
				scope = &a.space.ScopeID
			}
			approvers, err := acl.UsersAt(ctx, q, *scope, acl.Full)
			if err != nil {
				return err
			}
			ap, err := s.newApproval(ctx, q, a, approvalSpec{target: "page", purpose: "publish", targetID: r.ID, title: r.Title,
				message: comment, approvers: approvers, mode: "any"})
			if err != nil {
				return err
			}
			tell = ap.announce
			r.State = "pending"
		} else if r, err = s.publish(ctx, q, r, &actor.ID, comment); err != nil {
			return err
		}
		out, err = s.pageOut(ctx, q, a, r)
		return err
	})
	if err == nil && tell != nil {
		tell()
	}
	if err == nil && tell == nil {
		// Published now (not sent for approval).
		s.changed(ctx, Change{SpaceID: spaceID, PageID: id})
	}
	return out, err
}

// PageVersions lists a page's versions, newest first (editors).
func (s *Service) PageVersions(ctx context.Context, actor Actor, spaceID, id int64) ([]PageVersion, error) {
	q := store.New(s.pool)
	if _, _, err := s.editable(ctx, q, actor, spaceID, id); err != nil {
		return nil, err
	}
	rows, err := q.PageVersions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]PageVersion, len(rows))
	for i, r := range rows {
		out[i] = PageVersion{Version: version(r.Major, r.Minor), Title: r.Title, Published: r.Published, Comment: r.Comment,
			Author: r.Author, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// PageVersion is one kept version with its content (editors).
func (s *Service) PageVersion(ctx context.Context, actor Actor, spaceID, id int64, v string) (PageVersion, error) {
	q := store.New(s.pool)
	if _, _, err := s.editable(ctx, q, actor, spaceID, id); err != nil {
		return PageVersion{}, err
	}
	major, minor, err := ParseVersion(v)
	if err != nil {
		return PageVersion{}, err
	}
	r, err := q.PageVersion(ctx, store.PageVersionParams{PageID: id, Major: major, Minor: minor})
	if db.NotFound(err) {
		return PageVersion{}, fault.NotFound
	}
	if err != nil {
		return PageVersion{}, err
	}
	var c Content
	if err := json.Unmarshal(r.Content, &c); err != nil {
		return PageVersion{}, err
	}
	return PageVersion{Version: v, Title: r.Title, Published: r.Published, Comment: r.Comment, CreatedAt: r.CreatedAt, Content: &c}, nil
}

// RestorePageVersion saves an old version's content as the newest draft
// (a wiki page: published).
func (s *Service) RestorePageVersion(ctx context.Context, actor Actor, spaceID, id int64, v string) (Page, error) {
	old, err := s.PageVersion(ctx, actor, spaceID, id, v)
	if err != nil {
		return Page{}, err
	}
	return s.SavePage(ctx, actor, spaceID, id, PageEdit{Title: old.Title, Content: *old.Content, Comment: "Restored " + v})
}

// errPagesBelow names no page: the person may not know of it.
var errPagesBelow = fault.New(403, "pages_below", "There are pages under this one that are not yours to delete")

// DeletePage moves a page, and every page under it, to the space's
// trash (editors; wiki.go has the trash). The space's home stays, and so
// does a page with one below it that is not the person's to edit.
func (s *Service) DeletePage(ctx context.Context, actor Actor, spaceID, id int64) error {
	var gone []store.TrashPageTreeRow
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// A page given this one as its parent meanwhile goes with it, or
		// is refused the parent.
		if err := lockTree(ctx, q, spaceID); err != nil {
			return err
		}
		a, _, err := s.lockEditable(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if a.space.HomePageID != nil && *a.space.HomePageID == id {
			return fault.Conflict("home_page", "Make another page the home page first")
		}
		if gone, err = q.TrashPageTree(ctx, store.TrashPageTreeParams{ID: id, SpaceID: spaceID, By: &actor.ID}); err != nil {
			return err
		}
		for _, g := range gone {
			if a.at(g.ScopeID) < acl.Edit {
				return errPagesBelow
			}
			if err := q.CancelApprovalsFor(ctx, store.CancelApprovalsForParams{Target: "page", TargetID: g.ID}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		for _, g := range gone {
			s.changed(ctx, Change{SpaceID: spaceID, PageID: g.ID, Gone: true})
		}
	}
	return err
}

// SetHome makes a published page the space's home (full control).
func (s *Service) SetHome(ctx context.Context, actor Actor, spaceID, id int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Full); err != nil {
			return err
		}
		r, err := q.GetPage(ctx, store.GetPageParams{ID: id, SpaceID: spaceID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		if r.Kind != "page" || r.PubContent == nil {
			return fault.Invalid("home_page", "The home page must be a published page")
		}
		return q.SetSpaceHome(ctx, store.SetSpaceHomeParams{ID: spaceID, HomePageID: &id})
	})
}

// samePtr says whether two optional ids are the same.
func samePtr(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

func freePageSlug(ctx context.Context, q *store.Queries, spaceID int64, title string) (string, error) {
	base := slugOf(title, 70)
	for i := 1; ; i++ {
		slug := base
		if i > 1 {
			slug = base + "-" + strconv.Itoa(i)
		}
		taken, err := q.PageSlugTaken(ctx, store.PageSlugTakenParams{SpaceID: spaceID, Slug: slug})
		if err != nil || !taken {
			return slug, err
		}
	}
}

// --------------------------------------------------------------------- news --

// NewsItem is a published news post in a feed.
type NewsItem struct {
	ID          int64     `json:"id"`
	SpaceID     int64     `json:"spaceId"`
	SpaceSlug   string    `json:"spaceSlug"`
	SpaceTitle  string    `json:"spaceTitle"`
	Slug        string    `json:"slug"`
	Title       string    `json:"title"`
	Teaser      string    `json:"teaser"`
	Author      string    `json:"author"`
	PublishedAt time.Time `json:"publishedAt"`
	// The post's first picture, if it has one.
	ImageLibraryID int64  `json:"imageLibraryId,omitempty"`
	ImagePath      string `json:"imagePath,omitempty"`
	// Comments: how many comments readers see under it (0 where the
	// space has comments off).
	Comments int `json:"comments"`
}

// News is a feed of published news: scope "all" (every space one can read:
// the Spaces home and the dashboard), "space" (one space), or "hub" (a hub and
// the spaces that joined it; for a space in a hub, its hub's).
func (s *Service) News(ctx context.Context, actor Actor, scope string, spaceID int64, limit int) ([]NewsItem, error) {
	q := store.New(s.pool)
	levels, err := s.myScopes(ctx, q, actor)
	if err != nil {
		return nil, err
	}
	readable := make([]int64, 0, len(levels))
	for sc := range levels {
		readable = append(readable, sc)
	}
	only := []int64{}
	switch scope {
	case "all":
	case "space", "hub":
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return nil, err
		}
		only = append(only, spaceID)
		hub := int64(0)
		if scope == "hub" {
			if a.space.IsHub {
				hub = spaceID
			} else if a.space.HubID != nil {
				hub = *a.space.HubID
			}
		}
		if hub != 0 {
			only = []int64{hub}
			joined, err := q.HubSpaces(ctx, &hub)
			if err != nil {
				return nil, err
			}
			for _, j := range joined {
				only = append(only, j.ID)
			}
		}
	default:
		return nil, fault.Invalid("news_scope", "Unknown scope")
	}
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := q.NewsFeed(ctx, store.NewsFeedParams{OnlySpaces: only, Scopes: readable, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]NewsItem, len(rows))
	for i, r := range rows {
		n := NewsItem{ID: r.ID, SpaceID: r.SpaceID, SpaceSlug: r.SpaceSlug, SpaceTitle: r.SpaceTitle, Slug: r.Slug, Author: r.Author,
			Comments: int(r.Comments)}
		if r.PubTitle != nil {
			n.Title = *r.PubTitle
		}
		if r.PublishedAt != nil {
			n.PublishedAt = *r.PublishedAt
		}
		var c Content
		_ = json.Unmarshal(r.PubContent, &c)
		for _, b := range c.Blocks {
			if b.Kind == "image" && n.ImagePath == "" {
				n.ImageLibraryID, n.ImagePath = b.LibraryID, b.Path
			}
			if b.Kind == "text" && n.Teaser == "" {
				n.Teaser = teaser(b.Text, 200)
			}
		}
		out[i] = n
	}
	return out, nil
}
