// Package deck is the Copilot's Deck module: find boards and cards, read
// a board or a card, and add a card once the person says yes.
//
// Every call goes through decksvc.Service as the person (its Authorize), so
// the Copilot sees the boards they may read and no others, and adds a
// card only where they may edit. Without a Deck service the tools are not
// offered.
package deck

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	decksvc "hearth/internal/deck"
)

// Deps is what the module works with (Deck nil: no Deck tools offered).
type Deps struct {
	Deck *decksvc.Service
}

var access = tool.Access{Area: "deck", Check: "decksvc.Service's Authorize as the person: read on the board"}

type module struct{ Deps }

// Module is the Deck tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "deck", Tools: []*tool.Tool{m.search(), m.board(), m.card(), m.create()}}
}

func (m module) on() bool { return m.Deck != nil }

const maxBoardCards = 120

func actor(p tool.Person) decksvc.Actor {
	return decksvc.Actor{ID: p.ID, Username: p.Username, Name: p.Name, Guest: p.Files.Guest}
}

func boardLink(id int64) string { return "/deck/board/" + strconv.FormatInt(id, 10) }

func cardLinkOf(board, card int64) string {
	return boardLink(board) + "/card/" + strconv.FormatInt(card, 10)
}

func (m module) search() *tool.Tool {
	return &tool.Tool{
		Name:        "search_deck",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Search Deck",
		Description: "Find the person's Deck boards and cards by words in titles and card descriptions; with no words, list their boards and the open cards due soon (assigned to them or to nobody).",
		Params:      `{"type":"object","properties":{"query":{"type":"string"}}}`,
		Access:      access, Cites: []string{"board", "card"}, Parallel: true, Needs: m.on,
		Timeout: 20 * time.Second, MaxResult: 16000,
		Label: func(a tool.Args) string {
			if q := a.Str("query"); q != "" {
				return "Searching Deck for " + q
			}
			return "Looking at Deck"
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			a := actor(c.Person)
			q := c.Args.Str("query")
			var lines []string
			if q == "" {
				boards, err := m.Deck.Boards(ctx, a)
				if err != nil {
					return tool.Result{}, err
				}
				for _, b := range boards {
					if b.DeletedAt != nil || b.Archived {
						continue
					}
					n, err := c.Sources.Number(ctx, "board", strconv.FormatInt(b.ID, 10), b.Title, boardLink(b.ID), "Board of "+b.Owner.Name)
					if err != nil {
						return tool.Result{}, err
					}
					lines = append(lines, fmt.Sprintf("[%d] board %s (id %d, owner %s)", n, b.Title, b.ID, b.Owner.Name))
				}
				due, err := m.Deck.Due(ctx, a, time.Unix(0, 0), time.Now().AddDate(0, 0, 30), true, 30)
				if err != nil {
					return tool.Result{}, err
				}
				for _, d := range due {
					n, err := c.Sources.Number(ctx, "card", strconv.FormatInt(d.ID, 10), d.Title, cardLinkOf(d.BoardID, d.ID), d.Board+" › "+d.Stack)
					if err != nil {
						return tool.Result{}, err
					}
					lines = append(lines, fmt.Sprintf("[%d] card %s (id %d) due %s, on %s in %s", n, d.Title, d.ID, d.DueAt.In(c.Person.Location()).Format("2006-01-02 15:04"), d.Board, d.Stack))
				}
			} else {
				f, err := m.Deck.Search(ctx, a, q, 20)
				if err != nil {
					return tool.Result{}, err
				}
				for _, b := range f.Boards {
					n, err := c.Sources.Number(ctx, "board", strconv.FormatInt(b.ID, 10), b.Title, boardLink(b.ID), "Board of "+b.Owner.Name)
					if err != nil {
						return tool.Result{}, err
					}
					lines = append(lines, fmt.Sprintf("[%d] board %s (id %d)", n, b.Title, b.ID))
				}
				for _, fc := range f.Cards {
					n, err := c.Sources.Number(ctx, "card", strconv.FormatInt(fc.ID, 10), fc.Title, cardLinkOf(fc.BoardID, fc.ID), fc.Board+" › "+fc.Stack)
					if err != nil {
						return tool.Result{}, err
					}
					line := fmt.Sprintf("[%d] card %s (id %d) on %s in %s", n, fc.Title, fc.ID, fc.Board, fc.Stack)
					if fc.Snippet != "" {
						line += ": " + tool.OneLine(fc.Snippet, 160)
					}
					lines = append(lines, line)
				}
			}
			if len(lines) == 0 {
				return tool.Result{Text: "Nothing found in Deck.", Note: "nothing found"}, nil
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(lines), "result")}, nil
		},
	}
}

