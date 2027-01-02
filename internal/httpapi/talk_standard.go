package httpapi

import (
	"context"
	"encoding/hex"
	"net/http"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/copilot"
	"hearth/internal/searchpage"
	"hearth/internal/talk"
)

// Talk's Standard rooms (internal/talk plain.go, standard.go, guests.go;
// docs/plans/talk-standard.md): searching them, the Copilot's draft of a
// reply, and guests by a link. A guest has no account: the guest routes
// are public and take the token the link's page was given in the header
// X-Talk-Guest; the service decides what it opens.

type talkSearchInput struct {
	Q      string `query:"q" minLength:"1" maxLength:"200" doc:"The words"`
	Room   int64  `query:"room" minimum:"0" doc:"Only this room (0: every Standard room of the person's)"`
	Limit  int    `query:"limit" minimum:"1" maximum:"50" default:"20"`
	Cursor string `query:"cursor" maxLength:"200" doc:"The last page's next, for the page after it"`
}

type talkSearchOutput struct {
	Body struct {
		Found []talk.Found `json:"found"`
		Next  string       `json:"next,omitempty"`
	}
}

type talkDraftInput struct {
	Room int64 `path:"room"`
	Body struct {
		Seq  int64  `json:"seq" minimum:"1" doc:"The message to answer"`
		Hint string `json:"hint,omitempty" maxLength:"1000" doc:"What the reply should say, if the person said"`
	}
}

type talkGuestPath struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
}

type talkGuestJoinInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Body  struct {
		Name string `json:"name" minLength:"1" maxLength:"400"`
	}
}

type talkGuestSessionOutput struct{ Body talk.GuestSession }

// TalkGuestAuth is a guest's token, in each guest request. Exported:
// huma reads an embedded struct's fields only when its type is.
type TalkGuestAuth struct {
	Guest string `header:"X-Talk-Guest" maxLength:"64" doc:"The guest's token, from joining"`
}

type talkGuestRoomOutput struct{ Body talk.GuestRoom }

type talkGuestMessagesInput struct {
	TalkGuestAuth
	Before int64 `query:"before" minimum:"0" doc:"Messages before this sequence number, newest first; 0 for the newest"`
	After  int64 `query:"after" minimum:"-1" default:"-1" doc:"Messages after this sequence number, oldest first; -1 for before"`
	Limit  int   `query:"limit" minimum:"1" maximum:"100" default:"50"`
}

type talkGuestSendInput struct {
	TalkGuestAuth
	Body struct {
		Text   string      `json:"text" minLength:"1" maxLength:"16000"`
		Client string      `json:"client" pattern:"^[0-9a-f]{32}$" doc:"16 random bytes in hex, made by the page, so a resend lands once"`
		Reply  *talk.Quote `json:"reply,omitempty"`
	}
}

type talkGuestRemoveInput struct {
	Room  int64 `path:"room"`
	Guest int64 `path:"guest"`
}

