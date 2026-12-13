package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/talk"
)

// Talk's calls (internal/talk calls.go; docs/plans/talk.md, section 6):
// starting one from the notice the caller's device sent with its key,
// joining one going on, a new key after someone was taken out, saying no,
// hanging up,
// the calls a page of the chat shows, and LiveKit's webhooks. Every route
// naming a room is TalkRoom: members, guests in the room included (Talk's
// rule: guests use Talk in the rooms they are put in).

type talkCallStartInput struct {
	Room int64 `path:"room"`
	Body struct {
		Seq   int64 `json:"seq" minimum:"1" doc:"The notice the caller's device sent with the call's key"`
		Video bool  `json:"video"`
	}
}

type talkJoiningOutput struct{ Body talk.Joining }

type talkCallPath struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
}

type talkCallLeaveInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
	Page bool  `query:"page" doc:"The page went away (a reload, a closed tab): out of the call, but in a direct chat the other may wait for them to come back"`
}

type talkCallKeyInput struct {
	Room int64 `path:"room"`
	Call int64 `path:"call"`
	Body struct {
		Seq int64 `json:"seq" minimum:"1" doc:"The notice with the new key, naming the call's first notice"`
	}
}

type talkCallOutput struct{ Body talk.Call }

type talkCallsInput struct {
	Room int64  `path:"room"`
	Seqs string `query:"seqs" maxLength:"4000" doc:"Start notices' sequence numbers, comma-separated"`
}

type talkCallsOutput struct {
	Body struct {
		Calls []talk.Call `json:"calls"`
	}
}

type talkCallHookInput struct {
	Auth    string `header:"Authorization"`
	RawBody []byte `contentType:"application/webhook+json"`
}

