// Package comments keeps comments with mentions on the things of phase
// 8a (docs/plans/phase-8a.md, "Comments"): a table's row and a page, in
// one table. Threads are one level deep (a reply names the thread's first
// comment) and are resolved as a whole, as in Microsoft 365 and Google
// Docs.
//
// The package does not decide who may read or write: the module that owns
// the thing opens it as the person first and passes what it found (Can),
// and it says who may be mentioned (people who can read the thing), so a
// mention never tells a stranger something exists. Deck's and Files'
// comments keep their own tables (docs/todo.md).
package comments

import (
	"context"
	"slices"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
)

// The kinds of thing comments belong to.
const (
	KindRow  = "row"
	KindPage = "page"
)

// Target is the thing commented on, as its module found it for the person.
type Target struct {
	Kind string
	ID   int64
	// Title and Link name it in a mention's notification.
	Title, Link string
	// CanManage: the person may resolve and delete anyone's comments
	// (the thing's editors); everyone may change and delete their own.
	CanManage bool
	// MayRead says whether someone may read the thing: only they can be
	// mentioned.
	MayRead func(ctx context.Context, userID int64) (bool, error)
}

// Comment as the API shows it.
type Comment struct {
	ID         int64      `json:"id"`
	ParentID   int64      `json:"parentId,omitempty"`
	AuthorID   int64      `json:"authorId,omitempty"`
	AuthorName string     `json:"authorName"`
	Body       string     `json:"body"`
	Mentions   []int64    `json:"mentions"`
	Resolved   bool       `json:"resolved"`
	CreatedAt  time.Time  `json:"createdAt"`
	EditedAt   *time.Time `json:"editedAt,omitempty"`
	Mine       bool       `json:"mine"`
}

// Service writes comments and tells the people mentioned.
type Service struct {
	notes *notifications.Service
}

// New makes the Service; notes nil sends no notifications (tests).
func New(notes *notifications.Service) *Service { return &Service{notes: notes} }

// List is a thing's comments, oldest first.
func (s *Service) List(ctx context.Context, q *store.Queries, me int64, t Target) ([]Comment, error) {
	rows, err := q.ThreadCommentsOf(ctx, store.ThreadCommentsOfParams{Kind: t.Kind, TargetID: t.ID})
	if err != nil {
		return nil, err
	}
	out := make([]Comment, len(rows))
	for i, r := range rows {
		c := Comment{ID: r.ID, AuthorName: r.AuthorName, Body: r.Body, Mentions: r.Mentions, Resolved: r.ResolvedAt != nil,
			CreatedAt: r.CreatedAt, EditedAt: r.EditedAt}
		if r.ParentID != nil {
			c.ParentID = *r.ParentID
		}
		if r.AuthorID != nil {
			c.AuthorID = *r.AuthorID
			c.Mine = *r.AuthorID == me
		}
		out[i] = c
	}
	return out, nil
}

func clean(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" || len([]rune(body)) > 10000 {
		return "", fault.Invalid("comment_body", "Use 1 to 10,000 characters")
	}
	return body, nil
}

// mentionable keeps the mentioned people who may read the thing, once
// each; anyone else is refused, so a mention never shares the thing.
func mentionable(ctx context.Context, t Target, ids []int64) ([]int64, error) {
	ids = append([]int64{}, ids...) // never nil: the column is NOT NULL
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, id := range ids {
		ok, err := t.MayRead(ctx, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fault.Invalid("comment_mention", "Someone mentioned cannot see this")
		}
	}
	return ids, nil
}

