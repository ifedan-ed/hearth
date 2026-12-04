package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/talkbots"
)

// Talk's bots (internal/talkbots; docs/plans/talk-standard.md, section
// 4): the webhooks' public address, slash commands, a room's bots in its
// details, and Administration, Talk, Bots. Every route naming a room is
// TalkRoom or TalkRoomMember; the service refuses an Encrypted room.

type talkHookInput struct {
	// No pattern: a token of the wrong shape answers 404 as a wrong one
	// does, not a validation error that tells the shape.
	Token string `path:"token" maxLength:"200"`
	Body  talkbots.HookPost
}

type talkCommandInput struct {
	Room int64 `path:"room"`
	Body talkbots.Command
}

type talkCommandOutput struct{ Body talkbots.Said }

type talkRoomBotsOutput struct{ Body talkbots.RoomBots }

type talkRoomBotInput struct {
	Room int64 `path:"room"`
	Bot  int64 `path:"bot"`
}

type talkMakeHookInput struct {
	Room int64 `path:"room"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

type talkBotSecretOutput struct{ Body talkbots.Secret }

type talkBotsOutput struct {
	Body struct {
		Bots []talkbots.Bot `json:"bots"`
		// PerMinute is a new bot's limit unless one is chosen.
		PerMinute int `json:"perMinute"`
	}
}

type talkNewBotInput struct{ Body talkbots.NewBot }

type talkBotPath struct {
	Bot int64 `path:"bot"`
}

type talkChangeBotInput struct {
	Bot  int64 `path:"bot"`
	Body talkbots.BotChange
}

type talkBotOutput struct{ Body talkbots.Bot }

type talkBotRoomsInput struct {
	Q string `query:"q" maxLength:"200" doc:"Words of the chat's name"`
}

type talkBotRoomsOutput struct {
	Body struct {
		Rooms []talkbots.Room `json:"rooms"`
	}
}

func (s *Server) registerTalkBots() {
	tags := []string{"talk"}
	need := func() error {
		if s.talkbots == nil {
			return errTalkOff
		}
		return nil
	}

	// The webhooks' address: public, the token is the key. A wrong one
	// answers 404, Talk off too.
	register(s, huma.Operation{OperationID: "talk-hook-post", Method: http.MethodPost, Path: "/talk/hooks/{token}", Tags: tags,
		Summary: "Post a message into a Standard chat through its webhook (the token is the webhook's secret)"}, Public,
		func(ctx context.Context, in *talkHookInput) (*talkSentOutput, error) {
			if s.talkbots == nil {
				return nil, fault.NotFound
			}
			sent, err := s.talkbots.Hook(ctx, in.Token, in.Body)
			return &talkSentOutput{Body: sent}, err
		})

	register(s, huma.Operation{OperationID: "talk-command", Method: http.MethodPost, Path: "/talk/rooms/{room}/commands", Tags: tags,
		Summary: "Run a slash command (/poll, /remind) in a Standard chat; the answer is for the sender alone"}, TalkRoom,
		func(ctx context.Context, in *talkCommandInput) (*talkCommandOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			p := principal(ctx).User
			name := p.DisplayName
			if name == "" {
				name = p.Username
			}
			said, err := s.talkbots.Run(ctx, talkbots.Person{ID: p.ID, Name: name}, in.Room, in.Body)
			return &talkCommandOutput{Body: said}, err
		})

	register(s, huma.Operation{OperationID: "talk-room-bots", Method: http.MethodGet, Path: "/talk/rooms/{room}/bots", Tags: tags,
		Summary: "A Standard chat's bots: its webhooks, the bots in it and those its owner may add"}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*talkRoomBotsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			b, err := s.talkbots.ForRoom(ctx, talkRole(ctx), in.Room)
			return &talkRoomBotsOutput{Body: b}, err
		})

	register(s, huma.Operation{OperationID: "talk-room-make-hook", Method: http.MethodPost, Path: "/talk/rooms/{room}/hooks", Tags: tags,
		Summary: "Make a webhook into a Standard chat (its owner); its address is shown once"}, TalkRoomMember,
		func(ctx context.Context, in *talkMakeHookInput) (*talkBotSecretOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			sec, err := s.talkbots.MakeHook(ctx, actor(principal(ctx)), talkRole(ctx), in.Room, in.Body.Name)
			return &talkBotSecretOutput{Body: sec}, err
		})

	register(s, huma.Operation{OperationID: "talk-room-delete-hook", Method: http.MethodDelete, Path: "/talk/rooms/{room}/hooks/{bot}", Tags: tags,
		Summary: "Delete one of a chat's webhooks (its owner)", DefaultStatus: 204}, TalkRoomMember,
		func(ctx context.Context, in *talkRoomBotInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talkbots.DeleteHook(ctx, actor(principal(ctx)), talkRole(ctx), in.Room, in.Bot)
		})

	register(s, huma.Operation{OperationID: "talk-room-add-bot", Method: http.MethodPut, Path: "/talk/rooms/{room}/bots/{bot}", Tags: tags,
		Summary: "Add a bot that may go in any Standard chat to this one (its owner)", DefaultStatus: 204}, TalkRoomMember,
		func(ctx context.Context, in *talkRoomBotInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talkbots.AddToRoom(ctx, actor(principal(ctx)), talkRole(ctx), in.Room, in.Bot)
		})

	register(s, huma.Operation{OperationID: "talk-room-remove-bot", Method: http.MethodDelete, Path: "/talk/rooms/{room}/bots/{bot}", Tags: tags,
		Summary: "Take a bot out of a chat (its owner)", DefaultStatus: 204}, TalkRoomMember,
		func(ctx context.Context, in *talkRoomBotInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talkbots.RemoveFromRoom(ctx, actor(principal(ctx)), talkRole(ctx), in.Room, in.Bot)
		})

	// Administration, Talk, Bots.
	register(s, huma.Operation{OperationID: "talk-admin-bots", Method: http.MethodGet, Path: "/admin/talk/bots", Tags: tags,
		Summary: "Every Talk bot (no secrets)"}, Admin,
		func(ctx context.Context, _ *struct{}) (*talkBotsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			bots, err := s.talkbots.List(ctx)
			out := &talkBotsOutput{}
			out.Body.Bots, out.Body.PerMinute = bots, talkbots.DefaultPerMinute
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-bot-rooms", Method: http.MethodGet, Path: "/admin/talk/bot-rooms", Tags: tags,
		Summary: "Standard group chats by name, to choose a bot's chats"}, Admin,
		func(ctx context.Context, in *talkBotRoomsInput) (*talkBotRoomsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			rooms, err := s.talkbots.Rooms(ctx, in.Q)
			out := &talkBotRoomsOutput{}
			out.Body.Rooms = rooms
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-make-bot", Method: http.MethodPost, Path: "/admin/talk/bots", Tags: tags,
		Summary: "Make a webhook or an outgoing bot; its address or secret is shown once"}, AdminFresh,
		func(ctx context.Context, in *talkNewBotInput) (*talkBotSecretOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			sec, err := s.talkbots.Create(ctx, actor(principal(ctx)), in.Body)
			return &talkBotSecretOutput{Body: sec}, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-change-bot", Method: http.MethodPatch, Path: "/admin/talk/bots/{bot}", Tags: tags,
		Summary: "Change a bot: its name, on or off, its address, its chats, its limit"}, AdminFresh,
		func(ctx context.Context, in *talkChangeBotInput) (*talkBotOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			b, err := s.talkbots.Change(ctx, actor(principal(ctx)), in.Bot, in.Body)
			return &talkBotOutput{Body: b}, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-bot-secret", Method: http.MethodPost, Path: "/admin/talk/bots/{bot}/secret", Tags: tags,
		Summary: "Make a bot's secret anew (a webhook's address, an outgoing bot's signing secret); shown once, the old one stops"}, AdminFresh,
		func(ctx context.Context, in *talkBotPath) (*talkBotSecretOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			sec, err := s.talkbots.NewSecret(ctx, actor(principal(ctx)), in.Bot)
			return &talkBotSecretOutput{Body: sec}, err
		})

	register(s, huma.Operation{OperationID: "talk-admin-delete-bot", Method: http.MethodDelete, Path: "/admin/talk/bots/{bot}", Tags: tags,
		Summary: "Delete a bot (what it posted stays)", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *talkBotPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talkbots.Delete(ctx, actor(principal(ctx)), in.Bot)
		})
}
