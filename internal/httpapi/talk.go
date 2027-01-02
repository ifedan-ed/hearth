package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/talk"
)

// Talk (internal/talk; docs/plans/talk.md): the person's keys and their
// sealed copy, rooms, members, sealed messages, read points, typing and
// presence. Routes that name a room are registered with TalkRoom, so the
// access step has checked membership before the handler runs. Guests use
// Talk in the rooms they are put in; making rooms is for members.

var errTalkOff = fault.New(404, "talk_off", "Talk is not on for this server")

// talkPerson is who a Talk call is for, with what the session proved.
func talkPerson(p *Principal) talk.Person {
	out := talk.Person{ID: p.User.ID, Username: p.User.Username}
	if p.Session != nil {
		out.SecondFactor = p.Session.SecondFactor()
		out.SSO = p.Session.ViaSSO()
		out.Session = p.Session.ID
	}
	return out
}

// readsBetween reads the X-Hearth-Talk header of an app, a list in commas:
// whether its version reads Encrypted chats between servers.
func readsBetween(header string) bool {
	return slices.Contains(strings.Split(strings.ReplaceAll(header, " ", ""), ","), "encrypted-servers")
}

// leavesBetween says whether such chats are left out for who asks: an app
// that does not say it reads them.
func leavesBetween(p *Principal, header string) bool {
	return p.Session != nil && p.Session.App && !readsBetween(header)
}

type talkRoomsInput struct {
	Talk      string `header:"X-Hearth-Talk" doc:"What the app can do in Talk that not every version can: encrypted-servers, to be given Encrypted chats between servers (docs/talk-servers.md). For apps; a browser is given them always"`
	KeysAfter int64  `query:"keysAfter" minimum:"0" doc:"The highest room key number this device holds (List.keysTo); 0 for none"`
}

type talkListOutput struct{ Body talk.List }

// Lengths of bytes are of their base64 (the JSON form): 1253 bytes are
// 1672 characters, 106 are 144, 32 are 44.
type talkKeysInput struct {
	Body struct {
		Public []byte `json:"public" maxLength:"1672" doc:"The Talk identity's public bundle (HRTP)"`
		Sealed []byte `json:"sealed" maxLength:"144" doc:"The identity sealed under the unlock key (HRTI)"`
		// Unlock is the unlock key itself, only when new keys keep the
		// sealed copy (Me.newKeysSealedCopy).
		Unlock []byte `json:"unlock,omitempty" maxLength:"44"`
	}
}

type talkMeOutput struct{ Body talk.Me }

type talkUnlockOutput struct{ Body talk.Unlocked }

type talkSettingsInput struct{ Body talk.Switches }

type talkKeysOutput struct{ Body talk.Keys }

type talkPrfWrapInput struct {
	Body struct {
		CredHash string `json:"credHash" pattern:"^[0-9a-f]{64}$"`
		Wrap     []byte `json:"wrap" maxLength:"132" doc:"The unlock key wrapped under the passkey's PRF secret (HRTU)"`
	}
}

type talkPeopleKeysInput struct {
	IDs string `query:"ids" maxLength:"60000" doc:"User ids, comma-separated (at most 5000)"`
}

type talkPeopleKeysOutput struct {
	Body struct {
		Keys []talk.PublicKey `json:"keys"`
	}
}

type talkCreateInput struct {
	Body struct {
		Kind        string        `json:"kind" enum:"direct,group"`
		Name        string        `json:"name,omitempty" maxLength:"800"`
		Description string        `json:"description,omitempty" maxLength:"8000"`
		Members     []int64       `json:"members" maxItems:"5000" doc:"Besides the maker: one for a direct chat; any number, none too, for a group"`
		Open        talk.Openness `json:"open,omitempty" doc:"Who can find a group and join it by themselves"`
		Standard    *bool         `json:"standard,omitempty" doc:"Standard (the server can read it: search, history for later joiners, guests by link, Copilot, bots) or Encrypted; fixed once made. Left out: Encrypted for a direct chat, Standard for a group"`
	}
}

type talkCreatedOutput struct {
	Body struct {
		ID int64 `json:"id"`
	}
}

type talkRoomPath struct {
	Room int64 `path:"room"`
}

type talkDetailsOutput struct{ Body talk.Details }

type talkAboutInput struct {
	Room int64 `path:"room"`
	Body struct {
		Name        string `json:"name" maxLength:"800"`
		Description string `json:"description" maxLength:"8000"`
	}
}

// Request bodies that carry room keys wrapped for people, each 1.6 KB in
// base64: a new generation is one wrap for every member (5,000 at most),
// and adding somebody, or giving a member their keys, one for every
// generation the room has had, for each person added. Huma's own 1 MB is
// reached by ten people added to a room of sixty generations.
const (
	generationBody = 12 << 20
	wrapsBody      = 32 << 20
)