func (m module) board() *tool.Tool {
	return &tool.Tool{
		Name:        "read_board",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Read a board",
		Description: "Read a Deck board: its stacks (columns) in order and their cards with labels, assignees and due dates.",
		Params:      `{"type":"object","properties":{"board":{"type":"integer","description":"A board id"}},"required":["board"]}`,
		Access:      access, Cites: []string{"board", "card"}, Parallel: true, Needs: m.on,
		Timeout: 20 * time.Second, MaxResult: 32000,
		Label: func(tool.Args) string { return "Reading a board" },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			a := actor(c.Person)
			g, err := m.Deck.Authorize(ctx, a.ID, decksvc.Target{Kind: decksvc.OnBoard, ID: c.Args.Num("board")}, decksvc.NeedRead, false)
			if err != nil {
				return tool.Result{}, err
			}
			v, err := m.Deck.View(ctx, a, g)
			if err != nil {
				return tool.Result{}, err
			}
			labels := map[int64]string{}
			for _, l := range v.Labels {
				labels[l.ID] = l.Title
			}
			n, err := c.Sources.Number(ctx, "board", strconv.FormatInt(g.Board, 10), v.Board.Title, boardLink(g.Board), "Board of "+v.Board.Owner.Name)
			if err != nil {
				return tool.Result{}, err
			}
			lines := []string{fmt.Sprintf("[%d] board %s", n, v.Board.Title)}
			count := 0
			for _, st := range v.Stacks {
				lines = append(lines, fmt.Sprintf("Stack %s (id %d):", st.Title, st.ID))
				for _, card := range v.Cards {
					if card.StackID != st.ID {
						continue
					}
					if count == maxBoardCards {
						lines = append(lines, "... more cards; search for words to find others")
						break
					}
					count++
					cn, err := c.Sources.Number(ctx, "card", strconv.FormatInt(card.ID, 10), card.Title, cardLinkOf(g.Board, card.ID), v.Board.Title+" › "+st.Title)
					if err != nil {
						return tool.Result{}, err
					}
					line := fmt.Sprintf("  [%d] %s (id %d", cn, card.Title, card.ID)
					if card.DueAt != nil {
						line += ", due " + card.DueAt.In(c.Person.Location()).Format("2006-01-02 15:04")
					}
					if card.DoneAt != nil {
						line += ", done"
					}
					var ls []string
					for _, l := range card.Labels {
						ls = append(ls, labels[l])
					}
					if len(ls) > 0 {
						line += ", labels " + strings.Join(ls, ", ")
					}
					var who []string
					for _, as := range card.Assignees {
						who = append(who, as.Name)
					}
					if len(who) > 0 {
						line += ", assigned to " + strings.Join(who, ", ")
					}
					lines = append(lines, line+")")
				}
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(count, "card")}, nil
		},
	}
}

func (m module) card() *tool.Tool {
	return &tool.Tool{
		Name:        "read_card",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Read a card",
		Description: "Read one Deck card in full: its description (with checklists), labels, assignees, due date and comments.",
		Params:      `{"type":"object","properties":{"card":{"type":"integer","description":"A card id"}},"required":["card"]}`,
		Access:      access, Cites: []string{"card"}, Parallel: true, Needs: m.on,
		Timeout: 20 * time.Second, MaxResult: 40000,
		Label: func(tool.Args) string { return "Reading a card" },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			a := actor(c.Person)
			id := c.Args.Num("card")
			g, err := m.Deck.Authorize(ctx, a.ID, decksvc.Target{Kind: decksvc.OnCard, ID: id}, decksvc.NeedRead, false)
			if err != nil {
				return tool.Result{}, err
			}
			card, err := m.Deck.Card(ctx, g, id)
			if err != nil {
				return tool.Result{}, err
			}
			comments, err := m.Deck.Comments(ctx, g, id)
			if err != nil {
				return tool.Result{}, err
			}
			n, err := c.Sources.Number(ctx, "card", strconv.FormatInt(id, 10), card.Title, cardLinkOf(g.Board, id), "Deck card")
			if err != nil {
				return tool.Result{}, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "[%d] card %s\n", n, card.Title)
			if card.DueAt != nil {
				fmt.Fprintf(&b, "Due %s\n", card.DueAt.In(c.Person.Location()).Format("2006-01-02 15:04"))
			}
			if card.DoneAt != nil {
				b.WriteString("Done\n")
			}
			for _, as := range card.Assignees {
				fmt.Fprintf(&b, "Assigned to %s\n", as.Name)
			}
			if card.Description != "" {
				b.WriteString("Description:\n" + tool.Clip(card.Description, 6000) + "\n")
			}
			for _, cm := range comments {
				fmt.Fprintf(&b, "Comment by %s on %s: %s\n", cm.Author.Name, cm.CreatedAt.In(c.Person.Location()).Format("2006-01-02"), tool.Clip(cm.Body, 1000))
			}
			return tool.Result{Text: b.String(), Note: "card read"}, nil
		},
	}
}

