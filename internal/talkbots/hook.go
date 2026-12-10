package talkbots

import (
	"context"
	"strings"
	"unicode/utf8"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/talk"
)

// Incoming webhooks: POST /api/v1/talk/hooks/{token} with
// {"text": "...", "name": "..."} posts the text into the hook's room as
// the hook (or under the name given). A token that is wrong, removed or
// whose hook is off answers 404, as an address that is not there, so the
// route says nothing about which tokens exist.

// MaxText bounds a bot's message, in characters (a member's message
// takes as much).
const MaxText = 16000

// HookPost is what a webhook is sent.
type HookPost struct {
	Text string `json:"text" minLength:"1" maxLength:"16000" doc:"The message, in Markdown as members write"`
	// Name shows the message under another name than the hook's.
	Name string `json:"name,omitempty" maxLength:"100" doc:"The name shown, instead of the hook's"`
}

// ErrEmpty: a webhook post with no words.
var ErrEmpty = fault.Invalid("talk_bot_empty", "The message has no text")

// Hook posts a webhook's message into its room.
func (s *Service) Hook(ctx context.Context, token string, p HookPost) (talk.Sent, error) {
	if len(token) < 20 || len(token) > 100 {
		return talk.Sent{}, fault.NotFound
	}
	h, err := store.New(s.d.Pool).TalkBotByToken(ctx, tokenHash(token))
	if db.NotFound(err) {
		return talk.Sent{}, fault.NotFound
	}
	if err != nil {
		return talk.Sent{}, err
	}
	text := strings.TrimSpace(p.Text)
	if text == "" || utf8.RuneCountInString(text) > MaxText {
		return talk.Sent{}, ErrEmpty
	}
	if err := s.allow(ctx, h.ID, h.Name, h.PerMinute); err != nil {
		return talk.Sent{}, err
	}
	name := h.Name
	if n, err := cleanName(p.Name); err == nil && p.Name != "" {
		name = n
	}
	sent, err := s.d.Talk.Post(ctx, *h.RoomID, talk.Poster{Bot: "webhook", Name: name}, talk.KindMessage, 0, map[string]any{"text": text})
	if err != nil {
		s.record(ctx, audit.Actor{}, audit.TalkBotPostFail, h.ID, h.Name, map[string]any{"room": *h.RoomID, "reason": reason(err)})
	}
	return sent, err
}

// reason is a failure as the audit log keeps it: a refusal's code, or
// that something went wrong, never an address or a secret.
func reason(err error) string {
	if f, ok := fault.As(err); ok {
		return f.Code
	}
	return "error"
}