func (s *Server) registerTalkCalls(need func() error) {
	tags := []string{"Talk"}

	register(s, huma.Operation{OperationID: "talk-call-start", Method: http.MethodPost, Path: "/talk/rooms/{room}/calls", Tags: tags,
		Summary: "Start a call in a chat (or join the one going on there), from the notice with its key"}, TalkRoom,
		func(ctx context.Context, in *talkCallStartInput) (*talkJoiningOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			j, err := s.talk.StartCall(ctx, talkPerson(principal(ctx)), in.Room, in.Body.Seq, in.Body.Video)
			return &talkJoiningOutput{Body: j}, err
		})

	register(s, huma.Operation{OperationID: "talk-call-join", Method: http.MethodPost, Path: "/talk/rooms/{room}/calls/{call}/join", Tags: tags,
		Summary: "A token to join a call going on in a chat"}, TalkRoom,
		func(ctx context.Context, in *talkCallPath) (*talkJoiningOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			j, err := s.talk.JoinCall(ctx, talkPerson(principal(ctx)), in.Room, in.Call)
			return &talkJoiningOutput{Body: j}, err
		})

	register(s, huma.Operation{OperationID: "talk-call-key", Method: http.MethodPost, Path: "/talk/rooms/{room}/calls/{call}/key", Tags: tags,
		Summary: "Move a call to a new key, sealed by a member in it into the notice named"}, TalkRoom,
		func(ctx context.Context, in *talkCallKeyInput) (*talkCallOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			c, err := s.talk.CallKey(ctx, talkPerson(principal(ctx)), in.Room, in.Call, in.Body.Seq)
			return &talkCallOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "talk-call-decline", Method: http.MethodPost, Path: "/talk/rooms/{room}/calls/{call}/decline", Tags: tags,
		Summary: "Say no to a call ringing"}, TalkRoom,
		func(ctx context.Context, in *talkCallPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.DeclineCall(ctx, talkPerson(principal(ctx)), in.Room, in.Call)
		})

	register(s, huma.Operation{OperationID: "talk-call-leave", Method: http.MethodPost, Path: "/talk/rooms/{room}/calls/{call}/leave", Tags: tags,
		Summary: "Hang up: out of the call at once (in a direct chat, the call is over unless the page only went away)"}, TalkRoom,
		func(ctx context.Context, in *talkCallLeaveInput) (*talkCallOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			c, err := s.talk.LeaveCall(ctx, talkPerson(principal(ctx)), in.Room, in.Call, !in.Page)
			return &talkCallOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "talk-calls", Method: http.MethodGet, Path: "/talk/rooms/{room}/calls", Tags: tags,
		Summary: "The calls a page of the chat shows the start notices of"}, TalkRoom,
		func(ctx context.Context, in *talkCallsInput) (*talkCallsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			seqs, err := idList(in.Seqs)
			if err != nil {
				return nil, err
			}
			out := &talkCallsOutput{}
			out.Body.Calls, err = s.talk.CallsAt(ctx, in.Room, seqs)
			return out, err
		})

	// LiveKit's webhooks: no session; the body is signed with the API
	// key's secret (talk.LiveKit.readHook), and anything else is refused.
	register(s, huma.Operation{OperationID: "talk-call-hook", Method: http.MethodPost, Path: "/talk/calls/hook", Tags: tags,
		Summary: "LiveKit's webhook: who came into a call, who left, a call over"}, Public,
		func(ctx context.Context, in *talkCallHookInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.CallHook(ctx, in.Auth, in.RawBody)
		})

	// Phone dial-in (internal/talk dialin.go): Hearth's dial-in agent
	// sends the PIN a caller keyed in, then knocks for them while they
	// wait. No session; signed with LiveKit's key pair as its webhooks are.
	register(s, huma.Operation{OperationID: "talk-dialin-pin", Method: http.MethodPost, Path: "/talk/dialin/pin", Tags: tags,
		Summary: "The dial-in agent: the PIN a phone caller keyed in"}, Public,
		func(ctx context.Context, in *talkDialInInput) (*talkDialInOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			r, err := s.talk.DialInPin(ctx, in.Auth, in.RawBody)
			return &talkDialInOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "talk-dialin-wait", Method: http.MethodPost, Path: "/talk/dialin/wait", Tags: tags,
		Summary: "The dial-in agent: knock for a phone caller waiting to be let in"}, Public,
		func(ctx context.Context, in *talkDialInInput) (*talkDialInOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			r, err := s.talk.DialInWait(ctx, in.Auth, in.RawBody)
			return &talkDialInOutput{Body: r}, err
		})

	// The deployment's dial-in, set by an admin (Administration > Talk):
	// the numbers and the telephone provider's addresses. Saved, dial-in
	// starts (or stops) without a deploy.
	register(s, huma.Operation{OperationID: "talk-admin-dialin", Method: http.MethodGet, Path: "/admin/talk/dialin", Tags: tags,
		Summary: "Phone dial-in: whether calls are set up, the numbers and the provider's addresses"}, Admin,
		func(ctx context.Context, _ *struct{}) (*talkDialInAdminOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			d, err := s.talk.DialInFor(ctx)
			return &talkDialInAdminOutput{Body: d}, err
		})
	register(s, huma.Operation{OperationID: "talk-admin-set-dialin", Method: http.MethodPut, Path: "/admin/talk/dialin", Tags: tags,
		Summary: "Set phone dial-in: the numbers and the provider's addresses, both or neither (none turns it off)"}, AdminFresh,
		func(ctx context.Context, in *talkDialInSetInput) (*talkDialInSetOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			d, err := s.talk.SetDialIn(ctx, actor(principal(ctx)), in.Body)
			return &talkDialInSetOutput{Body: d}, err
		})
}

type talkDialInAdminOutput struct{ Body talk.DialInAdmin }

type talkDialInSetInput struct{ Body talk.DialInSettings }

type talkDialInSetOutput struct{ Body talk.DialInSettings }

// talkDialInInput is the agent's request: its bytes as signed, sent as
// LiveKit's webhooks are (application/webhook+json).
type talkDialInInput struct {
	Auth    string `header:"Authorization"`
	RawBody []byte `contentType:"application/webhook+json"`
}

type talkDialInOutput struct{ Body talk.DialInReply }
