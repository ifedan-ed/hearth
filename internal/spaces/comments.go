package spaces

// Comments under pages, news posts and wiki pages (docs/spaces.md,
// "Comments"), written by internal/comments and checked by
// internal/moderation. This file decides who may do what:
//
//   - Comments show to whoever can see the page, as it is shown to them
//     (readers: the published page). A space's home page and wiki
//     templates have none: a home is the space's front door, and a
//     template is not read.
//   - The space's comments setting says who may write: off (nobody, and
//     nothing is listed), members (Can edit and up) or readers (anyone
//     who can view the page, guests included).
//   - Everyone changes and deletes their own; the page's managers (Can
//     manage) delete any and review held ones. Admins review everywhere
//     from Administration (AdminHeld).
//   - A mention may name only someone who can see the page.
//   - Public links (publish.go, site) never show comments: they draw
//     blocks only, so there is nothing to leave out there.
//
// Moderation runs before the transaction that writes (a model may take
// seconds), on the text alone. Every approval and rejection is in the
// audit log, without the comment's text.

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"hearth/internal/acl"
	"hearth/internal/audit"
	"hearth/internal/comments"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/moderation"
)

// The space's comments setting (spaces.comments).
const (
	CommentsOff     = "off"
	CommentsMembers = "members"
	CommentsReaders = "readers"
)

// Event is the event stream's type for Spaces; data {"comments": page}
// tells the tabs showing a page's comments that they changed, and a tab
// reads them again. (One short name: every event type is in the first
// page's script.)
const Event = "spaces"

// CommentsView is a page's comments and what the person may do there.
type CommentsView struct {
	// On: the page takes comments (the space's setting, not a home page
	// or template). Off: Comments is empty.
	On bool `json:"on"`
	// CanComment: the person may write; CanManage: they delete any
	// comment and review held ones.
	CanComment bool               `json:"canComment"`
	CanManage  bool               `json:"canManage"`
	Comments   []comments.Comment `json:"comments"`
}

// NewComment is a comment or a reply as written.
type NewComment struct {
	// ParentID answers a thread (a reply to a reply joins its thread).
	ParentID int64  `json:"parentId,omitempty"`
	Body     string `json:"body" minLength:"1" maxLength:"10000"`
	// Mentions are the people named with @, each able to see the page.
	Mentions []int64 `json:"mentions,omitempty" maxItems:"50"`
}

// pageComments is one page as its comments need it.
type pageComments struct {
	a      access
	page   store.SpacePage
	level  acl.Level
	target comments.Target
	on     bool
	write  bool
}

// commentsAt opens a page's comments for the person: 404 when they
// cannot see the page.
func (s *Service) commentsAt(ctx context.Context, q *store.Queries, actor Actor, spaceID, pageID int64) (pageComments, error) {
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return pageComments{}, err
	}
	r, err := q.GetPage(ctx, store.GetPageParams{ID: pageID, SpaceID: spaceID})
	if db.NotFound(err) {
		return pageComments{}, fault.NotFound
	}
	if err != nil {
		return pageComments{}, err
	}
	lv := a.at(r.ScopeID)
	published := r.PubContent != nil
	if lv < acl.Read || (lv < acl.Edit && !published) {
		return pageComments{}, fault.NotFound
	}
	title := r.Title
	if lv < acl.Edit && r.PubTitle != nil {
		title = *r.PubTitle
	}
	link := pageLink(a.space.Slug, r.ID, r.Kind)
	home := a.space.HomePageID != nil && *a.space.HomePageID == r.ID
	pc := pageComments{a: a, page: r, level: lv, on: a.space.Comments != CommentsOff && !home && !r.IsTemplate}
	pc.write = pc.on && (lv >= acl.Edit || a.space.Comments == CommentsReaders && lv >= acl.Read)
	pc.target = comments.Target{Kind: comments.KindPage, ID: r.ID, Title: title, Link: link, CanManage: lv >= acl.Full,
		MayRead: s.mayRead(q, a.space.ScopeID, r)}
	return pc, nil
}

// mayRead is maySee for a page of the space with this scope.
func (s *Service) mayRead(q *store.Queries, scope int64, r store.SpacePage) func(context.Context, int64) (bool, error) {
	if r.ScopeID != nil {
		scope = *r.ScopeID
	}
	return func(ctx context.Context, userID int64) (bool, error) {
		return s.maySee(ctx, q, userID, scope, r.PubContent != nil)
	}
}