func (s *Server) registerTalkStandard(need func() error) {
	tags := []string{"Talk"}

	register(s, huma.Operation{OperationID: "talk-search", Method: http.MethodGet, Path: "/talk/search", Tags: tags,
		Summary: "Messages holding the words in the person's Standard chats, newest first (Encrypted chats are searched on the device)"}, Browser,
		func(ctx context.Context, in *talkSearchInput) (*talkSearchOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			at, err := searchpage.At(in.Cursor)
			if err != nil {
				return nil, err
			}
			found, next, more, err := s.talk.Search(ctx, principal(ctx).User.ID, in.Room, in.Q, in.Limit, at)
			out := &talkSearchOutput{}
			out.Body.Found, out.Body.Next = found, searchpage.Next(next, more)
			return out, err
		})

	// A draft of a reply to one message, from the chat the server reads:
	// streamed to the person alone, never sent or kept. A Standard chat
	// with the Copilot let in only.
	event := s.api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[copilot.TurnEvent](), true, "")
	stream := map[string]*huma.Response{"200": {Description: "Server-sent events, one JSON TurnEvent per data line",
		Content: map[string]*huma.MediaType{"text/event-stream": {Schema: event}}}}
	register(s, huma.Operation{OperationID: "talk-copilot-draft", Method: http.MethodPost, Path: "/talk/rooms/{room}/copilot/draft", Tags: tags,
		Responses: stream, Summary: "A draft reply to a message of a Standard chat the Copilot is in, streamed to the person only (nothing sent or kept)"},
		TalkRoomMember,
		func(ctx context.Context, in *talkDraftInput) (*huma.StreamResponse, error) {
			if s.copilot == nil {
				return nil, copilot.ErrOff
			}
			if std, err := s.talk.IsStandard(ctx, in.Room); err != nil {
				return nil, err
			} else if !std {
				return nil, talk.ErrNotStandard
			}
			if err := s.talk.CopilotOn(ctx, in.Room); err != nil {
				return nil, err
			}
			target, err := s.talk.MessageText(ctx, in.Room, in.Body.Seq)
			if err != nil {
				return nil, err
			}
			lines, err := s.talk.RecentLines(ctx, principal(ctx).User.ID, in.Room, in.Body.Seq, copilot.MaxChatLines)
			if err != nil {
				return nil, err
			}
			p := cuser(principal(ctx))
			task := copilot.ChatTask{Question: copilot.DraftQuestion(p.Name, target.From, target.Text, in.Body.Hint), Lines: copilot.LinesOf(lines, p.Location())}
			return s.copilotStream(func(ctx context.Context, emit copilot.Emit) error {
				start := time.Now()
				res, err := s.copilot.ChatTask(ctx, p, task, func(t string) { emit(copilot.TurnEvent{Type: "text", Text: t}) })
				if err != nil {
					return err
				}
				emit(copilot.TurnEvent{Type: "done", Run: &copilot.RunInfo{Model: res.Model, State: "done",
					TokensIn: res.Usage.PromptTokens, TokensOut: res.Usage.CompletionTokens, TookMs: int(time.Since(start).Milliseconds())}})
				return nil
			}), nil
		})

	register(s, huma.Operation{OperationID: "talk-remove-guest", Method: http.MethodDelete, Path: "/talk/rooms/{room}/guests/{guest}", Tags: tags,
		Summary: "Take a guest out of a chat (its owner)"}, TalkRoomMember,
		func(ctx context.Context, in *talkGuestRemoveInput) (*empty, error) {
			return nil, s.talk.RemoveGuest(ctx, talkRole(ctx), in.Room, in.Guest)
		})

	// Guests by a link (public: the link's token, then the guest's).
	register(s, huma.Operation{OperationID: "talk-guest-peek", Method: http.MethodGet, Path: "/talk/guest/{token}", Tags: tags,
		Summary: "What a Standard chat's link shows a visitor before they type a name"}, Public,
		func(ctx context.Context, in *talkGuestPath) (*talkPeekOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			r, err := s.talk.LinkRoom(ctx, in.Token)
			return &talkPeekOutput{Body: r}, err
		})

	register(s, huma.Operation{OperationID: "talk-guest-join", Method: http.MethodPost, Path: "/talk/guest/{token}", Tags: tags,
		Summary: "Come into a Standard chat by its link as a guest, under a name: gives the guest's token"}, Public,
		func(ctx context.Context, in *talkGuestJoinInput) (*talkGuestSessionOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			var user int64
			if sess := cookieSession(ctx); sess != nil {
				user = sess.UserID
			}
			g, err := s.talk.GuestJoin(ctx, in.Token, in.Body.Name, user)
			return &talkGuestSessionOutput{Body: g}, err
		})

	register(s, huma.Operation{OperationID: "talk-guest-room", Method: http.MethodGet, Path: "/talk/guest/room", Tags: tags,
		Summary: "The chat a guest is in, with the names of the people in it"}, Public,
		func(ctx context.Context, in *TalkGuestAuth) (*talkGuestRoomOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			g, err := s.talk.GuestByToken(ctx, in.Guest)
			if err != nil {
				return nil, err
			}
			v, err := s.talk.GuestView(ctx, g)
			return &talkGuestRoomOutput{Body: v}, err
		})

	register(s, huma.Operation{OperationID: "talk-guest-messages", Method: http.MethodGet, Path: "/talk/guest/messages", Tags: tags,
		Summary: "A page of the guest's chat, back from a point or after one"}, Public,
		func(ctx context.Context, in *talkGuestMessagesInput) (*talkPageOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			g, err := s.talk.GuestByToken(ctx, in.Guest)
			if err != nil {
				return nil, err
			}
			before := in.Before
			if before == 0 {
				before = 1 << 62
			}
			p, err := s.talk.GuestMessages(ctx, g, before, in.After, in.Limit)
			return &talkPageOutput{Body: p}, err
		})

	register(s, huma.Operation{OperationID: "talk-guest-send", Method: http.MethodPost, Path: "/talk/guest/messages", Tags: tags,
		Summary: "A guest writes in their chat"}, Public,
		func(ctx context.Context, in *talkGuestSendInput) (*talkSentOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			g, err := s.talk.GuestByToken(ctx, in.Guest)
			if err != nil {
				return nil, err
			}
			client, _ := hex.DecodeString(in.Body.Client)
			sent, err := s.talk.GuestSend(ctx, g, in.Body.Text, in.Body.Reply, client)
			return &talkSentOutput{Body: sent}, err
		})
}
