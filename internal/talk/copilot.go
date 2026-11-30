package talk

import (
	"context"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// The Copilot in a room (decisions.md, "The Copilot in a Talk room"). A
// room's switch, off by default, shown to every member while on. The
// server keeps only the switch: it never has the room key. While the
// switch is on, a member's device that is asked "@Copilot ..." opens the
// question and the room's recent messages itself and hands them to the
// Copilot through internal/httpapi (talk_copilot.go), which asks
// CopilotOn first; in a room with the switch off that request is refused
// before anything of it is read.

// SetCopilot lets the Copilot into a room or sends it out: in a direct
// chat either person, in a group its owner. Recorded in the audit log and
// told to every member (each list shows the room's mark).
func (s *Service) SetCopilot(ctx context.Context, p Person, role string, room int64, on bool) error {
	var members []int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return orNoRoomIfMissing(err)
		}
		if r.Kind == "group" && role != "owner" {
			return ErrNotAllowed
		}
		if r.Copilot == on {
			return nil
		}
		if err := q.TalkSetCopilot(ctx, store.TalkSetCopilotParams{ID: room, Copilot: on}); err != nil {
			return err
		}
		action := audit.TalkCopilotOff
		if on {
			action = audit.TalkCopilotOn
		}
		if err := audit.Record(ctx, q, audit.Actor{ID: p.ID, Name: p.Username}, action, audit.TalkRoomTarget(room), nil); err != nil {
			return err
		}
		members, err = q.TalkMemberIDs(ctx, room)
		return err
	})
	if err != nil {
		return err
	}
	s.publish(ctx, members, event{T: "room", Room: room})
	return nil
}

// CopilotOn refuses (ErrCopilotOff) unless the Copilot is in the room:
// the check in front of every request that hands it a room's messages.
// One statement; membership was checked by the access step.
func (s *Service) CopilotOn(ctx context.Context, room int64) error {
	on, err := store.New(s.d.Pool).TalkRoomCopilot(ctx, room)
	if err != nil {
		return orNoRoomIfMissing(err)
	}
	if !on {
		return ErrCopilotOff
	}
	return nil
}