// maySee says whether someone can see a page of a scope (readers only a
// published one): a mention may name only them.
func (s *Service) maySee(ctx context.Context, q *store.Queries, userID, scope int64, published bool) (bool, error) {
	u, err := q.GetUser(ctx, userID)
	if db.NotFound(err) {
		return false, nil
	}
	if err != nil || u.DisabledAt != nil {
		return false, err
	}
	lv, err := acl.Levels(ctx, q, acl.Subject{ID: userID, Guest: u.Kind == "guest"}, []int64{scope})
	if err != nil {
		return false, err
	}
	return lv[scope] >= acl.Edit || published && lv[scope] >= acl.Read, nil
}

// Comments lists a page's comments with what the person may do.
func (s *Service) Comments(ctx context.Context, actor Actor, spaceID, pageID int64) (CommentsView, error) {
	q := store.New(s.pool)
	pc, err := s.commentsAt(ctx, q, actor, spaceID, pageID)
	if err != nil {
		return CommentsView{}, err
	}
	v := CommentsView{On: pc.on, CanComment: pc.write, CanManage: pc.on && pc.target.CanManage, Comments: []comments.Comment{}}
	if !pc.on {
		return v, nil
	}
	v.Comments, err = s.comments.List(ctx, q, actor.ID, pc.target)
	return v, err
}

// verdict checks a text under the space's moderation, before any write.
// A page whose comments one may not write is refused first, so no model
// is asked for nothing.
func (s *Service) verdict(ctx context.Context, actor Actor, spaceID, pageID int64, body string, needWrite bool) (moderation.Verdict, error) {
	pc, err := s.commentsAt(ctx, store.New(s.pool), actor, spaceID, pageID)
	if err != nil {
		return moderation.Verdict{}, err
	}
	if !pc.on {
		return moderation.Verdict{}, fault.Conflict("comments_off", "Comments are off here")
	}
	if needWrite && !pc.write {
		return moderation.Verdict{}, fault.Forbidden
	}
	if _, err := comments.Clean(body); err != nil {
		return moderation.Verdict{}, err
	}
	if s.mod == nil {
		return moderation.Verdict{}, nil
	}
	return s.mod.Check(ctx, pc.a.space.Moderation, body)
}

// AddComment writes a comment or a reply: posted, held for review, or
// refused with a short reason (moderation).
func (s *Service) AddComment(ctx context.Context, actor Actor, spaceID, pageID int64, n NewComment) (comments.Comment, error) {
	v, err := s.verdict(ctx, actor, spaceID, pageID, n.Body, true)
	if err != nil {
		return comments.Comment{}, err
	}
	var c comments.Comment
	var after func()
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		pc, err := s.commentsAt(ctx, q, actor, spaceID, pageID)
		if err != nil {
			return err
		}
		if !pc.write {
			return fault.Forbidden
		}
		c, after, err = s.comments.Add(ctx, q, actor.ID, actor.Name, pc.target, n.ParentID, n.Body, n.Mentions, v)
		return err
	})
	if err != nil {
		return comments.Comment{}, err
	}
	after()
	s.commentsChanged(ctx, pageID)
	return c, nil
}

// EditComment changes one's own comment; the new text is moderated as a
// new comment is. One who may no longer write may still not edit.
func (s *Service) EditComment(ctx context.Context, actor Actor, spaceID, pageID, id int64, n NewComment) error {
	v, err := s.verdict(ctx, actor, spaceID, pageID, n.Body, true)
	if err != nil {
		return err
	}
	var after func()
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		pc, err := s.commentsAt(ctx, q, actor, spaceID, pageID)
		if err != nil {
			return err
		}
		after, err = s.comments.Edit(ctx, q, actor.ID, actor.Name, pc.target, id, n.Body, n.Mentions, v)
		return err
	})
	if err != nil {
		return err
	}
	after()
	s.commentsChanged(ctx, pageID)
	return nil
}

