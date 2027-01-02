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
	"encoding/json"
	"slices"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/moderation"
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
	// and review held ones (the thing's managers); everyone may change
	// and delete their own.
	CanManage bool
	// MayRead says whether someone may read the thing: only they can be
	// mentioned.
	MayRead func(ctx context.Context, userID int64) (bool, error)
}

// Comment as the API shows it.
type Comment struct {
	ID         int64   `json:"id"`
	ParentID   int64   `json:"parentId,omitempty"`
	AuthorID   int64   `json:"authorId,omitempty"`
	AuthorName string  `json:"authorName"`
	Body       string  `json:"body"`
	Mentions   []int64 `json:"mentions"`
	// Mentioned are those people's names, to mark their @ in the text.
	Mentioned []Person   `json:"mentioned"`
	Resolved  bool       `json:"resolved"`
	CreatedAt time.Time  `json:"createdAt"`
	EditedAt  *time.Time `json:"editedAt,omitempty"`
	Mine      bool       `json:"mine"`
	// Held: waiting for review; only its author and the managers see it.
	Held bool `json:"held,omitempty"`
	// Scores are a held comment's moderation scores, for managers.
	Scores    moderation.Scores `json:"scores,omitempty"`
	Reactions []Reaction        `json:"reactions"`
}

// Person is someone a comment mentions.
type Person struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

// The reactions there are (comment_reactions.reaction).
var Reactions = []string{"like", "love", "celebrate", "laugh", "wow", "sad"}

// Reaction is how many gave one reaction to a comment, and whether the
// person asking did.
type Reaction struct {
	Reaction string `json:"reaction" enum:"like,love,celebrate,laugh,wow,sad"`
	Count    int    `json:"count"`
	Mine     bool   `json:"mine"`
}

// Service writes comments and tells the people mentioned.
type Service struct {
	notes *notifications.Service
}

// New makes the Service; notes nil sends no notifications (tests).
func New(notes *notifications.Service) *Service { return &Service{notes: notes} }

// List is a thing's latest comments, oldest first, with their reactions: held
// ones only for their authors and the managers.
func (s *Service) List(ctx context.Context, q *store.Queries, me int64, t Target) ([]Comment, error) {
	rows, err := q.ThreadCommentsOf(ctx, store.ThreadCommentsOfParams{Kind: t.Kind, TargetID: t.ID, Me: me, Reviewer: t.CanManage})
	if err != nil {
		return nil, err
	}
	slices.Reverse(rows)
	reacts, err := q.ReactionsOf(ctx, store.ReactionsOfParams{Kind: t.Kind, TargetID: t.ID, Me: me})
	if err != nil {
		return nil, err
	}
	byComment := map[int64][]Reaction{}
	for _, r := range reacts {
		byComment[r.CommentID] = append(byComment[r.CommentID], Reaction{Reaction: r.Reaction, Count: int(r.N), Mine: r.Mine})
	}
	people, err := mentioned(ctx, q, rows)
	if err != nil {
		return nil, err
	}
	out := make([]Comment, len(rows))
	for i, r := range rows {
		c := Comment{ID: r.ID, AuthorName: r.AuthorName, Body: r.Body, Mentions: r.Mentions, Mentioned: []Person{}, Resolved: r.ResolvedAt != nil,
			CreatedAt: r.CreatedAt, EditedAt: r.EditedAt, Held: r.Held, Reactions: byComment[r.ID]}
		if c.Reactions == nil {
			c.Reactions = []Reaction{}
		}
		if r.ParentID != nil {
			c.ParentID = *r.ParentID
		}
		if r.AuthorID != nil {
			c.AuthorID = *r.AuthorID
			c.Mine = *r.AuthorID == me
		}
		for _, id := range r.Mentions {
			if p, ok := people[id]; ok {
				c.Mentioned = append(c.Mentioned, p)
			}
		}
		if r.Held && t.CanManage && len(r.Scores) > 0 {
			_ = json.Unmarshal(r.Scores, &c.Scores)
		}
		out[i] = c
	}
	return out, nil
}

// mentioned reads the names of everyone the comments mention, in one
// query.
func mentioned(ctx context.Context, q *store.Queries, rows []store.ThreadCommentsOfRow) (map[int64]Person, error) {
	var ids []int64
	for _, r := range rows {
		ids = append(ids, r.Mentions...)
	}
	out := map[int64]Person{}
	if len(ids) == 0 {
		return out, nil
	}
	ps, err := q.MentionedPeople(ctx, ids)
	for _, p := range ps {
		out[p.ID] = Person{ID: p.ID, Username: p.Username, Name: p.Name}
	}
	return out, err
}

// Clean checks a comment's text as Add and Edit will, so a caller can
// refuse an empty one before asking a model about it.
func Clean(body string) (string, error) { return clean(body) }

// held reads a verdict: a refusal is an error; a hold gives the scores
// to keep. The zero Verdict (no moderation) posts.
func held(v moderation.Verdict) (bool, []byte, error) {
	switch v.Action {
	case moderation.Block:
		return false, nil, moderation.Refusal(v.Category)
	case moderation.Hold:
		raw, _ := json.Marshal(v.Scores)
		return true, raw, nil
	}
	return false, nil, nil
}

func clean(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" || len([]rune(body)) > 10000 {
		return "", fault.Invalid("comment_body", "Use 1 to 10,000 characters")
	}
	return body, nil
}

