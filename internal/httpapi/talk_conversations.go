package httpapi

import (
	"bytes"
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/talk"
)

// Talk's conversations (internal/talk
// conversations.go; docs/plans/talk.md, section 4a): Note to self, open
// conversations and links, who can find a group, its picture, and a
// joinable room's sealed copy. Joining is for members (never guests): the
// person is not in the room yet, so these routes are not TalkRoom and the
// service decides who may (open to them, or the link's token).

// maxPictureUpload bounds a picture sent to be made a conversation's
// (the engine makes it small).
const maxPictureUpload = 10 << 20

type talkSelfOutput struct {
	Body struct {
		ID int64 `json:"id"`
	}
}

type talkOpenInput struct {
	Q string `query:"q" maxLength:"200" doc:"Words of the name"`
}

type talkOpenOutput struct {
	Body struct {
		Rooms []talk.OpenRoom `json:"rooms"`
	}
}

type talkTeamsOutput struct {
	Body struct {
		Teams []talk.Team `json:"teams"`
	}
}

type talkLinkPath struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
}

type talkPeekOutput struct{ Body talk.OpenRoom }

type talkJoinedOutput struct{ Body talk.Joined }

type talkAccessInput struct {
	Room int64 `path:"room"`
	Body struct {
		Open talk.Openness `json:"open"`
		Link string        `json:"link" enum:"keep,new,off" doc:"keep the link, make a new one (the old stops working) or take it away"`
	}
}

type talkAccessOutput struct{ Body talk.AccessSet }

type talkCopiesInput struct {
	Room int64 `path:"room"`
	Body struct {
		Keys []talk.GenKey `json:"keys" maxItems:"100000"`
	}
}

type talkPictureUpload struct {
	Room int64 `path:"room"`
	streamBody
}

type talkPictureInput struct {
	Room int64  `path:"room"`
	Link string `query:"link" pattern:"^([A-Za-z0-9_-]{22})?$" doc:"The link's token, for someone not in the conversation yet"`
	V    int64  `query:"v" doc:"The picture's stamp (RoomView.picture), so a new picture is a new address"`
}

// guestOf says whether the signed-in person is a guest.
func guestOf(ctx context.Context) bool { return principal(ctx).User.Kind == "guest" }

func (s *Server) registerTalkConversations(need func() error) {
	tags := []string{"Talk"}

	register(s, huma.Operation{OperationID: "talk-self", Method: http.MethodPost, Path: "/talk/self", Tags: tags,
		Summary: "The person's Note to self, made on first use"}, Browser,
		func(ctx context.Context, _ *empty) (*talkSelfOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.NoteToSelf(ctx, talkPerson(principal(ctx)))
			out := &talkSelfOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-open-rooms", Method: http.MethodGet, Path: "/talk/open", Tags: tags,
		Summary: "Open conversations the person may join and is not in"}, Member,
		func(ctx context.Context, in *talkOpenInput) (*talkOpenOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			rooms, err := s.talk.OpenRooms(ctx, talkPerson(principal(ctx)), guestOf(ctx), in.Q)
			out := &talkOpenOutput{}
			out.Body.Rooms = rooms
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-teams", Method: http.MethodGet, Path: "/talk/teams", Tags: tags,
		Summary: "The person's teams, to open a conversation to"}, Member,
		func(ctx context.Context, _ *empty) (*talkTeamsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			teams, err := s.talk.MyTeams(ctx, talkPerson(principal(ctx)))
			out := &talkTeamsOutput{}
			out.Body.Teams = teams
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-open-join", Method: http.MethodPost, Path: "/talk/open/{room}/join", Tags: tags,
		Summary: "Join an open conversation; the room's sealed copy of its keys comes with the answer when it has one"}, Member,
		func(ctx context.Context, in *talkRoomPath) (*talkJoinedOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			j, err := s.talk.Join(ctx, talkPerson(principal(ctx)), guestOf(ctx), in.Room, "")
			return &talkJoinedOutput{Body: j}, err
		})

	register(s, huma.Operation{OperationID: "talk-link", Method: http.MethodGet, Path: "/talk/links/{token}", Tags: tags,
		Summary: "The conversation a link leads to"}, Member,
		func(ctx context.Context, in *talkLinkPath) (*talkPeekOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			r, err := s.talk.Peek(ctx, talkPerson(principal(ctx)), guestOf(ctx), 0, in.Token)
			return &talkPeekOutput{Body: r}, err
		})

	register(s, huma.Operation{OperationID: "talk-link-join", Method: http.MethodPost, Path: "/talk/links/{token}/join", Tags: tags,
		Summary: "Join the conversation a link leads to"}, Member,
		func(ctx context.Context, in *talkLinkPath) (*talkJoinedOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			j, err := s.talk.Join(ctx, talkPerson(principal(ctx)), guestOf(ctx), 0, in.Token)
			return &talkJoinedOutput{Body: j}, err
		})

	register(s, huma.Operation{OperationID: "talk-access", Method: http.MethodPut, Path: "/talk/rooms/{room}/access", Tags: tags,
		Summary: "Change who can find a group and its link (its owner)"}, TalkRoomMember,
		func(ctx context.Context, in *talkAccessInput) (*talkAccessOutput, error) {
			a, err := s.talk.SetAccess(ctx, talkPerson(principal(ctx)), talkRole(ctx), in.Room, talk.Access{Open: in.Body.Open, Link: in.Body.Link})
			return &talkAccessOutput{Body: a}, err
		})

	register(s, huma.Operation{OperationID: "talk-copies", Method: http.MethodPost, Path: "/talk/rooms/{room}/copies", Tags: tags,
		Summary: "Keep a joinable room's sealed copy of these generations' keys (from a member who keeps their own sealed copy)", DefaultStatus: 204}, TalkRoom,
		func(ctx context.Context, in *talkCopiesInput) (*empty, error) {
			return nil, s.talk.PutCopies(ctx, talkPerson(principal(ctx)), in.Room, in.Body.Keys)
		})

	register(s, huma.Operation{OperationID: "talk-put-picture", Method: http.MethodPut, Path: "/talk/rooms/{room}/picture", Tags: tags,
		Summary: "Make a picture a group's (made small by the picture engine)", DefaultStatus: 204}, TalkRoom,
		func(ctx context.Context, in *talkPictureUpload) (*empty, error) {
			data, err := readAll(in.streamBody, maxPictureUpload)
			if err != nil {
				return nil, err
			}
			return nil, s.talk.UploadPicture(ctx, guestOf(ctx), in.Room, bytes.NewReader(data))
		})

	register(s, huma.Operation{OperationID: "talk-delete-picture", Method: http.MethodDelete, Path: "/talk/rooms/{room}/picture", Tags: tags,
		Summary: "Take a group's picture away", DefaultStatus: 204}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*empty, error) {
			return nil, s.talk.RemovePicture(ctx, guestOf(ctx), in.Room)
		})

	register(s, withBytes("The picture", []string{"image/*"}, huma.Operation{OperationID: "talk-picture", Method: http.MethodGet, Path: "/talk/pictures/{room}", Tags: tags,
		Summary: "A group's picture, for its members and whoever may join it"}), Browser,
		func(ctx context.Context, in *talkPictureInput) (*huma.StreamResponse, error) {
			if err := need(); err != nil {
				return nil, err
			}
			mime, data, err := s.talk.Picture(ctx, talkPerson(principal(ctx)), guestOf(ctx), in.Room, in.Link)
			if err != nil {
				return nil, err
			}
			return picture(mime, data, "private, max-age=86400"), nil
		})
}
