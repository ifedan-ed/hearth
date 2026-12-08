package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/talk"
)

// Administration > Talk > Chats (internal/talk admin.go): group chats by
// name with their owner and members, a group chat made for someone, and a
// chat's ownership given to one of its members. Reading is Admin; the
// changes are AdminFresh and in the audit log.

type talkAdminRoomsInput struct {
	Q string `query:"q" maxLength:"200" doc:"Words of the chat's name; none: the most recently used"`
}

type talkAdminRoomsOutput struct {
	Body struct {
		Rooms []talk.AdminRoom `json:"rooms"`
	}
}

type talkAdminMakeInput struct {
	Body struct {
		Owner    int64   `json:"owner" doc:"Who owns the chat (an account, not a guest); they are in it"`
		Name     string  `json:"name" maxLength:"800"`
		Members  []int64 `json:"members" maxItems:"5000" doc:"Who else is in it"`
		Standard *bool   `json:"standard,omitempty" doc:"Standard (the default for a group: bots, search, guests by link) or Encrypted; fixed once made"`
	}
}

type talkAdminOwnerInput struct {
	Room int64 `path:"room"`
	Body struct {
		User int64 `json:"user" doc:"The member who owns the chat from now on"`
	}
}

func (s *Server) registerTalkAdmin(need func() error) {
	tags := []string{"talk"}

	register(s, huma.Operation{OperationID: "talk-admin-rooms", Method: http.MethodGet, Path: "/admin/talk/rooms", Tags: tags,
		Summary: "Group chats by name, with their owner"}, Admin,
		func(ctx context.Context, in *talkAdminRoomsInput) (*talkAdminRoomsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			rooms, err := s.talk.AdminRooms(ctx, in.Q)
			out := &talkAdminRoomsOutput{}
			out.Body.Rooms = rooms
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-room-members", Method: http.MethodGet, Path: "/admin/talk/rooms/{room}/members", Tags: tags,
		Summary: "A chat's members, to choose its new owner"}, Admin,
		func(ctx context.Context, in *talkRoomPath) (*talkDetailsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			d, err := s.talk.RoomDetails(ctx, in.Room)
			return &talkDetailsOutput{Body: d}, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-make-room", Method: http.MethodPost, Path: "/admin/talk/rooms", Tags: tags,
		Summary: "Make a group chat owned by someone, with the members chosen (the admin is not in it)"}, AdminFresh,
		func(ctx context.Context, in *talkAdminMakeInput) (*talkCreatedOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.MakeRoomFor(ctx, actor(principal(ctx)), talk.RoomMade{Owner: in.Body.Owner, Name: in.Body.Name,
				Members: in.Body.Members, Standard: in.Body.Standard})
			out := &talkCreatedOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-room-owner", Method: http.MethodPut, Path: "/admin/talk/rooms/{room}/owner", Tags: tags,
		Summary: "Give a group chat's ownership to one of its members; its owner stays in it as a member", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *talkAdminOwnerInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.SetOwner(ctx, actor(principal(ctx)), in.Room, in.Body.User)
		})
}
