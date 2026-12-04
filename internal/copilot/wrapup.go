package copilot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/llm"
)

// The Copilot always answers (docs/plans/copilot-always-answers.md).
// A turn that reaches its step limit, its time or the context budget
// does not throw away what it found: its last model call is the
// wrap-up, the same conversation and tools with tool choice "none" and
// one instruction more, which answers from what the results showed, cites
// it, and says plainly what was not found and where it looked. Such a run
// records why (copilot_runs.unfinished), and like a stopped or failed one
// it can be continued from its stored messages (Continue): nothing found
// is searched again, since every round is stored as it happens.
//
// Long turns stay light (historian.go, shorten): tool results the model
// has already read are sent shortened once the turn's results pass
// freshBudget, oldest first, and a turn whose results pass contextBudget
// even so wraps up.

const (
	// turnTime is how long a turn may go on starting rounds of tools; the
	// call after it is the wrap-up. Nothing in flight is cut: a round
	// already started ends as it would. Two minutes is four times the
	// longest turn of the evaluation (26 s at the old 10-step limit) and
	// more than twice run 989's 16 rounds (50 s).
	turnTime = 2 * time.Minute
	// freshBudget is how much of the current turn's tool results
	// (characters) is sent whole; past it the oldest are shortened. About
	// 24 000 tokens: a long handbook's eight parts still fit whole. At
	// 48 000 the evaluation's long-document questions read four parts,
	// lost the first ones to shortening and searched again (tokens in up
	// by a third on them, 2026-12-01).
	freshBudget = 96_000
	// shortResult is how much of a shortened result is kept: a search's
	// first hits or a message's heading, enough to know what it was.
	shortResult = 600
	// contextBudget bounds the current turn's results as sent, after
	// shortening (characters); past it the next call is the wrap-up. Only
	// a turn whose newest round alone is huge reaches it.
	contextBudget = 160_000
)

// Why a turn wrapped up before it had finished looking (the wrap-up
// message's note and copilot_runs.unfinished).
const (
	unfinishedSteps   = "steps"
	unfinishedTime    = "time"
	unfinishedContext = "context"
	// wrapEmpty is the wrap-up after a model ended its turn with no word
	// after its tools (openrouter-gpt-oss-20b did in 18 of 205 general
	// questions): asked once for the answer, never left empty.
	wrapEmpty = "empty"
	// noteCut marks an answer the stop cut off part way (the person's
	// Stop, or the connection going away), so Continue carries it on.
	noteCut = "cut"
)

// wrapReason says whether the call about to be made is the wrap-up, and
// why: the last call the step limit allows, the turn's time spent, or its
// results over the context budget ("": an ordinary call).
func wrapReason(call int, took time.Duration, results int) string {
	switch {
	case call >= maxSteps-1:
		return unfinishedSteps
	case took >= turnTime:
		return unfinishedTime
	case results > contextBudget:
		return unfinishedContext
	}
	return ""
}

// wrapUpText is the instruction that ends a wrap-up's conversation (sent,
// never stored): answer now from what was found, and say what was not.
// Its first words say why, so they differ by reason; the rest, the part
// the model acts on, is the same for every reason.
func wrapUpText(reason string) string {
	why := map[string]string{
		unfinishedSteps:   "You have taken every step this answer may take",
		unfinishedTime:    "The time for this answer is up",
		unfinishedContext: "What you have read fills the room for this answer",
		wrapEmpty:         "You ended without writing an answer",
	}[reason]
	return why + ", so do not search or read anything more. Answer the question now from the tool results above: " +
		"give what you found, citing each fact with its source number, and say plainly what you did not find and where you looked " +
		"(which places, and what you searched for). If nothing answers it, say so in one sentence first. " +
		"Do not tell them to ask again."
}

// Continuing: what the model reads after a stored answer it is to go on
// from (historian.go adds it right after that answer, from the stored
// rows, so every round sends the same bytes).
const (
	goOnLooking = "Go on: look where you have not looked yet, without repeating the searches above, then answer again with everything found, citing it."
	goOnCut     = "Go on from where your answer above stopped, without repeating it."
)

// goOn is the instruction after an assistant message with this note, or
// "" for none.
func goOn(note string) string {
	switch note {
	case unfinishedSteps, unfinishedTime, unfinishedContext:
		return goOnLooking
	case noteCut:
		return goOnCut
	}
	return ""
}

