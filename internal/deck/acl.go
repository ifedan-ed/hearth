package deck

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/notifications"
)

// acl is a board's sharing entries.
func (s *Service) acl(ctx context.Context, boardID int64) ([]ACL, error) {
	rows, err := s.q.DeckACL(ctx, boardID)
	if err != nil {
		return nil, err
	}
	out := make([]ACL, 0, len(rows))
	for _, r := range rows {
		if r.Name == "" {
			continue // a group or team since deleted
		}
		out = append(out, ACL{ID: r.ID, Subject: Subject{Kind: r.Kind, ID: r.SubjectID, Name: r.Name}, Edit: r.CanEdit, Share: r.CanShare, Manage: r.CanManage})
	}
	return out, nil
}

// people is everyone who can read a board, by name.
func (s *Service) people(ctx context.Context, boardID int64) ([]Person, error) {
	rows, err := s.q.DeckBoardPeople(ctx, boardID)
	if err != nil {
		return nil, err
	}
	out := make([]Person, 0, len(rows))
	for _, r := range rows {
		out = append(out, Person{ID: r.ID, Name: r.Name, Username: r.Username})
	}
	return out, nil
}

// subjectName checks a person, group or team exists, and names it.
func (s *Service) subjectName(ctx context.Context, q *store.Queries, sub Subject) (string, error) {
	switch sub.Kind {
	case "user", "group", "team":
	default:
		return "", ErrNoSubject
	}
	name, err := q.DeckSubjectName(ctx, store.DeckSubjectNameParams{Kind: sub.Kind, ID: sub.ID})
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", ErrNoSubject
	}
	return name, nil
}

// ShareEdit is one sharing entry as it is set.
type ShareEdit struct {
	Subject Subject `json:"subject"`
	Edit    bool    `json:"edit"`
	Share   bool    `json:"share"`
	Manage  bool    `json:"manage"`
}

// Share shares a board with a person, group or team (or changes the
// rights of an entry already there). Someone with the share right but not
// manage may only give what they have themselves, and only to someone who
// has no entry yet.
func (s *Service) Share(ctx context.Context, a Actor, g Grant, e ShareEdit) (ACL, error) {
	if e.Subject.Kind == "user" {
		b, err := s.q.DeckBoard(ctx, g.Board)
		if err != nil {
			return ACL{}, err
		}
		if b.OwnerID == e.Subject.ID {
			return ACL{}, ErrOwnerShare
		}
	}
	if !g.Perm.Manage {
		e.Edit, e.Share, e.Manage = e.Edit && g.Perm.Edit, e.Share && g.Perm.Share, false
	}
	before, err := s.members(ctx, s.q, g.Board)
	if err != nil {
		return ACL{}, err
	}
	var out ACL
	err = s.tx(ctx, func(q *store.Queries) error {
		name, err := s.subjectName(ctx, q, e.Subject)
		if err != nil {
			return err
		}
		have, err := q.DeckACL(ctx, g.Board)
		if err != nil {
			return err
		}
		switch there := slices.ContainsFunc(have, func(r store.DeckACLRow) bool { return r.Kind == e.Subject.Kind && r.SubjectID == e.Subject.ID }); {
		case there && !g.Perm.Manage:
			return fault403("Only the board's managers change what someone may do on it")
		case !there && e.Subject.Kind == "team":
			// Only a team one belongs to, as in Files.
			member, err := q.IsTeamMember(ctx, store.IsTeamMemberParams{TeamID: e.Subject.ID, UserID: a.ID})
			if err != nil {
				return err
			}
			if !member {
				return ErrNoSubject
			}
		}
		id, err := q.AddDeckACL(ctx, store.AddDeckACLParams{BoardID: g.Board, Kind: e.Subject.Kind, SubjectID: e.Subject.ID,
			CanEdit: e.Edit, CanShare: e.Share, CanManage: e.Manage})
		if err != nil {
			return err
		}
		e.Subject.Name = name
		out = ACL{ID: id, Subject: e.Subject, Edit: e.Edit, Share: e.Share, Manage: e.Manage}
		return s.record(ctx, q, g.Board, 0, a, "board_shared", map[string]any{"with": name, "kind": e.Subject.Kind})
	})
	if err != nil {
		return ACL{}, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Summary: true, ACL: true})
	s.tellNewMembers(ctx, a, g.Board, before)
	return out, nil
}

