package copilot

import (
	"context"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/llm"
)

// Titles: a new chat is named at once by its question's first words, as
// before; when the admins choose a title model (ai_settings.title_model,
// empty to start with: one explicit setting, no model guessed), that
// model names the chat while the answer is being written. It is asked
// only once the answer's first word has arrived, so the first token never
// waits for it (docs/copilot-v2.md, C7), and its title replaces the first
// words unless the person renamed the chat meanwhile. Later answers may
// name the chat again as the conversation moves on (retitle.go).

// titleTimeout bounds the title model's call.
const titleTimeout = 20 * time.Second

// titleSystem is the title model's instruction for a new chat.
// llmtest.TitleSystem starts the same way (the stand-in answers it).
const titleSystem = "Name the conversation that starts with the person's message below: a title of 2 to 6 words, in the message's language, " +
	"no quotes, no full stop. Answer with the title only."

// makeTitle asks the title model for a chat's title and stores it, then
// sends it on done ("" when there is none: the model failed, or the
// person named the chat first).
func (s *Service) makeTitle(ctx context.Context, model string, chatID int64, question string, done chan<- string) {
	title := ""
	defer func() { done <- title }()
	ctx, cancel := context.WithTimeout(ctx, titleTimeout)
	defer cancel()
	resp, err := s.llm.Chat(ctx, llm.Request{Model: model, MaxTokens: 40, Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: titleSystem},
		{Role: llm.RoleUser, Content: tool.Clip(question, 2000)},
	}}, llm.Stream{})
	if err != nil {
		s.log.WarnContext(ctx, "copilot: title model failed", "err", err)
		return
	}
	t := cleanTitle(resp.Message.Content)
	if t == "" {
		return
	}
	n, err := s.q.SetCopilotAutoTitle(ctx, store.SetCopilotAutoTitleParams{ID: chatID, Title: t, CheckedAt: s.now()})
	if err != nil {
		s.log.ErrorContext(ctx, "copilot: store title", "err", err)
		return
	}
	if n > 0 {
		title = t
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
