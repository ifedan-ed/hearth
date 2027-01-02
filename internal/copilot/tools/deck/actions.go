package deck

// The Deck actions, offered on demand (module deck_actions): one tool,
// change_card, that moves a card to another stack, assigns and
// unassigns people, adds and removes labels, sets or clears the due
// date, marks it done, archives it and comments on it, any of these at
// once. It is one proposal with the card before and after, field by
// field; nothing changes before the person's yes.
//
// Every change goes through decksvc.Service as the person: Authorize
// with edit on the card's board (a comment needs only read, as in
// Deck), then the service's own UpdateCard, SetLabels, SetAssignees,
// MoveCard and AddComment, which record the card's history and tell
// the people assigned or mentioned, as the web app does. The card's
// version is recorded at the first proposal and checked again before
// the run, so a card someone changed meanwhile is refused, not changed
// over their change.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	decksvc "hearth/internal/deck"
)

// Actions is the Deck actions module.
func Actions(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "deck_actions", Tools: []*tool.Tool{m.change()},
		OnDemand: &tool.OnDemand{Summary: "move, assign, label, date, archive or comment on Deck cards",
			Hints: []string{"assign", "unassign", "label", "labels", "comment", "stack"}}}
}

// cardChange is a change to a card as planned: the card and its board
// as they are, and what each part becomes (nil or empty: unchanged).
type cardChange struct {
	g      decksvc.Grant
	view   decksvc.BoardView
	card   decksvc.Card
	stack  *decksvc.Stack
	labels []int64
	people []decksvc.Subject
	edit   decksvc.CardEdit
	// due is the new due date for the card (nil: unchanged or cleared).
	due     *time.Time
	comment string
	// labelsSet and peopleSet: those parts change.
	labelsSet, peopleSet bool
}