// tellNewMembers notifies the people who can read the board now and
// could not before (Deck: "Ada has shared the board Garden with you").
func (s *Service) tellNewMembers(ctx context.Context, a Actor, boardID int64, before []int64) {
	if s.notes == nil {
		return
	}
	after, err := s.members(ctx, s.q, boardID)
	if err != nil {
		return
	}
	had := map[int64]bool{}
	for _, id := range before {
		had[id] = true
	}
	b, err := s.q.DeckBoard(ctx, boardID)
	if err != nil {
		return
	}
	for _, id := range after {
		if had[id] || id == a.ID {
			continue
		}
		s.notify(ctx, id, fmt.Sprintf("%s shared the board \"%s\" with you", a.Name, b.Title), fmt.Sprintf("/deck/board/%d", boardID))
	}
}

// notify stores and announces one notification; a failure is logged, as
// the change it tells of has happened either way.
func (s *Service) notify(ctx context.Context, userID int64, subject, link string) {
	if s.notes == nil {
		return
	}
	send, err := s.notes.Notify(ctx, nil, userID, notifications.KindDeck, subject, link)
	if err != nil {
		s.log.WarnContext(ctx, "deck: notification not stored", "err", err)
		return
	}
	send()
}

// UpdateShare changes an entry's rights (managers only: the route's
// access says so).
func (s *Service) UpdateShare(ctx context.Context, a Actor, g Grant, id int64, e ShareEdit) error {
	n, err := s.q.UpdateDeckACL(ctx, store.UpdateDeckACLParams{ID: id, BoardID: g.Board, CanEdit: e.Edit, CanShare: e.Share, CanManage: e.Manage})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Summary: true, ACL: true})
	return nil
}

// Unshare removes an entry. Those who can no longer read the board hear
// that it is gone for them.
func (s *Service) Unshare(ctx context.Context, a Actor, g Grant, id int64) error {
	before, err := s.members(ctx, s.q, g.Board)
	if err != nil {
		return err
	}
	err = s.tx(ctx, func(q *store.Queries) error {
		r, err := q.DeleteDeckACL(ctx, store.DeleteDeckACLParams{ID: id, BoardID: g.Board})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		name, _ := q.DeckSubjectName(ctx, store.DeckSubjectNameParams{Kind: r.Kind, ID: r.SubjectID})
		return s.record(ctx, q, g.Board, 0, a, "board_unshared", map[string]any{"with": name, "kind": r.Kind})
	})
	if err != nil {
		return err
	}
	s.afterAccessLoss(ctx, a, g.Board, before)
	return nil
}

// Leave removes a person's own entry from a board shared with them.
// Access through a group or team stays (that is the group's business).
func (s *Service) Leave(ctx context.Context, a Actor, g Grant) error {
	if g.Perm.Owner {
		return fault403("The owner cannot leave their own board; delete it instead")
	}
	before, err := s.members(ctx, s.q, g.Board)
	if err != nil {
		return err
	}
	n, err := s.q.DeleteDeckUserACL(ctx, store.DeleteDeckUserACLParams{BoardID: g.Board, SubjectID: a.ID})
	if err != nil {
		return err
	}
	if n == 0 {
		return fault403("You have this board through a group or team")
	}
	s.afterAccessLoss(ctx, a, g.Board, before)
	return nil
}

// afterAccessLoss tells the members what changed, and those who lost the
// board that it is gone for them.
func (s *Service) afterAccessLoss(ctx context.Context, a Actor, boardID int64, before []int64) {
	s.publish(ctx, Change{Board: boardID, By: a.ID, Summary: true, ACL: true})
	after, err := s.members(ctx, s.q, boardID)
	if err != nil || s.hub == nil {
		return
	}
	still := map[int64]bool{}
	for _, id := range after {
		still[id] = true
	}
	var lost []int64
	for _, id := range before {
		if !still[id] {
			lost = append(lost, id)
		}
	}
	if len(lost) > 0 {
		_ = s.hub.Publish(context.WithoutCancel(ctx), lost, nil, Event, Change{Board: boardID, By: a.ID, Summary: true, Gone: true})
	}
}