// Add writes a comment (or a reply to a thread) and tells the people
// newly mentioned. The returned function announces their notifications;
// call it after the transaction commits.
func (s *Service) Add(ctx context.Context, q *store.Queries, me int64, myName string, t Target, parent int64, body string, mentions []int64) (Comment, func(), error) {
	body, err := clean(body)
	if err != nil {
		return Comment{}, nil, err
	}
	var parentID *int64
	if parent != 0 {
		p, err := q.GetThreadComment(ctx, store.GetThreadCommentParams{ID: parent, Kind: t.Kind, TargetID: t.ID})
		if db.NotFound(err) {
			return Comment{}, nil, fault.NotFound
		}
		if err != nil {
			return Comment{}, nil, err
		}
		if p.ParentID != nil {
			parent = *p.ParentID // one level: a reply to a reply joins the thread
		}
		parentID = &parent
	}
	if mentions, err = mentionable(ctx, t, mentions); err != nil {
		return Comment{}, nil, err
	}
	r, err := q.CreateThreadComment(ctx, store.CreateThreadCommentParams{Kind: t.Kind, TargetID: t.ID, ParentID: parentID, AuthorID: &me,
		Body: body, Mentions: mentions})
	if err != nil {
		return Comment{}, nil, err
	}
	after, err := s.tell(ctx, q, me, myName, t, mentions, nil)
	if err != nil {
		return Comment{}, nil, err
	}
	return Comment{ID: r.ID, ParentID: parent, AuthorID: me, AuthorName: myName, Body: r.Body, Mentions: r.Mentions, CreatedAt: r.CreatedAt, Mine: true}, after, nil
}

// tell notifies the people in mentions who were not in before (an edit
// tells only whom it adds), never the author.
func (s *Service) tell(ctx context.Context, q *store.Queries, me int64, myName string, t Target, mentions, before []int64) (func(), error) {
	var calls []func()
	if s.notes != nil {
		for _, id := range mentions {
			if id == me || slices.Contains(before, id) {
				continue
			}
			f, err := s.notes.Notify(ctx, q, id, "mention", myName+" mentioned you in "+t.Title, t.Link)
			if err != nil {
				return nil, err
			}
			calls = append(calls, f)
		}
	}
	return func() {
		for _, f := range calls {
			f()
		}
	}, nil
}

// own loads one of the thing's comments.
func own(ctx context.Context, q *store.Queries, t Target, id int64) (store.Comment, error) {
	c, err := q.GetThreadComment(ctx, store.GetThreadCommentParams{ID: id, Kind: t.Kind, TargetID: t.ID})
	if db.NotFound(err) {
		return c, fault.NotFound
	}
	return c, err
}

// Edit changes one's own comment.
func (s *Service) Edit(ctx context.Context, q *store.Queries, me int64, myName string, t Target, id int64, body string, mentions []int64) (func(), error) {
	c, err := own(ctx, q, t, id)
	if err != nil {
		return nil, err
	}
	if c.AuthorID == nil || *c.AuthorID != me {
		return nil, fault.Forbidden
	}
	if body, err = clean(body); err != nil {
		return nil, err
	}
	if mentions, err = mentionable(ctx, t, mentions); err != nil {
		return nil, err
	}
	if _, err := q.EditThreadComment(ctx, store.EditThreadCommentParams{ID: id, Body: body, Mentions: mentions}); err != nil {
		return nil, err
	}
	return s.tell(ctx, q, me, myName, t, mentions, c.Mentions)
}

// Resolve marks a thread done (on) or open again, at its first comment:
// the thread's starter or the thing's editors.
func (s *Service) Resolve(ctx context.Context, q *store.Queries, me int64, t Target, id int64, on bool) error {
	c, err := own(ctx, q, t, id)
	if err != nil {
		return err
	}
	if c.ParentID != nil {
		return fault.Invalid("comment_thread", "Resolve the thread at its first comment")
	}
	if !t.CanManage && (c.AuthorID == nil || *c.AuthorID != me) {
		return fault.Forbidden
	}
	var by *int64
	if on {
		by = &me
	}
	return q.ResolveThread(ctx, store.ResolveThreadParams{ID: id, ResolvedBy: by})
}

// Delete removes one's own comment (an editor: anyone's); a thread's
// first comment takes its replies with it.
func (s *Service) Delete(ctx context.Context, q *store.Queries, me int64, t Target, id int64) error {
	c, err := own(ctx, q, t, id)
	if err != nil {
		return err
	}
	if !t.CanManage && (c.AuthorID == nil || *c.AuthorID != me) {
		return fault.Forbidden
	}
	return q.DeleteThreadComment(ctx, id)
}

// DeleteAllOf removes a thing's comments, with the thing.
func (s *Service) DeleteAllOf(ctx context.Context, q *store.Queries, kind string, target int64) error {
	return q.DeleteThreadCommentsOf(ctx, store.DeleteThreadCommentsOfParams{Kind: kind, TargetID: target})
}
