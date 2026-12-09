package copilot

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/llm"
)

// Titles that follow the conversation (Maintainer, 2026-12-09; decisions.md,
// "Chat titles follow the conversation"). A chat is named once from its
// first question (titles.go); a chat used all day across topics would
// keep that name. So after an answer, in the background, the title model
// is shown the title and a short digest of the latest turns and answers
// KEEP or a better title. Nothing waits for it: the answer has been sent
// and the chat freed before it starts, and a new title reaches the
// person's open tabs as a live event (EventTitle). It costs one small
// call at most every retitleTurns questions and retitleGap, only for a
// chat still named by Hearth (title_auto): a chat the person renamed is
// never touched. Failures are logged and change nothing.

const (
	// retitleTurns is how many new questions a chat needs since its last
	// check (or its first title) before it is checked again.
	retitleTurns = 2
	// retitleGap is the least time between two checks of one chat.
	retitleGap = 5 * time.Minute
	// retitleSystem is the title model's instruction for a check.
	// llmtest.RetitleSystem starts the same way (the stand-in answers it).
	retitleSystem = "You keep a conversation's title current. You are given its title now, the person's latest messages " +
		"(oldest first) and the opening of the latest answer. If the title still fits what the conversation is now mostly about, " +
		"answer KEEP. Otherwise answer a new title of 2 to 6 words for what it is now mostly about, in the language the person " +
		"writes in, no quotes, no full stop. Answer with KEEP or the title only."
	// keepTitle is the check's answer for "the title still fits".
	keepTitle = "KEEP"
)

// EventTitle is the live event a chat's new title sends to the person's
// open tabs and apps; the history and the chat's header show it at once.
const EventTitle = "copilot_title"

// TitleEvent is EventTitle's data.
type TitleEvent struct {
	Chat  int64  `json:"chat"`
	Title string `json:"title"`
}

// retitleLater starts a check of the chat's title after a turn has ended
// (run: the run that answered), and returns at once.
func (s *Service) retitleLater(ctx context.Context, model string, chat store.CopilotChat, run int64) {
	s.later.Add(1)
	go func() {
		defer s.later.Done()
		s.retitle(context.WithoutCancel(ctx), model, chat, run)
	}()
}

// retitle checks a chat's title against its latest turns and stores a
// better one; it does nothing when no check is due.
func (s *Service) retitle(ctx context.Context, model string, chat store.CopilotChat, run int64) {
	now := s.now()
	was, err := s.q.ClaimCopilotRetitle(ctx, store.ClaimCopilotRetitleParams{ID: chat.ID, Now: now,
		MinTurns: retitleTurns, CheckedBefore: now.Add(-retitleGap)})
	if errors.Is(err, pgx.ErrNoRows) {
		return // too soon, too few new questions, or renamed by the person
	}
	if err != nil {
		s.log.ErrorContext(ctx, "copilot: claim title check", "chat", chat.ID, "err", err)
		return
	}
	rows, err := s.q.CopilotRetitleDigest(ctx, store.CopilotRetitleDigestParams{ChatID: chat.ID, RunID: run})
	if err != nil {
		s.log.ErrorContext(ctx, "copilot: title check's turns", "chat", chat.ID, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, titleTimeout)
	defer cancel()
	resp, err := s.llm.Chat(ctx, llm.Request{Model: model, MaxTokens: 40, Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: retitleSystem},
		{Role: llm.RoleUser, Content: retitleDigest(was, rows)},
	}}, llm.Stream{})
	if err != nil {
		s.log.WarnContext(ctx, "copilot: title check failed", "chat", chat.ID, "err", err)
		return
	}
	t := cleanTitle(resp.Message.Content)
	if t == "" || strings.EqualFold(t, keepTitle) || strings.EqualFold(t, was) {
		return
	}
	n, err := s.q.SetCopilotRetitle(ctx, store.SetCopilotRetitleParams{ID: chat.ID, Title: t, Was: was})
	if err != nil {
		s.log.ErrorContext(ctx, "copilot: store title", "chat", chat.ID, "err", err)
		return
	}
	if n == 0 || s.hub == nil {
		return // renamed by the person meanwhile
	}
	if err := s.hub.Publish(ctx, []int64{chat.UserID}, nil, EventTitle, TitleEvent{Chat: chat.ID, Title: t}); err != nil {
		s.log.WarnContext(ctx, "copilot: title event", "chat", chat.ID, "err", err)
	}
}

// retitleDigest is what the title model reads for a check: the title, the
// latest questions oldest first and the answer's opening, each already
// clipped by the query, so the whole stays a few thousand characters.
func retitleDigest(title string, rows []store.CopilotRetitleDigestRow) string {
	slices.SortFunc(rows, func(a, b store.CopilotRetitleDigestRow) int { return cmp.Compare(a.ID, b.ID) })
	var b strings.Builder
	b.WriteString("Title now: " + title + "\n\nThe person's latest messages:\n")
	answer := ""
	for _, r := range rows {
		if r.Role == "assistant" {
			answer = r.Content
			continue
		}
		b.WriteString("- " + strings.Join(strings.Fields(r.Content), " ") + "\n")
	}
	if answer != "" {
		b.WriteString("\nThe latest answer begins:\n" + answer + "\n")
	}
	return b.String()
}
