package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/index"
	"hearth/internal/talk"
)

// Talk's threads and messages sent later (internal/talk threads.go,
// scheduled.go). Every route naming a room is TalkRoom: the access step
// has checked the person is in it. A message to send later is the
// person's own: the service's statements name its sender.

type talkThreadInput struct {
	Room  int64 `path:"room"`
	Root  int64 `path:"root" minimum:"1"`
	After int64 `query:"after" minimum:"0" doc:"Messages after this sequence number; 0 from the root"`
	Limit int   `query:"limit" minimum:"1" maximum:"500" default:"200"`
}

type talkThreadOutput struct{ Body talk.ThreadPage }

type talkThreadPath struct {
	Room int64 `path:"room"`
	Root int64 `path:"root" minimum:"1"`
}

type talkMyThreadsInput struct {
	Talk string `header:"X-Hearth-Talk" doc:"As for the room list"`
}

type talkMyThreadsOutput struct {
	Body struct {
		Threads []talk.MyThread `json:"threads"`
		Signers []talk.Signer   `json:"signers"`
	}
}

type talkScheduleInput struct {
	Room int64 `path:"room"`
	Body struct {
		Body       []byte              `json:"body" maxLength:"88000" doc:"The sealed message (HRTM), written now"`
		At         time.Time           `json:"at" doc:"When to send it"`
		Generation *talk.NewGeneration `json:"generation,omitempty" doc:"The room's next key generation, made with it"`
	}
}

type talkScheduledOutput struct{ Body talk.Scheduled }

type talkScheduledListOutput struct {
	Body struct {
		Scheduled []talk.Scheduled `json:"scheduled"`
		Signers   []talk.Signer    `json:"signers"`
	}
}

type talkScheduledPath struct {
	Room int64 `path:"room"`
	ID   int64 `path:"id"`
}

type talkScheduleEditInput struct {
	Room int64 `path:"room"`
	ID   int64 `path:"id"`
	Body struct {
		Body       []byte              `json:"body,omitempty" maxLength:"88000" doc:"The message sealed again (a new text, or the room's new keys)"`
		At         *time.Time          `json:"at,omitempty" doc:"A new time"`
		Generation *talk.NewGeneration `json:"generation,omitempty"`
	}
}

type talkMediaInput struct {
	Room   int64  `path:"room"`
	Kind   string `query:"kind" enum:"media,file,voice"`
	Before int64  `query:"before" minimum:"0" doc:"Messages before this sequence number; 0 for the newest"`
	Limit  int    `query:"limit" minimum:"1" maximum:"200" default:"60"`
}

type talkSectionsInput struct {
	File int64 `query:"file" minimum:"1"`
}

type talkSectionsOutput struct {
	Body struct {
		State    string          `json:"state" enum:"ready,waiting,skipped,failed,none"`
		Sections []index.Section `json:"sections"`
	}
}

type talkFavouriteInput struct {
	Room int64 `path:"room"`
	Body struct {
		On bool `json:"on"`
	}
}

type talkPinsOutput struct {
	Body talk.Pins
}

type talkPinInput struct {
	Room int64 `path:"room"`
	Seq  int64 `path:"seq" minimum:"1"`
}

// talkDeleteInput: For has no default, so no request deletes a group for
// everyone, or a history, by leaving a word out.
type talkDeleteInput struct {
	Room int64  `path:"room"`
	For  string `query:"for" required:"true" enum:"me,everyone" doc:"me: gone from the person's own list and devices, kept for the others; everyone: the group goes, with all it holds"`
}

type talkRemoveInput struct {
	Room int64 `path:"room"`
	Body struct {
		Seqs []int64 `json:"seqs" minItems:"1" maxItems:"500" doc:"The messages' sequence numbers; one removed before, or that there is no more, is passed over"`
	}
}

type talkRemoveOutput struct {
	Body struct {
		Removed int64 `json:"removed" doc:"How many of the chat's messages the person has removed in all"`
	}
}

type talkRemovedInput struct {
	Room int64   `path:"room"`
	Of   []int64 `query:"of" maxItems:"500" doc:"Only these messages: which of them are gone (expired, deleted or removed)"`
}

type talkRemovedOutput struct {
	Body struct {
		Seqs []int64 `json:"seqs"`
	}
}

