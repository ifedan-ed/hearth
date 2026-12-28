package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/talk"
)

// Breakout rooms in Talk's calls (internal/talk breakouts.go): the plan
// as a device in the call sees it, the host's changes (open, place, the
// timer, close), a token into one of the call's rooms, and a host's
// tickets for a broadcast. The same operations twice: under a chat's call
// (TalkRoom: its members and guests) and under a meeting's (by its link,
// signed in or as its guest), each finding the asker's place in the call
// first (talk.CallSide). End for everyone, a host's too, is here as well.

type breakoutsOutput struct{ Body talk.Breakouts }

type breakoutsJoinBody struct {
	Room int `json:"room" minimum:"0" maximum:"50" doc:"The room: 0 the main room, 1 and up a breakout room"`
}

type breakoutsTimerBody struct {
	Minutes int `json:"minutes" minimum:"0" maximum:"1440" doc:"Everyone comes back this many minutes from now; 0: no timer"`
}

type breakoutsSeatsBody struct {
	Seats []talk.BreakoutSeat `json:"seats" minItems:"1" maxItems:"5000"`
}

// Moderation (internal/talk moderation.go) is a host's as well: what it is,
// and one thing done.

type moderationOutput struct{ Body talk.Moderation }

type chatModerateInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
	Body talk.HostAct
}

type meetModerateInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Call  int64  `path:"call"`
	TalkGuestAuth
	Body talk.HostAct
}

type breakoutsRelayOutput struct{ Body talk.BreakoutRelay }

// The chat's call's inputs (each with its path's fields: Huma reads no
// parameters from an embedded struct).

type chatBreakoutsInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
}

type chatBreakoutsOpenInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
	Body talk.BreakoutPlan
}

type chatBreakoutsSeatsInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
	Body breakoutsSeatsBody
}

type chatBreakoutsTimerInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
	Body breakoutsTimerBody
}

type chatBreakoutsJoinInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
	Body breakoutsJoinBody
}

// The meeting's call's inputs.

type meetBreakoutsInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Call  int64  `path:"call"`
	TalkGuestAuth
}

type meetBreakoutsOpenInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Call  int64  `path:"call"`
	TalkGuestAuth
	Body talk.BreakoutPlan
}

type meetBreakoutsSeatsInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Call  int64  `path:"call"`
	TalkGuestAuth
	Body breakoutsSeatsBody
}

type meetBreakoutsTimerInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Call  int64  `path:"call"`
	TalkGuestAuth
	Body breakoutsTimerBody
}

type meetBreakoutsJoinInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Call  int64  `path:"call"`
	TalkGuestAuth
	Body breakoutsJoinBody
}

