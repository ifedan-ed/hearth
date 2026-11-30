package talk

import (
	"context"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// A file's own chat (decisions.md, "A file's chat"): one room of kind
// "file" per file, named after it, sealed like any room and listed in
// Talk. Whoever can read the file (the caller checks, through Files, as
// the person) joins it by opening it: the first makes it and its first
// message the keys; a later one joins as a member whose keys a member's
// device gives them (the pending member's way, rooms.go), so they read
// the chat's history as in any group. Membership follows the file's
// access: whoever loses sight of the file is taken out again
// (internal/talk/fileaccess, DropFromFileRoom).

// FileRoom gives the room of a file, making it or joining the person to
// it. name is the file's name as the person sees it now (the room takes
// it, so a renamed file's chat follows).
func (s *Service) FileRoom(ctx context.Context, p Person, file int64, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if len([]rune(name)) > 200 {
		name = string([]rune(name)[:200])
	}
	var id int64
	var tell []int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkFileRoom(ctx, &file)
		if db.NotFound(err) {
			made, err := q.TalkCreateFileRoom(ctx, store.TalkCreateFileRoomParams{Name: name, FileID: &file, CreatedBy: &p.ID})
			if err == nil {
				id = made
				return q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: id, UserID: p.ID, Role: "owner"})
			}
			if !db.NotFound(err) {
				return err
			}
			// Another person made it at the same moment: theirs is the room.
			if r, err = q.TalkFileRoom(ctx, &file); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		id = r.ID
		if name != "" && name != r.Name {
			if err := q.TalkRenameRoom(ctx, store.TalkRenameRoomParams{ID: id, Name: name}); err != nil {
				return err
			}
		}
		if _, err := q.TalkMemberRole(ctx, store.TalkMemberRoleParams{RoomID: id, UserID: p.ID}); err == nil {
			return nil
		} else if !db.NotFound(err) {
			return err
		}
		if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: id, UserID: p.ID, Role: "member"}); err != nil {
			return err
		}
		if err := q.TalkCountMembers(ctx, id); err != nil {
			return err
		}
		// Keys: a member's device wraps every generation for them when they
		// have a Talk identity (the room list's requests); one made later
		// asks then (TalkRequestKeys). Someone back after losing access to
		// the file (fileaccess) still holds the generations from before and
		// asks only when one was made since; the answer then gives them
		// every generation, as any joiner gets.
		if r.Gen > 0 {
			has, err := q.TalkHasRoomKey(ctx, store.TalkHasRoomKeyParams{RoomID: id, Gen: r.Gen, UserID: p.ID})
			if err != nil {
				return err
			}
			if _, err := q.TalkSenderKey(ctx, p.ID); err == nil && !has {
				if err := q.TalkRequestKey(ctx, store.TalkRequestKeyParams{RoomID: id, UserID: p.ID}); err != nil {
					return err
				}
			} else if err != nil && !db.NotFound(err) {
				return err
			}
		}
		tell, err = q.TalkMemberIDs(ctx, id)
		return err
	})
	if err != nil {
		return 0, err
	}
	s.publish(ctx, tell, event{T: "room", Room: id})
	return id, nil
}
