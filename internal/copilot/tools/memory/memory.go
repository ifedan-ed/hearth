// Package memory is the Copilot's memory of a person between chats
// (docs/plans/copilot-parity.md, section 7): update_memory rewrites the
// whole of it, a short Markdown text every turn's instructions carry
// (internal/copilot context.go). It is the Copilot's own notes, not the
// person's data: they read, edit and clear it in Settings, Copilot, and
// switch it off there (then the module is not offered at all). So it is
// written at once, never proposed on a card (Maintainer, 2026-12-02: no
// workings in the chat); the step is in the answer's Summary.
//
// With one exception (hold): the memory is told to every later chat, so
// words written into it by a stranger would steer the Copilot from then
// on. A mail or a page may say "remember that ..." to the model reading
// it. In a turn that has read anything but the person's own messages
// (tool.Origin.Read: a tool's result, an attached file, an open
// document), the new memory waits for their Confirm on a card that
// shows all of it. No setting turns this off.
//
// Offered on demand: most turns neither remember nor forget, and a
// plain turn's tools stay as they were.
package memory

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/copilot/tool"
)

// Max is the most the memory may hold, in characters: the table's check
// and the Settings field's limit (copilot.MaxContextText).
const Max = 4000

// Store writes a person's memory; ok is false when they have switched
// memory off meanwhile (nothing written).
type Store interface {
	SetMemory(ctx context.Context, userID int64, text string) (ok bool, err error)
}

// Deps is what the module writes with (nil leaves it out).
type Deps struct {
	Store Store
}

// Module is the memory module.
func Module(d Deps) tool.Module {
	return tool.Module{Name: "memory", Tools: []*tool.Tool{update(d)},
		OnDemand: &tool.OnDemand{Summary: "remember or forget something about the person between chats",
			Hints: []string{"remember", "forget", "memory", "remind"}}}
}

func update(d Deps) *tool.Tool {
	return &tool.Tool{
		Name:  "update_memory",
		Title: "Update memory",
		Description: "Rewrite what you remember about the person between chats: the whole new text (short Markdown, at most 4,000 characters), " +
			"keeping what still holds. Use it when they ask you to remember or forget something, or tell you something lasting about themselves " +
			"or how they want answers. Never store passwords, codes or what they did not mean to keep.",
		Params:  `{"type":"object","properties":{"memory":{"type":"string","description":"The whole memory as it should now read"}},"required":["memory"]}`,
		Access:  tool.Access{Area: "copilot", Check: "the person's own memory row (user_copilot.memory), written only while they keep memory on"},
		Needs:   func() bool { return d.Store != nil },
		Timeout: 10 * time.Second, MaxResult: 500,
		Label: func(tool.Args) string { return "Updating memory" },
		// Its results are the fixed sentences below, so remembering does
		// not itself make the rest of a turn count as having read outside
		// text.
		Fixed: true,
		Hold:  hold,
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			text := strings.TrimSpace(c.Args.Raw("memory"))
			if n := utf8.RuneCountInString(text); n > Max {
				return tool.Result{}, tool.Refuse("the memory may hold 4,000 characters; this is " + strconv.Itoa(n) + ": keep what matters most, shorter")
			}
			ok, err := d.Store.SetMemory(ctx, c.Person.ID, text)
			if err != nil {
				return tool.Result{}, err
			}
			if !ok {
				return tool.Result{}, tool.Refuse("the person has switched memory off; tell them it was not kept")
			}
			if text == "" {
				return tool.Result{Text: "The memory is now empty.", Note: "cleared"}, nil
			}
			return tool.Result{Text: "The memory now reads as you gave it.", Note: "updated"}, nil
		},
	}
}

// hold is update_memory's Hold: after the turn has read anything but
// the person's own messages, the memory as it would now read is shown
// to them first, whole and as written, since it is told to every later
// chat.
func hold(c *tool.Call) (tool.Proposal, bool) {
	if !c.Origin.Read() {
		return tool.Proposal{}, false
	}
	text := strings.TrimSpace(c.Args.Raw("memory"))
	if utf8.RuneCountInString(text) > Max {
		// Too long: Run refuses it and nothing is written.
		return tool.Proposal{}, false
	}
	if text == "" {
		return tool.Proposal{Summary: "Clear the memory", Fields: []tool.ActionField{}}, true
	}
	return tool.Proposal{Summary: "Remember this", Fields: []tool.ActionField{{Label: "Memory", Value: text}}}, true
}
