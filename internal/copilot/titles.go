package copilot

import (
	"context"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/llm"
)

// Titles (Maintainer, 2026-12-09; decisions.md, "Chat titles use the chat's
// own model"): a new chat is named at once by its question's first words;
// once the first answer has been sent, the model that wrote it names the
// chat in the background, and later answers may name it again as the
// conversation moves on (retitle.go). There is no title model of its own
// to choose: every chat is named by its own model, asked with reasoning
// off and a few tokens. Nothing in the answer's path waits for a title:
// it reaches the person's tabs and apps on the live event stream
// (EventTitle), and a chat the person renamed is never named again.

// titleTimeout bounds a title call.
const titleTimeout = 20 * time.Second

// titleSystem is the instruction for a new chat's title.
// llmtest.TitleSystem starts the same way (the stand-in answers it).
const titleSystem = "Name the conversation that starts with the person's message below: a title of 2 to 6 words, " +
	"no quotes, no full stop. " + titleLanguage + " Answer with the title only."

// titleLanguage is the rule for a title's language, in both title
// instructions (here and retitle.go). "In the message's language" was
// not enough: a chat asked in English got a French title (2026-12-10),
// the model taking its language from something other than the person's
// own sentences. So the rule names what decides (the language the person
// writes their sentences in) and everything that does not: names and
// quoted or foreign words inside the message, the subject, the answer,
// and the instruction's own language.
const titleLanguage = "Write the title in the language the person writes their own sentences in. " +
	"Names, titles of works, quoted words and words of another language inside their messages do not change that language, " +
	"and neither does the subject, the language of an answer or the language of these instructions: " +
	"a message written in English gets an English title, also when it asks about a French book or quotes French words."

// titleLater names a chat after a turn has ended, in the background, with
// the model that answered: a new chat from its question (first), any
// other by a check of its title (retitle). It returns at once.
func (s *Service) titleLater(ctx context.Context, model string, chat store.CopilotChat, run int64, question string, first bool) {
	s.later.Add(1)
	go func() {
		defer s.later.Done()
		ctx := context.WithoutCancel(ctx)
		if first {
			s.makeTitle(ctx, model, chat, question)
		} else {
			s.retitle(ctx, model, chat, run)
		}
	}()
}

// askTitle is one title call: the instruction and what the model reads,
// with reasoning off and a few tokens; the answer cleaned as a title.
func (s *Service) askTitle(ctx context.Context, model, system, text string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, titleTimeout)
	defer cancel()
	resp, err := s.llm.Chat(ctx, llm.Request{Model: model, MaxTokens: 40, Effort: llm.ReasoningOff, Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: system},
		{Role: llm.RoleUser, Content: text},
	}}, llm.Stream{})
	if err != nil {
		return "", err
	}
	return cleanTitle(resp.Message.Content), nil
}

// makeTitle names a new chat from its question and tells the person's
// tabs, unless the person named it first.
func (s *Service) makeTitle(ctx context.Context, model string, chat store.CopilotChat, question string) {
	t, err := s.askTitle(ctx, model, titleSystem, tool.Clip(question, 2000))
	if err != nil {
		s.log.WarnContext(ctx, "copilot: title failed", "chat", chat.ID, "err", err)
		return
	}
	if t == "" {
		return
	}
	n, err := s.q.SetCopilotAutoTitle(ctx, store.SetCopilotAutoTitleParams{ID: chat.ID, Title: t, CheckedAt: s.now()})
	if err != nil {
		s.log.ErrorContext(ctx, "copilot: store title", "chat", chat.ID, "err", err)
		return
	}
	if n > 0 {
		s.titled(ctx, chat, t)
	}
}

// titled tells the person's open tabs and apps a chat's new title.
func (s *Service) titled(ctx context.Context, chat store.CopilotChat, title string) {
	if s.hub == nil {
		return
	}
	if err := s.hub.Publish(ctx, []int64{chat.UserID}, nil, EventTitle, TitleEvent{Chat: chat.ID, Title: title}); err != nil {
		s.log.WarnContext(ctx, "copilot: title event", "chat", chat.ID, "err", err)
	}
}

// cleanTitle is a model's title as a title: one line, without the
// quotes, labels and full stop models add anyway.
func cleanTitle(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "Title:"), "title:")
	s = strings.Trim(strings.TrimSpace(s), "\"'*#`.“”‘’ ")
	return tool.OneLine(s, 80)
}