func (m module) change() *tool.Tool {
	return &tool.Tool{
		Name:  "change_card",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Change a card",
		Kind:  tool.Action,
		Description: "Change a Deck card (its number from search_deck or read_board): stack moves it (a stack's name or number on its board); " +
			"assign and unassign people (user names or names on the board; \"me\"); add_labels and remove_labels by name; due a day or time, " +
			"or \"none\" to clear it; done true or false; archive true or false; comment adds a comment. Give only what changes.",
		Params: `{"type":"object","properties":{"card":{"type":"integer"},"stack":{"type":"string"},` +
			`"assign":{"type":"array","items":{"type":"string"}},"unassign":{"type":"array","items":{"type":"string"}},` +
			`"add_labels":{"type":"array","items":{"type":"string"}},"remove_labels":{"type":"array","items":{"type":"string"}},` +
			`"due":{"type":"string","description":"2026-11-30, 2026-11-30T17:00 local time, or none"},"done":{"type":"boolean"},` +
			`"archive":{"type":"boolean"},"comment":{"type":"string"}},"required":["card"]}`,
		Access: tool.Access{Area: "deck", Check: "decksvc.Service's Authorize as the person: edit on the card's board (read for a comment); written over the card's version shown"},
		Cites:  []string{"card"}, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(tool.Args) string { return "Changing a card" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			ch, err := m.planChange(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Change the card " + strconv.Quote(ch.card.Title) + " on " + ch.view.Board.Title, Fields: ch.fields(c.Person.Location())}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			ch, err := m.planChange(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			done, err := m.apply(ctx, actor(c.Person), ch)
			if err != nil {
				if len(done) > 0 {
					return tool.Result{}, tool.Partly("the card is "+strings.Join(done, ", ")+", but the rest is not done", err)
				}
				return tool.Result{}, err
			}
			board := ch.g.Board
			link := cardLinkOf(board, ch.card.ID)
			n, err := c.Sources.Number(ctx, "card", strconv.FormatInt(ch.card.ID, 10), ch.card.Title, link, "Deck card")
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s: %s.", n, ch.card.Title, strings.Join(done, ", ")), Note: "card changed", Link: link}, nil
		},
	}
}

// apply makes the planned changes in a fixed order (its fields, labels,
// people, the move, the comment) and says which were made, so a change
// that fails half way can say how far it got.
func (m module) apply(ctx context.Context, a decksvc.Actor, ch cardChange) ([]string, error) {
	var done []string
	id := ch.card.ID
	if ch.edit != (decksvc.CardEdit{}) {
		if _, err := m.Deck.UpdateCard(ctx, a, ch.g, id, ch.edit); err != nil {
			return done, err
		}
		done = append(done, "changed")
	}
	if ch.labelsSet {
		if _, err := m.Deck.SetLabels(ctx, a, ch.g, id, ch.labels); err != nil {
			return done, err
		}
		done = append(done, "labelled")
	}
	if ch.peopleSet {
		if _, err := m.Deck.SetAssignees(ctx, a, ch.g, id, ch.people); err != nil {
			return done, err
		}
		done = append(done, "assigned")
	}
	if ch.stack != nil {
		_, left, err := m.Deck.MoveCard(ctx, a, ch.g, id, decksvc.Move{StackID: ch.stack.ID, After: lastIn(ch.view, ch.stack.ID, id)})
		if err != nil {
			return done, err
		}
		done = append(done, "moved to "+ch.stack.Title)
		if left > 0 {
			done = append(done, fmt.Sprintf("attachments left off (who added them cannot open that board): %d", left))
		}
	}
	if ch.comment != "" {
		if _, err := m.Deck.AddComment(ctx, a, ch.g, id, ch.comment); err != nil {
			return done, err
		}
		done = append(done, "commented")
	}
	return done, nil
}

// lastIn is the last card of a stack other than the one moving (0: the
// stack is empty), so a moved card goes to the stack's end.
func lastIn(v decksvc.BoardView, stack, moving int64) int64 {
	var last int64
	pos := 0.0
	for _, c := range v.Cards {
		if c.StackID == stack && c.ID != moving && (last == 0 || c.Position > pos) {
			last, pos = c.ID, c.Position
		}
	}
	return last
}

// planChange reads the card and its board as the person and works out
// each part of the change, refusing what the board does not have (a
// stack, a label, a person) by naming what it does.
func (m module) planChange(ctx context.Context, c *tool.Call) (cardChange, error) {
	var ch cardChange
	a := actor(c.Person)
	id := c.Args.Num("card")
	only := func(keys ...string) bool {
		for k := range c.Args {
			if k != "card" && k != "version" && !slices.Contains(keys, k) {
				return false
			}
		}
		return true
	}
	need := decksvc.NeedEdit
	if only("comment") {
		need = decksvc.NeedRead
	}
	g, err := m.Deck.Authorize(ctx, a.ID, decksvc.Target{Kind: decksvc.OnCard, ID: id}, need, false)
	if err != nil {
		return ch, err
	}
	card, err := m.Deck.Card(ctx, g, id)
	if err != nil {
		return ch, err
	}
	if seen := c.Args.Num("version"); seen != 0 && seen != card.Version {
		return ch, tool.Refuse(card.Title + " changed after this was proposed; read it again and propose the change anew")
	}
	v, err := m.Deck.View(ctx, a, g)
	if err != nil {
		return ch, err
	}
	ch.g, ch.view, ch.card = g, v, card
	if s := c.Args.Str("stack"); s != "" {
		i := slices.IndexFunc(v.Stacks, func(st decksvc.Stack) bool {
			return strings.EqualFold(st.Title, s) || strconv.FormatInt(st.ID, 10) == s
		})
		if i < 0 {
			return ch, tool.Refuse("no stack " + strconv.Quote(s) + " on " + v.Board.Title + "; its stacks: " + stackNames(v))
		}
		if v.Stacks[i].ID != card.StackID {
			ch.stack = &v.Stacks[i]
		}
	}
	if add, drop := c.Args.Strs("add_labels"), c.Args.Strs("remove_labels"); len(add)+len(drop) > 0 {
		labels := slices.Clone(card.Labels)
		for _, name := range append(slices.Clone(add), drop...) {
			l, ok := labelNamed(v, name)
			if !ok {
				return ch, tool.Refuse("no label " + strconv.Quote(name) + " on " + v.Board.Title + "; its labels: " + labelNames(v))
			}
			has := slices.Contains(labels, l.ID)
			if slices.Contains(add, name) && !has {
				labels = append(labels, l.ID)
			} else if !slices.Contains(add, name) && has {
				labels = slices.DeleteFunc(labels, func(x int64) bool { return x == l.ID })
			}
		}
		if !sameIDs(labels, card.Labels) {
			ch.labels, ch.labelsSet = labels, true
		}
	}
	if add, drop := c.Args.Strs("assign"), c.Args.Strs("unassign"); len(add)+len(drop) > 0 {
		people := slices.Clone(card.Assignees)
		for _, name := range append(slices.Clone(add), drop...) {
			p, err := personNamed(v, c.Person, name)
			if err != nil {
				return ch, err
			}
			at := slices.IndexFunc(people, func(s decksvc.Subject) bool { return s.Kind == "user" && s.ID == p.ID })
			if slices.Contains(add, name) && at < 0 {
				people = append(people, decksvc.Subject{Kind: "user", ID: p.ID, Name: p.Name})
			} else if !slices.Contains(add, name) && at >= 0 {
				people = slices.Delete(people, at, at+1)
			}
		}
		if len(people) != len(card.Assignees) || len(newOnes(card.Assignees, people)) > 0 {
			ch.people, ch.peopleSet = people, true
		}
	}
	if d := c.Args.Str("due"); d != "" {
		if strings.EqualFold(d, "none") {
			if card.DueAt != nil {
				ch.edit.ClearDue = true
			}
		} else {
			t, allDay, ok := tool.ParseWhen(d, c.Person.Location())
			if !ok {
				return ch, tool.Refuse("due is not a day like 2026-11-30, a time like 2026-11-30T17:00, or none")
			}
			if allDay {
				// A day is due at its end in the person's zone, as create_card.
				t = tool.DayEnd(t)
			}
			if card.DueAt == nil || !card.DueAt.Equal(t) {
				u := t.UTC()
				ch.edit.DueAt, ch.due = &u, &u
			}
		}
	}
	if _, ok := c.Args["done"]; ok && c.Args.Bool("done") != (card.DoneAt != nil) {
		ch.edit.Done = new(c.Args.Bool("done"))
	}
	if _, ok := c.Args["archive"]; ok && c.Args.Bool("archive") != card.Archived {
		ch.edit.Archived = new(c.Args.Bool("archive"))
	}
	ch.comment = strings.TrimSpace(c.Args.Raw("comment"))
	if len([]rune(ch.comment)) > 10000 {
		return ch, tool.Refuse("a comment has at most 10,000 characters")
	}
	if ch.edit == (decksvc.CardEdit{}) && !ch.labelsSet && !ch.peopleSet && ch.stack == nil && ch.comment == "" {
		return ch, tool.Refuse("that changes nothing on " + card.Title)
	}
	c.Args["version"] = float64(card.Version)
	return ch, nil
}

// fields are the card before and after, part by part, for the card the
// person confirms.
func (ch cardChange) fields(z *time.Location) []tool.ActionField {
	v := ch.view
	fields := []tool.ActionField{{Label: "Card", Value: ch.card.Title}, {Label: "Board", Value: v.Board.Title}}
	if ch.stack != nil {
		fields = append(fields, tool.ActionField{Label: "Stack", Value: stackTitle(v, ch.card.StackID) + "\n→ " + ch.stack.Title})
	}
	if ch.peopleSet {
		fields = append(fields, tool.ActionField{Label: "Assigned", Value: subjects(ch.card.Assignees) + "\n→ " + subjects(ch.people)})
	}
	if ch.labelsSet {
		fields = append(fields, tool.ActionField{Label: "Labels", Value: labelsOf(v, ch.card.Labels) + "\n→ " + labelsOf(v, ch.labels)})
	}
	if ch.edit.ClearDue || ch.due != nil {
		after := "(none)"
		if ch.due != nil {
			after = ch.due.In(z).Format("Mon 2 Jan 2006, 15:04")
		}
		fields = append(fields, tool.ActionField{Label: "Due", Value: when(ch.card.DueAt, z) + "\n→ " + after})
	}
	if ch.edit.Done != nil {
		fields = append(fields, tool.ActionField{Label: "Done", Value: yesNo(!*ch.edit.Done) + "\n→ " + yesNo(*ch.edit.Done)})
	}
	if ch.edit.Archived != nil {
		fields = append(fields, tool.ActionField{Label: "Archived", Value: yesNo(!*ch.edit.Archived) + "\n→ " + yesNo(*ch.edit.Archived)})
	}
	if ch.comment != "" {
		fields = append(fields, tool.ActionField{Label: "Comment", Value: tool.Clip(ch.comment, 4000)})
	}
	if added := newOnes(ch.card.Assignees, ch.people); ch.peopleSet && len(added) > 0 {
		fields = append(fields, tool.ActionField{Label: "Told", Value: subjects(added) + " (a notification)"})
	}
	return fields
}

func when(t *time.Time, z *time.Location) string {
	if t == nil {
		return "(none)"
	}
	return t.In(z).Format("Mon 2 Jan 2006, 15:04")
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func stackTitle(v decksvc.BoardView, id int64) string {
	for _, st := range v.Stacks {
		if st.ID == id {
			return st.Title
		}
	}
	return "(stack " + strconv.FormatInt(id, 10) + ")"
}

func stackNames(v decksvc.BoardView) string {
	var out []string
	for _, st := range v.Stacks {
		out = append(out, st.Title)
	}
	return strings.Join(out, ", ")
}

func labelNamed(v decksvc.BoardView, name string) (decksvc.Label, bool) {
	for _, l := range v.Labels {
		if strings.EqualFold(l.Title, name) {
			return l, true
		}
	}
	return decksvc.Label{}, false
}

func labelNames(v decksvc.BoardView) string {
	if len(v.Labels) == 0 {
		return "none"
	}
	var out []string
	for _, l := range v.Labels {
		out = append(out, l.Title)
	}
	return strings.Join(out, ", ")
}

func labelsOf(v decksvc.BoardView, ids []int64) string {
	var out []string
	for _, id := range ids {
		for _, l := range v.Labels {
			if l.ID == id {
				out = append(out, l.Title)
			}
		}
	}
	if len(out) == 0 {
		return "(none)"
	}
	return strings.Join(out, ", ")
}

// personNamed is someone who can read the board, by user name or name
// (any case), or "me"; a name several people share is refused with
// their user names.
func personNamed(v decksvc.BoardView, me tool.Person, name string) (decksvc.Person, error) {
	if strings.EqualFold(name, "me") {
		name = me.Username
	}
	var found []decksvc.Person
	for _, p := range v.People {
		if strings.EqualFold(p.Username, name) {
			return p, nil
		}
		if strings.EqualFold(p.Name, name) {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		var names []string
		for _, p := range v.People {
			names = append(names, p.Name+" ("+p.Username+")")
		}
		return decksvc.Person{}, tool.Refuse(strconv.Quote(name) + " cannot see " + v.Board.Title + "; those who can: " + strings.Join(names, ", "))
	}
	var users []string
	for _, p := range found {
		users = append(users, p.Username)
	}
	return decksvc.Person{}, tool.Refuse(strconv.Quote(name) + " is the name of several people; give a user name: " + strings.Join(users, ", "))
}

func subjects(s []decksvc.Subject) string {
	if len(s) == 0 {
		return "(nobody)"
	}
	var out []string
	for _, x := range s {
		out = append(out, x.Name)
	}
	return strings.Join(out, ", ")
}

// newOnes are the subjects in b and not in a.
func newOnes(a, b []decksvc.Subject) []decksvc.Subject {
	var out []decksvc.Subject
	for _, x := range b {
		if !slices.ContainsFunc(a, func(y decksvc.Subject) bool { return x.Kind == y.Kind && x.ID == y.ID }) {
			out = append(out, x)
		}
	}
	return out
}

func sameIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}
