package deck

import (
	"context"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// What each person is told about one board, as Trello's "watch" and
// Planner's notification settings let them choose: everything that
// happens on it, only what is theirs (mentions, assignments and their
// cards' due dates: the default), or nothing. A board with no row of
// theirs is "mine".
const (
	NotifyAll  = "all"
	NotifyMine = "mine"
	NotifyNone = "none"
)

var errBadNotify = fault.Invalid("bad_notify", "Choose all, mine or none")

// NotifySetting is a's setting for the board.
func (s *Service) NotifySetting(ctx context.Context, a Actor, g Grant) (string, error) {
	return s.q.DeckBoardNotify(ctx, store.DeckBoardNotifyParams{BoardID: g.Board, UserID: a.ID})
}

// SetNotify changes a's setting for the board (anyone who reads it may).
func (s *Service) SetNotify(ctx context.Context, a Actor, g Grant, v string) error {
	switch v {
	case NotifyMine:
		return s.q.ClearDeckBoardNotify(ctx, store.ClearDeckBoardNotifyParams{BoardID: g.Board, UserID: a.ID})
	case NotifyAll, NotifyNone:
		return s.q.SetDeckBoardNotify(ctx, store.SetDeckBoardNotifyParams{BoardID: g.Board, UserID: a.ID, Notify: v})
	}
	return errBadNotify
}

// boardPrefs are the settings of a board's people who chose one (the
// rest are "mine"). A failure to read them counts as nobody having
// chosen: a notification is then sent as it was before settings.
func (s *Service) boardPrefs(ctx context.Context, boardID int64) map[int64]string {
	rows, err := s.q.DeckBoardNotifyAll(ctx, boardID)
	if err != nil {
		s.log.WarnContext(ctx, "deck: notification settings not read", "board", boardID, "err", err)
		return nil
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		out[r.UserID] = r.Notify
	}
	return out
}

// tell sends one person a notification from a board unless they turned
// the board's off.
func (s *Service) tell(ctx context.Context, prefs map[int64]string, uid int64, subject, link string) {
	if prefs[uid] == NotifyNone {
		return
	}
	s.notify(ctx, uid, subject, link)
}

// watchers are the people following everything on a board ("all") who
// can still read it, but the one acting and those already told.
func (s *Service) watchers(ctx context.Context, boardID int64, prefs map[int64]string, skip map[int64]bool) []int64 {
	var want []int64
	for uid, v := range prefs {
		if v == NotifyAll && !skip[uid] {
			want = append(want, uid)
		}
	}
	if len(want) == 0 {
		return nil
	}
	members, err := s.q.DeckBoardMembers(ctx, boardID)
	if err != nil {
		return nil
	}
	can := make(map[int64]bool, len(members))
	for _, id := range members {
		can[id] = true
	}
	out := want[:0]
	for _, uid := range want {
		if can[uid] {
			out = append(out, uid)
		}
	}
	return out
}

// tellWatchers tells a board's watchers of something that happened on it.
func (s *Service) tellWatchers(ctx context.Context, boardID int64, actor int64, skip map[int64]bool, subject, link string) {
	prefs := s.boardPrefs(ctx, boardID)
	if skip == nil {
		skip = map[int64]bool{}
	}
	skip[actor] = true
	for _, uid := range s.watchers(ctx, boardID, prefs, skip) {
		s.notify(ctx, uid, subject, link)
	}
}