// mentionable keeps the mentioned people who may read the thing, once
// each; anyone else is refused, so a mention never shares the thing. Who
// was mentioned before and may no longer read it is left out instead.
func mentionable(ctx context.Context, t Target, ids, before []int64) ([]int64, error) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	out := []int64{} // never nil: the column is NOT NULL
	for _, id := range slices.Compact(ids) {
		ok, err := t.MayRead(ctx, id)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, id)
		} else if !slices.Contains(before, id) {
			return nil, fault.Invalid("comment_mention", "Someone mentioned cannot see this")
		}
	}
	return out, nil
}

// Add writes a comment (or a reply to a thread) as moderation decided (v:
// refused, held or posted) and tells the people newly mentioned, unless
// it is held. The returned function announces their notifications;
// call it after the transaction commits.
func (s *Service) Add(ctx context.Context, q *store.Queries, me int64, myName string, t Target, parent int64, body string, mentions []int64, v moderation.Verdict) (Comment, func(), error) {
	body, err := clean(body)
	if err != nil {
		return Comment{}, nil, err
	}
	hold, scores, err := held(v)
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
		if p.Held && !t.CanManage && (p.AuthorID == nil || *p.AuthorID != me) {
			return Comment{}, nil, fault.NotFound // a held comment others cannot see
		}
		if p.ParentID != nil {
			parent = *p.ParentID // one level: a reply to a reply joins the thread
		}
		parentID = &parent
	}
	if mentions, err = mentionable(ctx, t, mentions, nil); err != nil {
		return Comment{}, nil, err
	}
	r, err := q.CreateThreadComment(ctx, store.CreateThreadCommentParams{Kind: t.Kind, TargetID: t.ID, ParentID: parentID, AuthorID: &me,
		Body: body, Mentions: mentions, Held: hold, Scores: scores})
	if err != nil {
		return Comment{}, nil, err
	}
	after := func() {}
	if !hold {
		if after, err = s.tell(ctx, q, me, myName, t, mentions, nil); err != nil {
			return Comment{}, nil, err
		}
	}
	return Comment{ID: r.ID, ParentID: parent, AuthorID: me, AuthorName: myName, Body: r.Body, Mentions: r.Mentions, CreatedAt: r.CreatedAt,
		Mine: true, Held: hold, Reactions: []Reaction{}, Mentioned: []Person{}}, after, nil
}

// Release approves a held comment (a manager): every reader sees it from
// now on and the people it mentions, who may still read the thing, are
// told, as by its author.
func (s *Service) Release(ctx context.Context, q *store.Queries, t Target, id int64) (func(), error) {
	if !t.CanManage {
		return nil, fault.Forbidden
	}
	c, err := own(ctx, q, t, id)
	if err != nil {
		return nil, err
	}
	if !c.Held {
		return nil, fault.Conflict("comment_not_held", "This comment is not waiting for review")
	}
	r, err := q.ReleaseThreadComment(ctx, id)
	if db.NotFound(err) {
		return nil, fault.Conflict("comment_not_held", "This comment is not waiting for review")
	}
	if err != nil {
		return nil, err
	}
	var author int64
	name := "Someone"
	if r.AuthorID != nil {
		author = *r.AuthorID
		if u, err := q.GetUser(ctx, author); err == nil {
			name = u.DisplayName
			if name == "" {
				name = u.Username
			}
		}
	}
	mentions, err := mentionable(ctx, t, r.Mentions, r.Mentions)
	if err != nil {
		return nil, err
	}
	return s.tell(ctx, q, author, name, t, mentions, nil)
}

// React gives (on) or takes back one of the Reactions on a comment one
// can see.
func (s *Service) React(ctx context.Context, q *store.Queries, me int64, t Target, id int64, reaction string, on bool) error {
	if !slices.Contains(Reactions, reaction) {
		return fault.Invalid("comment_reaction", "Unknown reaction")
	}
	c, err := own(ctx, q, t, id)
	if err != nil {
		return err
	}
	if c.Held && !t.CanManage && (c.AuthorID == nil || *c.AuthorID != me) {
		return fault.NotFound
	}
	if on {
		return q.AddReaction(ctx, store.AddReactionParams{CommentID: id, UserID: me, Reaction: reaction})
	}
	return q.RemoveReaction(ctx, store.RemoveReactionParams{CommentID: id, UserID: me, Reaction: reaction})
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
			f, err := s.notes.Notify(ctx, q, id, notifications.KindMention, myName+" mentioned you in "+t.Title, t.Link)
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

// Edit changes one's own comment, as moderation decided on the new text
// (v): refused leaves it as it was; held puts it aside for review again
// (a held comment's mentions are told when it is released); posted tells
// whom it newly mentions.
func (s *Service) Edit(ctx context.Context, q *store.Queries, me int64, myName string, t Target, id int64, body string, mentions []int64, v moderation.Verdict) (func(), error) {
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
	hold, scores, err := held(v)
	if err != nil {
		return nil, err
	}
	if mentions, err = mentionable(ctx, t, mentions, c.Mentions); err != nil {
		return nil, err
	}
	if _, err := q.EditThreadComment(ctx, store.EditThreadCommentParams{ID: id, Body: body, Mentions: mentions, Held: hold, Scores: scores}); err != nil {
		return nil, err
	}
	if hold {
		return func() {}, nil
	}
	told := c.Mentions
	if c.Held {
		told = nil // nobody was told of it while it was held
	}
	return s.tell(ctx, q, me, myName, t, mentions, told)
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