func (m module) create() *tool.Tool {
	return &tool.Tool{
		Name:        "create_card",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Add a card",
		Kind:        tool.Action,
		Description: "Add a card to a Deck board the person may edit: to the named stack, or the board's first stack.",
		Params: `{"type":"object","properties":{"board":{"type":"integer","description":"A board id"},"stack":{"type":"integer","description":"A stack id on that board"},` +
			`"title":{"type":"string"},"description":{"type":"string","description":"Markdown; - [ ] for checklist items"},"due":{"type":"string","description":"2026-11-30, or 2026-11-30T17:00 local time"}},"required":["board","title"]}`,
		Access: tool.Access{Area: "deck", Check: "decksvc.Service's Authorize as the person: edit on the board and the stack"},
		Cites:  []string{"card"}, Needs: m.on, MarkdownFields: []string{"Description"},
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Adding the card " + strconv.Quote(a.Str("title")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			title := c.Args.Str("title")
			if title == "" {
				return tool.Proposal{}, tool.Refuse("the card needs a title")
			}
			v, stack, err := m.cardPlace(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			c.Args["stack"] = float64(stack.ID)
			fields := []tool.ActionField{{Label: "Card", Value: title}, {Label: "Board", Value: v.Board.Title}, {Label: "Stack", Value: stack.Title}}
			if d := c.Args.Str("due"); d != "" {
				t, allDay, ok := tool.ParseWhen(d, c.Person.Location())
				if !ok {
					return tool.Proposal{}, tool.Refuse("due is not a day like 2026-11-30 or a time like 2026-11-30T17:00")
				}
				if allDay {
					// A day is due at its end in the person's zone.
					t = t.Add(23*time.Hour + 59*time.Minute)
				}
				c.Args["due"] = t.UTC().Format(time.RFC3339)
				fields = append(fields, tool.ActionField{Label: "Due", Value: t.Format("Mon 2 Jan 2006, 15:04")})
			}
			if d := c.Args.Str("description"); d != "" {
				fields = append(fields, tool.ActionField{Label: "Description", Value: tool.Clip(d, 2000)})
			}
			return tool.Proposal{Summary: "Add the card " + strconv.Quote(title) + " to " + v.Board.Title, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			a := actor(c.Person)
			stackID := c.Args.Num("stack")
			g, err := m.Deck.Authorize(ctx, a.ID, decksvc.Target{Kind: decksvc.OnStack, ID: stackID}, decksvc.NeedEdit, false)
			if err != nil {
				return tool.Result{}, err
			}
			nc := decksvc.NewCard{Title: c.Args.Str("title"), Description: c.Args.Str("description")}
			if d := c.Args.Str("due"); d != "" {
				t, err := time.Parse(time.RFC3339, d)
				if err != nil {
					return tool.Result{}, tool.Refuse("due is not a time")
				}
				nc.DueAt = &t
			}
			card, err := m.Deck.CreateCard(ctx, a, g, stackID, nc)
			if err != nil {
				return tool.Result{}, err
			}
			link := cardLinkOf(g.Board, card.ID)
			n, err := c.Sources.Number(ctx, "card", strconv.FormatInt(card.ID, 10), card.Title, link, "Deck card")
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s is on the board.", n, card.Title), Note: "card added", Link: link}, nil
		},
	}
}

// cardPlace is the board and stack a new card goes in: the stack named
// (on that board), or the board's first; the person must be able to edit
// the board.
func (m module) cardPlace(ctx context.Context, c *tool.Call) (decksvc.BoardView, decksvc.Stack, error) {
	a := actor(c.Person)
	g, err := m.Deck.Authorize(ctx, a.ID, decksvc.Target{Kind: decksvc.OnBoard, ID: c.Args.Num("board")}, decksvc.NeedEdit, false)
	if err != nil {
		return decksvc.BoardView{}, decksvc.Stack{}, err
	}
	v, err := m.Deck.View(ctx, a, g)
	if err != nil {
		return v, decksvc.Stack{}, err
	}
	if len(v.Stacks) == 0 {
		return v, decksvc.Stack{}, tool.Refuse("the board has no stacks yet")
	}
	want := c.Args.Num("stack")
	if want == 0 {
		return v, v.Stacks[0], nil
	}
	for _, st := range v.Stacks {
		if st.ID == want {
			return v, st, nil
		}
	}
	return v, decksvc.Stack{}, tool.Refuse("that stack is not on the board")
}