// DeleteComment removes one's own comment, or any (managers); a thread's
// first comment takes its replies.
func (s *Service) DeleteComment(ctx context.Context, actor Actor, spaceID, pageID, id int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		pc, err := s.commentsAt(ctx, q, actor, spaceID, pageID)
		if err != nil {
			return err
		}
		return s.comments.Delete(ctx, q, actor.ID, pc.target, id)
	})
	if err == nil {
		s.commentsChanged(ctx, pageID)
	}
	return err
}

// ReactComment gives (on) or takes back a reaction: anyone who can see
// the page and its comments.
func (s *Service) ReactComment(ctx context.Context, actor Actor, spaceID, pageID, id int64, reaction string, on bool) error {
	q := store.New(s.pool)
	pc, err := s.commentsAt(ctx, q, actor, spaceID, pageID)
	if err != nil {
		return err
	}
	if !pc.on {
		return fault.Conflict("comments_off", "Comments are off here")
	}
	if err := s.comments.React(ctx, q, actor.ID, pc.target, id, reaction, on); err != nil {
		return err
	}
	s.commentsChanged(ctx, pageID)
	return nil
}

// WatchComments marks a tab as showing a page's comments, so it hears of
// changes (Event) for events.WatchFor.
func (s *Service) WatchComments(ctx context.Context, actor Actor, session string, spaceID, pageID int64) error {
	if _, err := s.commentsAt(ctx, store.New(s.pool), actor, spaceID, pageID); err != nil {
		return err
	}
	if s.hub == nil || session == "" {
		return nil
	}
	return s.hub.Watch(ctx, commentsTopic(pageID), actor.ID, session)
}

func commentsTopic(pageID int64) string { return "page-comments:" + strconv.FormatInt(pageID, 10) }

// commentsChanged tells the tabs showing the page's comments. Best
// effort after the change committed: a tab that misses it reads them
// when it next opens the page.
func (s *Service) commentsChanged(ctx context.Context, pageID int64) {
	if s.hub == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.hub.PublishWatchers(ctx, commentsTopic(pageID), Event, map[string]int64{"comments": pageID}); err != nil {
		s.log.WarnContext(ctx, "spaces: comments event not sent", "page", pageID, "err", err)
	}
}

// Mentionable are people whose names match q and who can see the page:
// the composer's @ list. Guests are found only by their exact user name
// or address, as everywhere.
type Mentionable struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