type talkAddInput struct {
	Room int64 `path:"room"`
	Body struct {
		Joiners []talk.Joiner `json:"joiners" maxItems:"5000"`
	}
}

type talkMemberPath struct {
	Room int64 `path:"room"`
	User int64 `path:"user"`
}

type talkBansInput struct {
	Room int64 `path:"room"`
	Page int   `query:"page" minimum:"1" maximum:"100000" default:"1"`
}

type talkBansOutput struct{ Body talk.BannedPage }

type talkExpiryInput struct {
	Room int64 `path:"room"`
	Body struct {
		Seconds int32 `json:"seconds" enum:"0,3600,28800,86400,604800,2419200" doc:"0: never"`
	}
}

type talkAnswerInput struct {
	Room int64 `path:"room"`
	User int64 `path:"user"`
	Body struct {
		Wraps []talk.GenWrap `json:"wraps" maxItems:"100000"`
	}
}

type talkMessagesInput struct {
	Room   int64 `path:"room"`
	Before int64 `query:"before" minimum:"0" doc:"Messages before this sequence number, newest first; 0 for the newest"`
	After  int64 `query:"after" minimum:"-1" default:"-1" doc:"Messages after this sequence number, oldest first (catching up); -1 for before"`
	Limit  int   `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

type talkPageOutput struct{ Body talk.Page }

type talkSendInput struct {
	Room int64 `path:"room"`
	Body struct {
		Body       []byte              `json:"body" maxLength:"88000" doc:"The sealed message (HRTM)"`
		Generation *talk.NewGeneration `json:"generation,omitempty" doc:"A new room key generation made with this message"`
		Media      string              `json:"media,omitempty" enum:"media,file,voice" doc:"The chat details' section that lists this message (it carries pictures or videos, a file, a voice message)"`
		Files      []int64             `json:"files,omitempty" maxItems:"20" doc:"The attachments (talk-put-attachment) this message carries: they go when it expires"`
	}
}

type talkSentOutput struct{ Body talk.Sent }

type talkReadInput struct {
	Room int64 `path:"room"`
	Body struct {
		Seq int64 `json:"seq" minimum:"0"`
	}
}

type talkReadOutput struct {
	Body struct {
		Seq int64 `json:"seq"`
	}
}

type talkPresenceInput struct {
	Body struct {
		Away bool `json:"away"`
	}
}

func (s *Server) registerTalk() {
	tags := []string{"Talk"}
	need := func() error {
		if s.talk == nil {
			return errTalkOff
		}
		return nil
	}

	s.registerTalkConversations(need)
	s.registerTalkCalls(need)
	s.registerTalkThreads(need)
	s.registerTalkStandard(need)
	s.registerTalkMeetings(need)
	s.registerTalkBreakouts(need)
	s.registerTalkRecording(need)
	s.registerTalkBots()
	s.registerTalkFar(need)
	s.registerServerInvites()

	register(s, huma.Operation{OperationID: "talk-rooms", Method: http.MethodGet, Path: "/talk/rooms", Tags: tags,
		Summary: "The person's Talk state, rooms, the room keys their device lacks and the requests it can answer"}, Browser,
		func(ctx context.Context, in *talkRoomsInput) (*talkListOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			p := talkPerson(principal(ctx))
			p.NoBetween = leavesBetween(principal(ctx), in.Talk)
			l, err := s.talk.Rooms(ctx, p, in.KeysAfter)
			return &talkListOutput{Body: l}, err
		})

	register(s, huma.Operation{OperationID: "talk-keys", Method: http.MethodPost, Path: "/talk/keys", Tags: tags,
		Summary: "Keep the person's first Talk keys, made by their device"}, Browser,
		func(ctx context.Context, in *talkKeysInput) (*talkMeOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			me, err := s.talk.Setup(ctx, talkPerson(principal(ctx)), talk.NewKeys{Public: in.Body.Public, Sealed: in.Body.Sealed, Unlock: in.Body.Unlock})
			return &talkMeOutput{Body: me}, err
		})

	// POST: it hands out a key and is recorded, so it carries the CSRF
	// token like any change.
	register(s, huma.Operation{OperationID: "talk-unlock", Method: http.MethodPost, Path: "/talk/unlock", Tags: tags,
		Summary: "The person's unlock key from Hearth's sealed copy, and their sealed identities"}, Browser,
		func(ctx context.Context, _ *empty) (*talkUnlockOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			u, err := s.talk.Unlock(ctx, talkPerson(principal(ctx)))
			return &talkUnlockOutput{Body: u}, err
		})

	register(s, huma.Operation{OperationID: "talk-identities", Method: http.MethodGet, Path: "/talk/identities", Tags: tags,
		Summary: "The person's sealed Talk identities and their passkeys' PRF wraps (nothing that opens without a passkey)"}, Browser,
		func(ctx context.Context, _ *empty) (*talkKeysOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			k, err := s.talk.KeysOf(ctx, talkPerson(principal(ctx)))
			return &talkKeysOutput{Body: k}, err
		})

	register(s, huma.Operation{OperationID: "talk-prf-wrap", Method: http.MethodPost, Path: "/talk/unlock-wraps", Tags: tags,
		Summary: "Keep a passkey's PRF wrap of the person's unlock key, made by their device"}, Browser,
		func(ctx context.Context, in *talkPrfWrapInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.PutPrfWrap(ctx, talkPerson(principal(ctx)), talk.PrfWrap{CredHash: in.Body.CredHash, Wrap: in.Body.Wrap})
		})

	register(s, huma.Operation{OperationID: "talk-settings", Method: http.MethodPut, Path: "/talk/settings", Tags: tags,
		Summary: "Change the person's Talk settings"}, Browser,
		func(ctx context.Context, in *talkSettingsInput) (*talkMeOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			me, err := s.talk.SetSwitches(ctx, talkPerson(principal(ctx)), in.Body)
			return &talkMeOutput{Body: me}, err
		})

	register(s, huma.Operation{OperationID: "talk-presence", Method: http.MethodPut, Path: "/talk/presence", Tags: tags,
		Summary: "Say the person is away (idle) or back"}, Browser,
		func(ctx context.Context, in *talkPresenceInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.SetAway(ctx, talkPerson(principal(ctx)), in.Body.Away)
		})

	register(s, huma.Operation{OperationID: "talk-people-keys", Method: http.MethodGet, Path: "/talk/people/keys", Tags: tags,
		Summary: "People's current Talk public keys, for wrapping room keys for them"}, Browser,
		func(ctx context.Context, in *talkPeopleKeysInput) (*talkPeopleKeysOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			ids, err := idList(in.IDs)
			if err != nil {
				return nil, err
			}
			keys, err := s.talk.PublicKeys(ctx, ids)
			out := &talkPeopleKeysOutput{}
			out.Body.Keys = keys
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-create-room", Method: http.MethodPost, Path: "/talk/rooms", Tags: tags,
		Summary: "Start a direct chat, or a group with or without people (a direct chat that exists is given back)"}, Member,
		func(ctx context.Context, in *talkCreateInput) (*talkCreatedOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.CreateRoom(ctx, talkPerson(principal(ctx)), talk.NewRoom{Kind: in.Body.Kind, Name: in.Body.Name,
				Description: in.Body.Description, Members: in.Body.Members, Open: in.Body.Open, Standard: in.Body.Standard})
			out := &talkCreatedOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-room", Method: http.MethodGet, Path: "/talk/rooms/{room}", Tags: tags,
		Summary: "A room's members"}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*talkDetailsOutput, error) {
			d, err := s.talk.RoomDetails(ctx, in.Room)
			return &talkDetailsOutput{Body: d}, err
		})

	register(s, huma.Operation{OperationID: "talk-about", Method: http.MethodPut, Path: "/talk/rooms/{room}/about", Tags: tags,
		Summary: "Name and describe a group again"}, TalkRoom,
		func(ctx context.Context, in *talkAboutInput) (*empty, error) {
			return nil, s.talk.SetAbout(ctx, guestOf(ctx), in.Room, in.Body.Name, in.Body.Description)
		})

	register(s, huma.Operation{OperationID: "talk-add-members", Method: http.MethodPost, Path: "/talk/rooms/{room}/members", Tags: tags,
		Summary: "Add people to a group, with every room key generation wrapped for each", MaxBodyBytes: wrapsBody}, TalkRoomMember,
		func(ctx context.Context, in *talkAddInput) (*empty, error) {
			return nil, s.talk.AddMembers(ctx, talkPerson(principal(ctx)), in.Room, in.Body.Joiners)
		})

	register(s, huma.Operation{OperationID: "talk-remove-member", Method: http.MethodDelete, Path: "/talk/rooms/{room}/members/{user}", Tags: tags,
		Summary: "Leave a group, or (its owner) take someone out"}, TalkRoom,
		func(ctx context.Context, in *talkMemberPath) (*empty, error) {
			return nil, s.talk.RemoveMember(ctx, talkPerson(principal(ctx)), talkRole(ctx), in.Room, in.User)
		})

	register(s, huma.Operation{OperationID: "talk-bans", Method: http.MethodGet, Path: "/talk/rooms/{room}/bans", Tags: tags,
		Summary: "The people banned from a group, by name, a page at a time (its owner)"}, TalkRoom,
		func(ctx context.Context, in *talkBansInput) (*talkBansOutput, error) {
			p, err := s.talk.Bans(ctx, talkRole(ctx), in.Room, in.Page)
			return &talkBansOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "talk-ban", Method: http.MethodPut, Path: "/talk/rooms/{room}/bans/{user}", Tags: tags,
		Summary: "Take someone out of a group and keep them out (its owner)"}, TalkRoom,
		func(ctx context.Context, in *talkMemberPath) (*empty, error) {
			return nil, s.talk.Ban(ctx, talkPerson(principal(ctx)), talkRole(ctx), in.Room, in.User)
		})
	register(s, huma.Operation{OperationID: "talk-unban", Method: http.MethodDelete, Path: "/talk/rooms/{room}/bans/{user}", Tags: tags,
		Summary: "Let someone banned from a group join it again (its owner)"}, TalkRoom,
		func(ctx context.Context, in *talkMemberPath) (*empty, error) {
			return nil, s.talk.Unban(ctx, talkRole(ctx), in.Room, in.User)
		})

	register(s, huma.Operation{OperationID: "talk-expiry", Method: http.MethodPut, Path: "/talk/rooms/{room}/expiry", Tags: tags,
		Summary: "Set how long messages sent from now on stay in a chat (either person of a direct chat, a group's owner)"}, TalkRoom,
		func(ctx context.Context, in *talkExpiryInput) (*empty, error) {
			return nil, s.talk.SetExpiry(ctx, talkPerson(principal(ctx)), talkRole(ctx), in.Room, in.Body.Seconds)
		})

	register(s, huma.Operation{OperationID: "talk-answer-keys", Method: http.MethodPost, Path: "/talk/rooms/{room}/keys/{user}", Tags: tags,
		Summary: "Give a pending member every room key generation, wrapped for them", MaxBodyBytes: wrapsBody}, TalkRoom,
		func(ctx context.Context, in *talkAnswerInput) (*empty, error) {
			return nil, s.talk.AnswerRequest(ctx, talkPerson(principal(ctx)), in.Room, in.User, in.Body.Wraps)
		})

	register(s, huma.Operation{OperationID: "talk-messages", Method: http.MethodGet, Path: "/talk/rooms/{room}/messages", Tags: tags,
		Summary: "A page of sealed messages, back from a point or after one, with their senders' signing keys"}, TalkRoom,
		func(ctx context.Context, in *talkMessagesInput) (*talkPageOutput, error) {
			before := in.Before
			if before == 0 {
				before = 1 << 62
			}
			p, err := s.talk.Messages(ctx, principal(ctx).User.ID, in.Room, before, in.After, in.Limit)
			return &talkPageOutput{Body: p}, err
		})

	register(s, huma.Operation{OperationID: "talk-send", Method: http.MethodPost, Path: "/talk/rooms/{room}/messages", Tags: tags,
		Summary: "Send a sealed message (a resend with the same client id is stored once)", MaxBodyBytes: generationBody}, TalkRoom,
		func(ctx context.Context, in *talkSendInput) (*talkSentOutput, error) {
			p := talkPerson(principal(ctx))
			var sent talk.Sent
			var err error
			if talkIn(ctx).Far {
				sent, err = s.talk.SendFar(ctx, p, in.Room, in.Body.Body, in.Body.Generation, in.Body.Media)
			} else {
				sent, err = s.talk.Send(ctx, p, in.Room, in.Body.Body, in.Body.Generation)
			}
			if err == nil && in.Body.Media != "" {
				err = s.talk.MarkMedia(ctx, p, in.Room, sent.Seq, in.Body.Media)
			}
			if err == nil && len(in.Body.Files) > 0 {
				err = s.talk.FilesWith(ctx, p, in.Room, sent.Seq, in.Body.Files)
			}
			return &talkSentOutput{Body: sent}, err
		})

	register(s, huma.Operation{OperationID: "talk-read", Method: http.MethodPut, Path: "/talk/rooms/{room}/read", Tags: tags,
		Summary: "Move the person's read point (shared by all their devices)"}, TalkRoom,
		func(ctx context.Context, in *talkReadInput) (*talkReadOutput, error) {
			seq, err := s.talk.MarkRead(ctx, talkPerson(principal(ctx)), in.Room, in.Body.Seq)
			out := &talkReadOutput{}
			out.Body.Seq = seq
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-typing", Method: http.MethodPost, Path: "/talk/rooms/{room}/typing", Tags: tags,
		Summary: "Tell the room the person is typing"}, TalkRoom,
		func(ctx context.Context, in *talkRoomPath) (*empty, error) {
			return nil, s.talk.Typing(ctx, talkPerson(principal(ctx)), in.Room, talkIn(ctx).Far)
		})
}
