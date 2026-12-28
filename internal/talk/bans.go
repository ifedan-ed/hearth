package talk

import (
	"context"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Banning (docs/decisions.md, "Talk: banning"): a group's owner takes
// somebody out and keeps them out. Until unbanned they do not come back by
// the group's link, by Browse, by a member adding them, or as a guest in a
// browser signed in to their account. A visitor with no account is only a
// token in their browser, which removing them ends (guests.go RemoveGuest);
// a meeting's are refused by its lobby (lobby.go).

var (
	ErrBanned       = fault.New(403, "talk_banned", "You were removed from this conversation and cannot join it again")
	ErrBannedPerson = fault.New(409, "talk_banned_person", "Somebody you chose is banned from this conversation. Its owner can unban them.")
)

// BannedPerson is somebody banned from a group, as its details list them.
type BannedPerson struct {
	User        int64  `json:"user"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

// BannedPage is one page of a group's banned people, and how many there are.
type BannedPage struct {
	People []BannedPerson `json:"people"`
	Total  int64          `json:"total"`
}

// bannedPage is how many banned people a page has.
const bannedPage = 50

// Ban takes a member out of a group and keeps them out: by its owner, of
// anyone but themselves.
func (s *Service) Ban(ctx context.Context, p Person, role string, room, uid int64) error {
	if role != "owner" || uid == p.ID {
		return ErrNotAllowed
	}
	return s.takeOut(ctx, p, room, uid, true)
}

// Unban lets somebody join the group, or be added to it, again.
func (s *Service) Unban(ctx context.Context, role string, room, uid int64) error {
	if role != "owner" {
		return ErrNotAllowed
	}
	_, err := store.New(s.d.Pool).TalkUnban(ctx, store.TalkUnbanParams{RoomID: room, UserID: uid})
	return err
}

// Bans is a page (from 1) of a group's banned people, for its owner.
func (s *Service) Bans(ctx context.Context, role string, room int64, page int) (BannedPage, error) {
	if role != "owner" {
		return BannedPage{}, ErrNotAllowed
	}
	rows, err := store.New(s.d.Pool).TalkBans(ctx, store.TalkBansParams{RoomID: room, Off: int32((page - 1) * bannedPage), Lim: bannedPage})
	out := BannedPage{People: make([]BannedPerson, len(rows))}
	for i, r := range rows {
		if r.DisplayName == "" {
			r.DisplayName = addressIn(r.Username)
		}
		out.People[i], out.Total = BannedPerson{User: r.UserID, Username: r.Username, DisplayName: r.DisplayName}, r.Total
	}
	return out, err
}

// noneBanned refuses when any of these people is banned from the room;
// asked under the room's lock, which Ban takes too.
func noneBanned(ctx context.Context, q *store.Queries, room int64, users []int64, refusal error) error {
	banned, err := q.TalkBanned(ctx, store.TalkBannedParams{RoomID: room, Users: users})
	if err == nil && banned {
		return refusal
	}
	return err
}