// CommentPeople lists up to 8 people one may mention on a page.
func (s *Service) CommentPeople(ctx context.Context, actor Actor, spaceID, pageID int64, query string) ([]Mentionable, error) {
	q := store.New(s.pool)
	pc, err := s.commentsAt(ctx, q, actor, spaceID, pageID)
	if err != nil {
		return nil, err
	}
	out := []Mentionable{}
	if !pc.write {
		return out, nil
	}
	rows, err := q.SearchPeople(ctx, store.SearchPeopleParams{Q: query, Lim: 40})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if len(out) == 8 {
			break
		}
		if ok, err := pc.target.MayRead(ctx, r.ID); err != nil {
			return nil, err
		} else if ok {
			name := r.DisplayName
			if name == "" {
				name = r.Username
			}
			out = append(out, Mentionable{ID: r.ID, Username: r.Username, Name: name})
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- review --

// HeldComment is a comment waiting for review, with its page.
type HeldComment struct {
	ID         int64             `json:"id"`
	Body       string            `json:"body"`
	Author     string            `json:"author"`
	CreatedAt  time.Time         `json:"createdAt"`
	Scores     moderation.Scores `json:"scores,omitempty"`
	PageID     int64             `json:"pageId"`
	PageTitle  string            `json:"pageTitle"`
	SpaceID    int64             `json:"spaceId"`
	SpaceTitle string            `json:"spaceTitle"`
	// Link opens the page.
	Link string `json:"link"`
}

// Held lists the comments waiting for the person's review: on the pages
// they manage (Can manage).
func (s *Service) Held(ctx context.Context, actor Actor) ([]HeldComment, error) {
	q := store.New(s.pool)
	scopes, err := s.managedScopes(ctx, q, actor)
	if err != nil {
		return nil, err
	}
	return s.held(ctx, q, false, scopes)
}

// HeldCount is how many wait for the person's review (the Approvals
// count).
func (s *Service) HeldCount(ctx context.Context, actor Actor) (int64, error) {
	q := store.New(s.pool)
	scopes, err := s.managedScopes(ctx, q, actor)
	if err != nil || len(scopes) == 0 {
		return 0, err
	}
	return q.CountHeldPageComments(ctx, scopes)
}

// AdminHeld lists every held comment, for the admins.
func (s *Service) AdminHeld(ctx context.Context) ([]HeldComment, error) {
	return s.held(ctx, store.New(s.pool), true, nil)
}

func (s *Service) managedScopes(ctx context.Context, q *store.Queries, actor Actor) ([]int64, error) {
	levels, err := s.myScopes(ctx, q, actor)
	if err != nil {
		return nil, err
	}
	out := []int64{}
	for sc, lv := range levels {
		if lv >= acl.Full {
			out = append(out, sc)
		}
	}
	return out, nil
}

func (s *Service) held(ctx context.Context, q *store.Queries, everywhere bool, scopes []int64) ([]HeldComment, error) {
	if scopes == nil {
		scopes = []int64{}
	}
	rows, err := q.HeldPageComments(ctx, store.HeldPageCommentsParams{Everywhere: everywhere, Scopes: scopes})
	if err != nil {
		return nil, err
	}
	out := make([]HeldComment, len(rows))
	for i, r := range rows {
		out[i] = HeldComment{ID: r.ID, Body: r.Body, Author: r.AuthorName, CreatedAt: r.CreatedAt, Scores: scoresOf(r.Scores),
			PageID: r.PageID, PageTitle: r.PageTitle, SpaceID: r.SpaceID, SpaceTitle: r.SpaceTitle, Link: pageLink(r.SpaceSlug, r.PageID, r.PageKind)}
	}
	return out, nil
}

// Review approves (shown to every reader; its mentions told) or rejects
// (deleted) a held comment: the page's managers, or an admin (asAdmin,
// checked by the caller). Recorded in the audit log without the text.
func (s *Service) Review(ctx context.Context, actor Actor, id int64, approve, asAdmin bool) error {
	var after func()
	var pageID int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		c, err := q.PageCommentOf(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		pageID = c.PageID
		var t comments.Target
		if asAdmin {
			// Admins need not be in the space: the target is built from
			// the page itself.
			r, err := q.GetPage(ctx, store.GetPageParams{ID: c.PageID, SpaceID: c.SpaceID})
			if err != nil {
				return err
			}
			sp, err := q.GetSpace(ctx, c.SpaceID)
			if err != nil {
				return err
			}
			title := r.Title
			if r.PubTitle != nil {
				title = *r.PubTitle
			}
			t = comments.Target{Kind: comments.KindPage, ID: r.ID, Title: title, Link: pageLink(sp.Slug, r.ID, r.Kind), CanManage: true,
				MayRead: s.mayRead(q, sp.ScopeID, r)}
		} else {
			pc, err := s.commentsAt(ctx, q, actor, c.SpaceID, c.PageID)
			if err != nil {
				return err
			}
			if !pc.target.CanManage {
				return fault.NotFound
			}
			t = pc.target
		}
		if !c.Held {
			return fault.Conflict("comment_not_held", "This comment is not waiting for review")
		}
		action := audit.CommentRejected
		if approve {
			action = audit.CommentApproved
			if after, err = s.comments.Release(ctx, q, t, id); err != nil {
				return err
			}
		} else if err := s.comments.Delete(ctx, q, actor.ID, t, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: actor.ID, Name: actor.Name}, action,
			audit.Target{Type: "page", ID: t.ID, Name: t.Title}, map[string]any{"comment": id, "space": c.SpaceID, "admin": asAdmin})
	})
	if err != nil {
		return err
	}
	if after != nil {
		after()
	}
	s.commentsChanged(ctx, pageID)
	return nil
}

// pageLink is a page's address in the web app.
func pageLink(slug string, id int64, kind string) string {
	if kind == "wiki" {
		return "/spaces/" + slug + "/wiki/" + strconv.FormatInt(id, 10)
	}
	return "/spaces/" + slug + "/pages/" + strconv.FormatInt(id, 10)
}

// scoresOf reads a held comment's stored scores.
func scoresOf(raw []byte) moderation.Scores {
	var sc moderation.Scores
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &sc)
	}
	return sc
}