// lookedIn is the wrap-up written by Hearth when the model's is empty (it
// called tools anyway, which are dropped, or wrote nothing): the places
// the turn looked, in plain words ("I looked in your mail, files and
// calendar, and on the web."), from each called tool's area, so the
// person still learns where it looked. Never "ask again" alone, and
// never a tool's name.
func (s *Service) lookedIn(rows []store.CopilotPathRow) string {
	var own, outside []string
	for _, r := range rows[lastUserAt(rows)+1:] {
		for _, c := range callsOf(r.ToolCalls) {
			t, ok := s.tools.Get(c.Name)
			if !ok {
				continue
			}
			own, outside = addPlace(own, outside, c.Name, t.Access.Area)
		}
	}
	return lookedInText(own, outside)
}

// addPlace adds where a tool looks to the places of the person's own or
// those outside, once each, in the order first looked.
func addPlace(own, outside []string, name, area string) ([]string, []string) {
	place, out := placeOf(name, area)
	switch {
	case place == "":
	case out && !slices.Contains(outside, place):
		outside = append(outside, place)
	case !out && !slices.Contains(own, place):
		own = append(own, place)
	}
	return own, outside
}

// placeOf is where a tool looks, as the person would say it: a place of
// their own ("mail", read as "your mail") or one outside (out: "on the
// web"); "" for a tool that looks nowhere worth naming (a figure, a
// picture). The calendar module's tools are told apart by name, since
// one area holds events, contacts and tasks.
func placeOf(name, area string) (place string, out bool) {
	switch area {
	case "pim":
		switch {
		case strings.Contains(name, "contact"):
			return "contacts", false
		case strings.Contains(name, "task"):
			return "tasks", false
		}
		return "calendar", false
	case "web":
		return "on the web", true
	case "literature":
		return "in PubMed", true
	}
	return map[string]string{"mail": "mail", "files": "files", "notes": "notes", "deck": "Deck boards", "spaces": "spaces",
		"references": "references", "pdf": "files", "index": "files, mail and the rest of what you keep"}[area], false
}

// lookedInText is the sentence: the person's own places after "your",
// then the places outside.
func lookedInText(own, outside []string) string {
	const none = "I could not find an answer to this."
	var parts []string
	if len(own) > 0 {
		parts = append(parts, "in your "+andList(own))
	}
	parts = append(parts, outside...)
	if len(parts) == 0 {
		return none
	}
	return none + " I looked " + andList(parts) + "."
}

// andList joins words as a sentence does: "a", "a and b", "a, b and c".
func andList(w []string) string {
	if len(w) == 1 {
		return w[0]
	}
	return strings.Join(w[:len(w)-1], ", ") + " and " + w[len(w)-1]
}

// lastUserAt is the index of the branch's last question (-1: none).
func lastUserAt(rows []store.CopilotPathRow) int {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Role == "user" {
			return i
		}
	}
	return -1
}

var errNoContinue = fault.New(409, "not_unfinished", "This answer cannot be continued")

// Continue goes on with a run that ended before it had finished: one that
// answered at a limit, stopped (the person's Stop, or the connection going
// away), failed, or broke off running. It must be the last answer of its
// branch (no question follows it). The run takes the chat's hold again
// and its loop runs with a fresh count of steps and time; the model reads
// everything the run stored, so nothing is searched again.
func (s *Service) Continue(ctx context.Context, p Person, chatID, runID int64, emit Emit) error {
	start := s.now()
	cfg, err := s.turnSettings(ctx, p, "", chatID, 0)
	if err != nil {
		return err
	}
	if err := s.allowMessage(ctx, p, cfg.lim); err != nil {
		return err
	}
	r, err := s.q.ContinueCopilotRun(ctx, store.ContinueCopilotRunParams{BusyUntil: new(s.now().Add(holdFor)), Run: runID, ID: chatID, UserID: p.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		chat, err := s.chatOf(ctx, p.ID, chatID)
		if err != nil {
			return err
		}
		if chat.BusyUntil != nil && chat.BusyUntil.After(s.now()) {
			return ErrBusy
		}
		return errNoContinue
	}
	if err != nil {
		return err
	}
	chat := store.CopilotChat(r)
	release := s.releaser(ctx, chat.ID)
	defer release()
	run, err := s.q.GetCopilotRun(ctx, runID)
	if err != nil {
		return err
	}
	tn := turn{p: p, chatID: chat.ID, run: run.ID, prompt: run.PromptID, model: llm.ModelInfo{Name: run.Model}, lim: cfg.lim, settings: cfg.tools, person: cfg.person}
	info := infoOf(chat, true)
	emit(TurnEvent{Type: "chat", Chat: &info})
	emit(TurnEvent{Type: "run", Run: &RunInfo{ID: run.ID, Prompt: run.PromptID, Model: run.Model, State: "running", CreatedAt: run.CreatedAt}})
	return s.loop(ctx, tn, start, emit)
}