func (s *Server) registerTalkThreads(need func() error) {
	tags := []string{"Talk"}

	// Pinned messages: any member pins a written message; everyone in the
	// chat sees it in the pinned bar (internal/talk pins.go).
	register(s, huma.Operation{OperationID: "talk-pins", Method: http.MethodGet, Path: "/talk/rooms/{room}/pins", Tags: tags,
		Summary: "A chat's pinned messages, the newest pin first, with their senders' keys"}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*talkPinsOutput, error) {
			p, err := s.talk.Pins(ctx, principal(ctx).User.ID, in.Room)
			return &talkPinsOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "talk-pin", Method: http.MethodPut, Path: "/talk/rooms/{room}/pins/{seq}", Tags: tags,
		Summary: "Pin a message of the chat for everyone in it"}, TalkRoom,
		func(ctx context.Context, in *talkPinInput) (*empty, error) {
			return nil, s.talk.SetPin(ctx, talkPerson(principal(ctx)), in.Room, in.Seq, true)
		})
	register(s, huma.Operation{OperationID: "talk-unpin", Method: http.MethodDelete, Path: "/talk/rooms/{room}/pins/{seq}", Tags: tags,
		Summary: "Take a message's pin away"}, TalkRoom,
		func(ctx context.Context, in *talkPinInput) (*empty, error) {
			return nil, s.talk.SetPin(ctx, talkPerson(principal(ctx)), in.Room, in.Seq, false)
		})

	register(s, huma.Operation{OperationID: "talk-mute", Method: http.MethodPut, Path: "/talk/rooms/{room}/mute", Tags: tags,
		Summary: "Mute a chat for the person on all their devices (no notifications from it), or unmute it"}, TalkRoom,
		func(ctx context.Context, in *talkFavouriteInput) (*empty, error) {
			return nil, s.talk.SetMuted(ctx, talkPerson(principal(ctx)), in.Room, in.Body.On)
		})

	register(s, huma.Operation{OperationID: "talk-hide", Method: http.MethodPut, Path: "/talk/rooms/{room}/hide", Tags: tags,
		Summary: "Take a direct chat or Note to self out of the person's list until a new message comes in it", DefaultStatus: 204}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*empty, error) {
			return nil, s.talk.Hide(ctx, talkPerson(principal(ctx)), in.Room)
		})

	register(s, huma.Operation{OperationID: "talk-unread", Method: http.MethodPut, Path: "/talk/rooms/{room}/unread", Tags: tags,
		Summary: "Mark a chat unread for the person on all their devices, until they read it again", DefaultStatus: 204}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*empty, error) {
			return nil, s.talk.MarkUnread(ctx, talkPerson(principal(ctx)), in.Room)
		})

	// Deleting a chat (internal/talk deletechat.go).
	register(s, huma.Operation{OperationID: "talk-delete-chat", Method: http.MethodDelete, Path: "/talk/rooms/{room}", Tags: tags,
		Summary: "Delete a chat with its history for oneself, or (a group's owner) for everyone in it", DefaultStatus: 204}, TalkRoom,
		func(ctx context.Context, in *talkDeleteInput) (*empty, error) {
			if in.For == "everyone" {
				return nil, s.talk.DeleteRoom(ctx, talkRole(ctx), in.Room)
			}
			return nil, s.talk.ClearRoom(ctx, talkPerson(principal(ctx)), in.Room)
		})

	// Delete for me (internal/talk remove.go).
	register(s, huma.Operation{OperationID: "talk-remove-messages", Method: http.MethodPost, Path: "/talk/rooms/{room}/removed", Tags: tags,
		Summary: "Remove messages of the chat, anyone's, for the person alone, on all their devices"}, TalkRoom,
		func(ctx context.Context, in *talkRemoveInput) (*talkRemoveOutput, error) {
			out := &talkRemoveOutput{}
			var err error
			out.Body.Removed, err = s.talk.Remove(ctx, talkPerson(principal(ctx)), in.Room, in.Body.Seqs)
			return out, err
		})
	register(s, huma.Operation{OperationID: "talk-removed-messages", Method: http.MethodGet, Path: "/talk/rooms/{room}/removed", Tags: tags,
		Summary: "The sequence numbers of the chat's messages the person removed for themselves, for a device catching up; with of, which of those are gone (expired, deleted or removed), for the quotes of replies"}, TalkRoom,
		func(ctx context.Context, in *talkRemovedInput) (*talkRemovedOutput, error) {
			out := &talkRemovedOutput{}
			var err error
			out.Body.Seqs, err = s.talk.Removed(ctx, principal(ctx).User.ID, in.Room, in.Of)
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-favourite", Method: http.MethodPut, Path: "/talk/rooms/{room}/favourite", Tags: tags,
		Summary: "Put a chat among the person's favourites (listed first) or take it out"}, TalkRoom,
		func(ctx context.Context, in *talkFavouriteInput) (*empty, error) {
			return nil, s.talk.SetFavourite(ctx, talkPerson(principal(ctx)), in.Room, in.Body.On)
		})

	// The smart picker's "Link to office document section": a document's
	// headings from the content index, as the person (the index's source
	// checks they may read it).
	register(s, huma.Operation{OperationID: "talk-sections", Method: http.MethodGet, Path: "/talk/sections", Tags: tags,
		Summary: "A document's headings, for a link to one of them"}, Browser,
		func(ctx context.Context, in *talkSectionsInput) (*talkSectionsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			out := &talkSectionsOutput{}
			if s.content == nil {
				out.Body.State, out.Body.Sections = "none", []index.Section{}
				return out, nil
			}
			in2, secs, err := s.content.Sections(ctx, viewer(principal(ctx)), "file", strconv.FormatInt(in.File, 10), 300)
			out.Body.State, out.Body.Sections = in2.State, secs
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-media-page", Method: http.MethodGet, Path: "/talk/rooms/{room}/media", Tags: tags,
		Summary: "The sealed messages of one of the chat details' sections (media, files, voice messages), newest first"}, TalkRoom,
		func(ctx context.Context, in *talkMediaInput) (*talkPageOutput, error) {
			before := in.Before
			if before == 0 {
				before = 1 << 62
			}
			p, err := s.talk.MediaPage(ctx, principal(ctx).User.ID, in.Room, in.Kind, before, in.Limit)
			return &talkPageOutput{Body: p}, err
		})

	register(s, huma.Operation{OperationID: "talk-thread", Method: http.MethodGet, Path: "/talk/rooms/{room}/threads/{root}", Tags: tags,
		Summary: "A thread: its root, the replies and the reactions on them, oldest first, with their senders' keys"}, TalkRoom,
		func(ctx context.Context, in *talkThreadInput) (*talkThreadOutput, error) {
			p, err := s.talk.Thread(ctx, principal(ctx).User.ID, in.Room, in.Root, in.After, in.Limit)
			return &talkThreadOutput{Body: p}, err
		})

	register(s, huma.Operation{OperationID: "talk-thread-read", Method: http.MethodPut, Path: "/talk/rooms/{room}/threads/{root}/read", Tags: tags,
		Summary: "Mark a thread the person is in as read"}, TalkRoom,
		func(ctx context.Context, in *talkThreadPath) (*empty, error) {
			return nil, s.talk.ThreadRead(ctx, principal(ctx).User.ID, in.Room, in.Root)
		})

	register(s, huma.Operation{OperationID: "talk-my-threads", Method: http.MethodGet, Path: "/talk/threads", Tags: tags,
		Summary: "The threads the person is in, the most recent reply first, with unread counts"}, Browser,
		func(ctx context.Context, in *talkMyThreadsInput) (*talkMyThreadsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			out := &talkMyThreadsOutput{}
			p := talkPerson(principal(ctx))
			p.NoBetween = leavesBetween(principal(ctx), in.Talk)
			var err error
			out.Body.Threads, out.Body.Signers, err = s.talk.MyThreads(ctx, p)
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-schedule", Method: http.MethodPost, Path: "/talk/rooms/{room}/scheduled", Tags: tags,
		Summary: "Keep a sealed message to send later", MaxBodyBytes: generationBody}, TalkRoom,
		func(ctx context.Context, in *talkScheduleInput) (*talkScheduledOutput, error) {
			sc, err := s.talk.Schedule(ctx, talkPerson(principal(ctx)), in.Room, in.Body.Body, in.Body.At, in.Body.Generation)
			return &talkScheduledOutput{Body: sc}, err
		})

	register(s, huma.Operation{OperationID: "talk-scheduled", Method: http.MethodGet, Path: "/talk/rooms/{room}/scheduled", Tags: tags,
		Summary: "The person's messages to send later in a room, soonest first"}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*talkScheduledListOutput, error) {
			out := &talkScheduledListOutput{}
			var err error
			out.Body.Scheduled, out.Body.Signers, err = s.talk.ScheduledOf(ctx, principal(ctx).User.ID, in.Room)
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-schedule-edit", Method: http.MethodPut, Path: "/talk/rooms/{room}/scheduled/{id}", Tags: tags,
		Summary: "Change one of the person's messages to send later: its text (sealed again) or its time", MaxBodyBytes: generationBody}, TalkRoom,
		func(ctx context.Context, in *talkScheduleEditInput) (*talkScheduledOutput, error) {
			sc, err := s.talk.ScheduleEdit(ctx, talkPerson(principal(ctx)), in.Room, in.ID, in.Body.Body, in.Body.At, in.Body.Generation)
			return &talkScheduledOutput{Body: sc}, err
		})

	register(s, huma.Operation{OperationID: "talk-schedule-now", Method: http.MethodPost, Path: "/talk/rooms/{room}/scheduled/{id}/send", Tags: tags,
		Summary: "Send one of the person's messages to send later now"}, TalkRoom,
		func(ctx context.Context, in *talkScheduledPath) (*talkSentOutput, error) {
			sent, err := s.talk.ScheduleNow(ctx, talkPerson(principal(ctx)), in.Room, in.ID)
			return &talkSentOutput{Body: sent}, err
		})

	register(s, huma.Operation{OperationID: "talk-schedule-delete", Method: http.MethodDelete, Path: "/talk/rooms/{room}/scheduled/{id}", Tags: tags,
		Summary: "Delete one of the person's messages to send later"}, TalkRoom,
		func(ctx context.Context, in *talkScheduledPath) (*empty, error) {
			return nil, s.talk.ScheduleDelete(ctx, talkPerson(principal(ctx)), in.Room, in.ID)
		})
}