func (s *Server) registerTalkBreakouts(need func() error) {
	tags := []string{"Talk"}
	chat := func(ctx context.Context, room, call int64) (talk.CallSide, error) {
		if err := need(); err != nil {
			return talk.CallSide{}, err
		}
		return s.talk.ChatCallSide(ctx, talkPerson(principal(ctx)), talkRole(ctx), room, call)
	}
	meet := func(ctx context.Context, token, guest string, call int64) (talk.CallSide, error) {
		if err := need(); err != nil {
			return talk.CallSide{}, err
		}
		v, err := s.meetVisitor(ctx, token, guest)
		if err != nil {
			return talk.CallSide{}, err
		}
		return s.talk.MeetingCallSide(ctx, token, v, call)
	}
	chatPath := "/talk/rooms/{room}/calls/{call}/breakouts"
	meetPath := "/talk/meet/{token}/calls/{call}/breakouts"

	register(s, huma.Operation{OperationID: "talk-breakouts", Method: http.MethodGet, Path: chatPath, Tags: tags,
		Summary: "The call's breakout rooms: open or not, who is where, the timer"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsInput) (*breakoutsOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.BreakoutState(ctx, side)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-breakouts-open", Method: http.MethodPost, Path: chatPath, Tags: tags,
		Summary: "Split the call into breakout rooms (the host): by hand or at random, with a timer"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsOpenInput) (*breakoutsOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.OpenBreakouts(ctx, side, in.Body)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-breakouts-seats", Method: http.MethodPut, Path: chatPath + "/seats", Tags: tags,
		Summary: "Place people in rooms while they are open (the host): late joiners, moves"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsSeatsInput) (*breakoutsOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.SeatBreakouts(ctx, side, in.Body.Seats)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-breakouts-timer", Method: http.MethodPut, Path: chatPath + "/timer", Tags: tags,
		Summary: "Set or clear the rooms' timer (the host)"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsTimerInput) (*breakoutsOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.BreakoutTimer(ctx, side, in.Body.Minutes)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-breakouts-close", Method: http.MethodPost, Path: chatPath + "/close", Tags: tags,
		Summary: "Bring everyone back to the main room (the host)"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsInput) (*breakoutsOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.CloseBreakouts(ctx, side)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-breakouts-join", Method: http.MethodPost, Path: chatPath + "/join", Tags: tags,
		Summary: "A token into one of the call's rooms: one's own, or any for a host"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsJoinInput) (*talkJoiningOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			j, err := s.talk.BreakoutJoin(ctx, side, in.Body.Room)
			return &talkJoiningOutput{Body: j}, err
		})
	register(s, huma.Operation{OperationID: "talk-breakouts-relay", Method: http.MethodPost, Path: chatPath + "/relay", Tags: tags,
		Summary: "A host's hidden, data-only tickets into every room, to broadcast"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsInput) (*breakoutsRelayOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			r, err := s.talk.RelayTickets(ctx, side)
			return &breakoutsRelayOutput{Body: r}, err
		})

	// A meeting's: the same, by its link (Public: the visitor is found
	// from the session or the guest's token, talk.MeetingCallSide).
	register(s, huma.Operation{OperationID: "talk-meeting-breakouts", Method: http.MethodGet, Path: meetPath, Tags: tags,
		Summary: "The meeting call's breakout rooms"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*breakoutsOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.BreakoutState(ctx, side)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-breakouts-open", Method: http.MethodPost, Path: meetPath, Tags: tags,
		Summary: "Split the meeting's call into breakout rooms (a host)"}, Public,
		func(ctx context.Context, in *meetBreakoutsOpenInput) (*breakoutsOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.OpenBreakouts(ctx, side, in.Body)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-breakouts-seats", Method: http.MethodPut, Path: meetPath + "/seats", Tags: tags,
		Summary: "Place people in the meeting's rooms (a host)"}, Public,
		func(ctx context.Context, in *meetBreakoutsSeatsInput) (*breakoutsOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.SeatBreakouts(ctx, side, in.Body.Seats)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-breakouts-timer", Method: http.MethodPut, Path: meetPath + "/timer", Tags: tags,
		Summary: "Set or clear the meeting's rooms' timer (a host)"}, Public,
		func(ctx context.Context, in *meetBreakoutsTimerInput) (*breakoutsOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.BreakoutTimer(ctx, side, in.Body.Minutes)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-breakouts-close", Method: http.MethodPost, Path: meetPath + "/close", Tags: tags,
		Summary: "Bring everyone in the meeting back to the main room (a host)"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*breakoutsOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			b, err := s.talk.CloseBreakouts(ctx, side)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-breakouts-join", Method: http.MethodPost, Path: meetPath + "/join", Tags: tags,
		Summary: "A token into one of the meeting call's rooms"}, Public,
		func(ctx context.Context, in *meetBreakoutsJoinInput) (*talkJoiningOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			j, err := s.talk.BreakoutJoin(ctx, side, in.Body.Room)
			return &talkJoiningOutput{Body: j}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-breakouts-relay", Method: http.MethodPost, Path: meetPath + "/relay", Tags: tags,
		Summary: "A host's tickets into every room of the meeting's call, to broadcast"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*breakoutsRelayOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			r, err := s.talk.RelayTickets(ctx, side)
			return &breakoutsRelayOutput{Body: r}, err
		})

	// End for everyone (talk.EndCall): a host ends the call for all at
	// once, under a chat's call and under a meeting's. Beside the
	// breakout routes because it is a host's word on the call as they
	// are, found the same way (talk.CallSide).
	register(s, huma.Operation{OperationID: "talk-call-end", Method: http.MethodPost, Path: "/talk/rooms/{room}/calls/{call}/end", Tags: tags,
		Summary: "End the call for everyone in it (a host; either person in a direct chat)"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsInput) (*talkCallOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			c, err := s.talk.EndCall(ctx, side)
			return &talkCallOutput{Body: c}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-call-end", Method: http.MethodPost, Path: "/talk/meet/{token}/calls/{call}/end", Tags: tags,
		Summary: "End the meeting's call for everyone in it (a host)"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*talkCallOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			c, err := s.talk.EndCall(ctx, side)
			return &talkCallOutput{Body: c}, err
		})

	// Moderation, the same way: what the call's others may use, who may all
	// the same, and what a host does about someone.
	register(s, huma.Operation{OperationID: "talk-call-moderation", Method: http.MethodGet, Path: "/talk/rooms/{room}/calls/{call}/moderation", Tags: tags,
		Summary: "What the others in the call may use, and who is let or kept out (a host)"}, TalkRoom,
		func(ctx context.Context, in *chatBreakoutsInput) (*moderationOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			m, err := s.talk.ModerationOf(ctx, side)
			return &moderationOutput{Body: m}, err
		})
	register(s, huma.Operation{OperationID: "talk-call-moderate", Method: http.MethodPost, Path: "/talk/rooms/{room}/calls/{call}/moderation", Tags: tags,
		Summary: "Mute, allow or remove someone in the call, or set what the others may use (a host)"}, TalkRoom,
		func(ctx context.Context, in *chatModerateInput) (*moderationOutput, error) {
			side, err := chat(ctx, in.Room, in.Call)
			if err != nil {
				return nil, err
			}
			m, err := s.talk.Moderate(ctx, side, in.Body)
			return &moderationOutput{Body: m}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-call-moderation", Method: http.MethodGet, Path: "/talk/meet/{token}/calls/{call}/moderation", Tags: tags,
		Summary: "What the others in the meeting's call may use (a host)"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*moderationOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			m, err := s.talk.ModerationOf(ctx, side)
			return &moderationOutput{Body: m}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-call-moderate", Method: http.MethodPost, Path: "/talk/meet/{token}/calls/{call}/moderation", Tags: tags,
		Summary: "Mute, allow or remove someone in the meeting's call, or set what the others may use (a host)"}, Public,
		func(ctx context.Context, in *meetModerateInput) (*moderationOutput, error) {
			side, err := meet(ctx, in.Token, in.Guest, in.Call)
			if err != nil {
				return nil, err
			}
			m, err := s.talk.Moderate(ctx, side, in.Body)
			return &moderationOutput{Body: m}, err
		})
}
