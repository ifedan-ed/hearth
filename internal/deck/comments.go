package deck

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/plaintext"
)

// Comment is one comment on a card.
type Comment struct {
	ID        int64      `json:"id"`
	CardID    int64      `json:"cardId"`
	Author    Person     `json:"author"`
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"createdAt"`
	EditedAt  *time.Time `json:"editedAt,omitempty"`
	// Mentions are the people the body names with @username, who can see
	// the board (the web app marks them).
	Mentions []Mention `json:"mentions"`
}

// Mention is one @username in a comment.
type Mention struct {
	Username string `json:"username"`
	Name     string `json:"name"`
}

var errEmptyComment = fault.Invalid("empty", "Write something")

// reMention finds @username: a user name's characters after an @ that
// starts a word, inside Markdown's marks too ("**@bea**"), but not in a
// mail or web address. The web's MENTION (ui/mentions.tsx) is the same.
var reMention = regexp.MustCompile(`(?:^|[^A-Za-z0-9./@-])@([A-Za-z0-9][A-Za-z0-9._-]{0,63})`)

// mentionNames are the user names a body mentions, lowercased, once each.
// A name before an underscore mark ("_@bea_") is given both ways: only a
// real member's counts.
func mentionNames(body string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range reMention.FindAllStringSubmatch(body, -1) {
		name := strings.ToLower(strings.TrimRight(m[1], "."))
		for _, n := range []string{name, strings.TrimRight(name, "_")} {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// mentioned are the board's members a body mentions.
func (s *Service) mentioned(ctx context.Context, boardID int64, body string) ([]store.DeckUsersByNameRow, error) {
	names := mentionNames(body)
	if len(names) == 0 {
		return nil, nil
	}
	rows, err := s.q.DeckUsersByName(ctx, names)
	if err != nil {
		return nil, err
	}
	members, err := s.q.DeckBoardMembers(ctx, boardID)
	if err != nil {
		return nil, err
	}
	can := map[int64]bool{}
	for _, id := range members {
		can[id] = true
	}
	var out []store.DeckUsersByNameRow
	for _, r := range rows {
		if can[r.ID] {
			out = append(out, r)
		}
	}
	return out, nil
}

// Comments lists a card's comments, oldest first.
func (s *Service) Comments(ctx context.Context, g Grant, cardID int64) ([]Comment, error) {
	rows, err := s.q.DeckComments(ctx, cardID)
	if err != nil {
		return nil, err
	}
	out := make([]Comment, 0, len(rows))
	for _, r := range rows {
		c := Comment{ID: r.ID, CardID: r.CardID, Body: r.Body, CreatedAt: r.CreatedAt, EditedAt: r.EditedAt, Mentions: []Mention{}}
		if r.AuthorID != nil {
			c.Author = Person{ID: *r.AuthorID, Name: r.AuthorName}
		}
		ms, err := s.mentioned(ctx, g.Board, r.Body)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			c.Mentions = append(c.Mentions, Mention{Username: m.Username, Name: m.Name})
		}
		out = append(out, c)
	}
	return out, nil
}

func commentBody(b string) (string, error) {
	b = strings.TrimSpace(b)
	if b == "" {
		return "", errEmptyComment
	}
	if utf8.RuneCountInString(b) > 10000 {
		return "", fault.Invalid("too_long", "At most 10,000 characters")
	}
	return b, nil
}

// AddComment comments on a card; the people it mentions are told. The
// text is kept as written, Markdown and all; the card's history quotes it
// in plain words.
func (s *Service) AddComment(ctx context.Context, a Actor, g Grant, cardID int64, body string) (Comment, error) {
	b, err := commentBody(body)
	if err != nil {
		return Comment{}, err
	}
	var id int64
	var card Card
	err = s.tx(ctx, func(q *store.Queries) error {
		if card, err = s.cardByID(ctx, q, cardID); err != nil {
			return err
		}
		if id, err = q.CreateDeckComment(ctx, store.CreateDeckCommentParams{CardID: cardID, AuthorID: &a.ID, Body: b, CreatedAt: s.now()}); err != nil {
			return err
		}
		if err := q.BumpDeckCard(ctx, cardID); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, cardID, a, "comment_added", map[string]any{"comment": clip(plaintext.Line(b), 200)})
	})
	if err != nil {
		return Comment{}, err
	}
	if fresh, err := s.cardByID(ctx, s.q, cardID); err == nil {
		s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{fresh}, Detail: cardID})
	}
	prefs := s.boardPrefs(ctx, g.Board)
	told := map[int64]bool{a.ID: true}
	if ms, err := s.mentioned(ctx, g.Board, b); err == nil {
		for _, m := range ms {
			if !told[m.ID] {
				told[m.ID] = true
				s.tell(ctx, prefs, m.ID, fmt.Sprintf("%s mentioned you on the card \"%s\"", a.Name, card.Title), cardLink(g.Board, cardID))
			}
		}
	}
	for _, uid := range s.watchers(ctx, g.Board, prefs, told) {
		s.notify(ctx, uid, fmt.Sprintf("%s commented on the card \"%s\"", a.Name, card.Title), cardLink(g.Board, cardID))
	}
	list, err := s.Comments(ctx, g, cardID)
	if err != nil {
		return Comment{}, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return Comment{}, ErrNotFound
}

// EditComment changes a comment's text (its author only).
func (s *Service) EditComment(ctx context.Context, a Actor, g Grant, id int64, body string) error {
	b, err := commentBody(body)
	if err != nil {
		return err
	}
	c, err := s.q.DeckComment(ctx, id)
	if err != nil {
		return err
	}
	if c.AuthorID == nil || *c.AuthorID != a.ID {
		return ErrNotAuthor
	}
	if err := s.q.EditDeckComment(ctx, store.EditDeckCommentParams{ID: id, Body: b}); err != nil {
		return err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Detail: c.CardID})
	return nil
}

// DeleteComment removes a comment (its author only).
func (s *Service) DeleteComment(ctx context.Context, a Actor, g Grant, id int64) error {
	c, err := s.q.DeckComment(ctx, id)
	if err != nil {
		return err
	}
	if c.AuthorID == nil || *c.AuthorID != a.ID {
		return ErrNotAuthor
	}
	if err := s.q.DeleteDeckComment(ctx, id); err != nil {
		return err
	}
	if fresh, err := s.cardByID(ctx, s.q, c.CardID); err == nil {
		s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{fresh}, Detail: c.CardID})
	}
	return nil
}

// clip shortens text for a history entry.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
