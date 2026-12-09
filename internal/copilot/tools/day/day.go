// Package day is the Copilot's my_day: the person's day in one call, for
// "what's my day" or "summarise my day". It reads, as the person, the
// events of today that have not ended (their shown calendars), open
// tasks and Deck cards due today or overdue, unread and starred mail
// (the mail that wants them) and Talk chats with unread messages (their
// names and counts only, never the messages). Each event, task, card and
// message is a numbered source, so the answer cites and links it; chats
// are listed by name and count, uncited (a chat is no source kind: the
// Copilot screen has no room under its size ceiling for one).
//
// Times are in the person's Hearth time zone (Settings, Time zone, as
// Calendar shows them) and on their device's clock, 12 or 24 hours
// (tool.Person.Clock12), so the answer reads as the rest of Hearth.
// What the person keeps from the Copilot (mail, calendar) is not read.
//
// One call rather than the model calling the calendar, tasks, mail and
// Talk tools in turn: the question is common, and four steps would be
// four round trips through the model.
package day

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/copilot/tool"
	decksvc "hearth/internal/deck"
	"hearth/internal/mailapp"
	pimsvc "hearth/internal/pim"
)

// Chat is one Talk chat with unread messages: its id, its name (the
// other person's, in a direct chat) and how many are unread.
type Chat struct {
	ID     int64
	Name   string
	Unread int64
}

// Chats lists a person's chats with unread messages, the latest first,
// leaving out muted and hidden ones (internal/copilot reads them from
// Talk's tables; Talk is none of the Copilot's four areas).
type Chats interface {
	UnreadChats(ctx context.Context, userID int64, limit int) ([]Chat, error)
}

// Deps is what the module reads with; a nil service leaves its part out.
type Deps struct {
	PIM   *pimsvc.Service
	Deck  *decksvc.Service
	Mail  *mailapp.Service
	Chats Chats
}

// row is how many things of one kind are read at most.
const row = 8

// Module is the day module, offered on demand.
func Module(d Deps) tool.Module {
	return tool.Module{Name: "day", Tools: []*tool.Tool{myDay(d)},
		OnDemand: &tool.OnDemand{Summary: "the person's day: today's events, what is due, mail and chats waiting",
			Hints: []string{"day", "today", "agenda"}}}
}

func myDay(d Deps) *tool.Tool {
	return &tool.Tool{
		Name:  "my_day",
		Title: "Look at the day",
		Description: "The person's day: today's events not yet over, tasks and cards due today or overdue, unread and starred mail, and chats with unread messages, " +
			"each numbered to cite, with times as the person reads them. Use it for \"what's my day\", \"summarise my day\" or what needs them today.",
		Params: `{"type":"object","properties":{}}`,
		Access: tool.Access{Area: "pim", Check: "pim.Service, deck.Service and mailapp.Service as the person; Talk's unread counts for the person's own memberships"},
		Areas:  tool.Areas{tool.AreaCalendar: tool.Part, tool.AreaMail: tool.Part, tool.AreaFiles: tool.Never},
		Cites:  []string{"event", "task", "card", "mail"}, Parallel: true,
		Needs: func() bool { return d.PIM != nil },
		// Mail's own limit is 8 seconds a mailbox.
		Timeout: 20 * time.Second, MaxResult: 8000,
		Label: func(tool.Args) string { return "Looking at the day" },
		Run:   func(ctx context.Context, c *tool.Call) (tool.Result, error) { return run(ctx, d, c, time.Now()) },
	}
}

// item is one thing of the day before it is numbered.
type item struct {
	kind, ref, title, detail, link string
}

// run reads the parts side by side (one that fails is left out and
// said so) and numbers them in order: events, due, mail, chats.
func run(ctx context.Context, d Deps, c *tool.Call, at time.Time) (tool.Result, error) {
	p := c.Person
	now := at.In(p.Location())
	clock := "15:04"
	if p.Clock12 {
		clock = "3:04 PM"
	}
	var (
		parts  [4][]item
		failed [4]bool
		wg     sync.WaitGroup
	)
	part := func(i int, read func() ([]item, error)) {
		wg.Go(func() {
			items, err := read()
			parts[i], failed[i] = items, err != nil
		})
	}
	calendar := !c.Off(tool.AreaCalendar)
	if calendar {
		part(0, func() ([]item, error) { return events(ctx, d, p, now, clock) })
		part(1, func() ([]item, error) { return due(ctx, d, p, now) })
	}
	mail := !c.Off(tool.AreaMail) && d.Mail != nil
	if mail {
		part(2, func() ([]item, error) { return mails(ctx, d, p) })
	}
	if d.Chats != nil {
		part(3, func() ([]item, error) { return chats(ctx, d, p) })
	}
	wg.Wait()

	var b strings.Builder
	fmt.Fprintf(&b, "Today is %s; it is now %s (%s). Write times as given.\n", now.Format("Monday 2 January 2006"), now.Format(clock), p.Location())
	n := 0
	for i, items := range parts {
		for _, it := range items {
			if it.kind == "chat" {
				fmt.Fprintf(&b, "Chat %s: %s\n", oneLine(it.title), it.detail)
				n++
				continue
			}
			num, err := c.Sources.Number(ctx, it.kind, it.ref, it.title, it.link, it.detail)
			if err != nil {
				return tool.Result{}, err
			}
			fmt.Fprintf(&b, "[%d] %s (%s, %s)\n", num, oneLine(it.title), it.kind, oneLine(it.detail))
			n++
		}
		if failed[i] {
			fmt.Fprintf(&b, "(%s could not be read just now)\n", []string{"Events", "Tasks and cards", "Mail", "Chats"}[i])
		}
	}
	if !calendar {
		b.WriteString("(The person keeps their calendar and tasks from you.)\n")
	}
	if !mail && d.Mail != nil {
		b.WriteString("(The person keeps their mail from you.)\n")
	}
	if n == 0 {
		b.WriteString("Nothing planned, due or waiting today.\n")
	}
	return tool.Result{Text: b.String(), Note: strconv.Itoa(n) + " things"}, nil
}

// events are today's events in the shown calendars that have not ended.
func events(ctx context.Context, d Deps, p tool.Person, now time.Time, clock string) ([]item, error) {
	all, err := d.PIM.Collections(ctx, p.PIM, "")
	if err != nil {
		return nil, err
	}
	shown := slices.DeleteFunc(all, func(c pimsvc.Collection) bool { return c.Hidden })
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	views, err := d.PIM.Views(ctx, p.PIM, shown, start, start.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	views = slices.DeleteFunc(views, func(v pimsvc.View) bool { return !v.AllDay && !v.End.After(now) })
	slices.SortStableFunc(views, func(a, b pimsvc.View) int { return a.Start.Compare(b.Start) })
	day := start.Format(time.DateOnly)
	var out []item
	for _, v := range views[:min(len(views), row)] {
		when := "all day"
		if !v.AllDay {
			when = v.Start.In(now.Location()).Format(clock) + " to " + v.End.In(now.Location()).Format(clock)
		}
		if v.Location != "" {
			when += ", " + v.Location
		}
		out = append(out, item{kind: "event", ref: strconv.FormatInt(v.CalendarID, 10) + "/" + v.URI + "/" + v.RecurrenceID,
			title: orUntitled(v.Title), detail: when, link: pimsvc.EventLink(day, v.CalendarID, v.URI, v.RecurrenceID)})
	}
	return out, nil
}

// due are open tasks of the shown lists and Deck cards (assigned to the
// person or to nobody) due today or overdue, the oldest first.
func due(ctx context.Context, d Deps, p tool.Person, now time.Time) ([]item, error) {
	today := now.Format(time.DateOnly)
	lists, err := d.PIM.TaskLists(ctx, p.PIM)
	if err != nil {
		return nil, err
	}
	lists = slices.DeleteFunc(lists, func(l pimsvc.Collection) bool { return l.Hidden })
	tasks, err := d.PIM.Tasks(ctx, p.PIM, lists)
	if err != nil {
		return nil, err
	}
	tasks = slices.DeleteFunc(tasks, func(t pimsvc.Task) bool {
		return t.Status == pimsvc.TaskCompleted || t.Status == "CANCELLED" || len(t.Due) < 10 || t.Due[:10] > today
	})
	slices.SortStableFunc(tasks, func(a, b pimsvc.Task) int { return strings.Compare(a.Due, b.Due) })
	var out []item
	for _, t := range tasks[:min(len(tasks), row)] {
		out = append(out, item{kind: "task", ref: strconv.FormatInt(t.List, 10) + "/" + t.URI, title: orUntitled(t.Summary),
			detail: dueLine(t.Due[:10], today), link: pimsvc.TaskLink(t.List, t.URI)})
	}
	if d.Deck != nil {
		end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
		cards, err := d.Deck.Due(ctx, decksvc.Actor{ID: p.ID, Username: p.Username, Name: p.Name, Guest: p.Files.Guest}, time.Unix(0, 0), end, true, row)
		if err != nil {
			return nil, err
		}
		for _, k := range cards {
			out = append(out, item{kind: "card", ref: strconv.FormatInt(k.ID, 10), title: orUntitled(k.Title),
				detail: dueLine(k.DueAt.In(now.Location()).Format(time.DateOnly), today) + ", board " + k.Board,
				link:   "/deck/board/" + strconv.FormatInt(k.BoardID, 10) + "/card/" + strconv.FormatInt(k.ID, 10)})
		}
	}
	return out, nil
}

// dueLine says when a thing was due: today, or since which day.
func dueLine(day, today string) string {
	if day == today {
		return "due today"
	}
	if t, err := time.Parse(time.DateOnly, day); err == nil {
		return "overdue since " + t.Format("Monday 2 January")
	}
	return "overdue"
}

// mails are the unread and starred conversations, newest first.
func mails(ctx context.Context, d Deps, p tool.Person) ([]item, error) {
	list, err := d.Mail.Important(ctx, p.Mail, row)
	if err != nil {
		return nil, err
	}
	var out []item
	for _, m := range list[:min(len(list), row)] {
		from := "unknown sender"
		if m.From != nil {
			if from = strings.TrimSpace(m.From.Name); from == "" {
				from = m.From.Email
			}
		}
		subject := m.Subject
		if strings.TrimSpace(subject) == "" {
			subject = "(no subject)"
		}
		ref := strconv.FormatInt(m.Account, 10) + ":" + m.EmailID
		out = append(out, item{kind: "mail", ref: ref, title: subject, detail: "from " + from, link: "/mail?open=" + strconv.FormatInt(m.Account, 10) + ":" + url.QueryEscape(m.EmailID)})
	}
	return out, nil
}

// chats are the chats with unread messages.
func chats(ctx context.Context, d Deps, p tool.Person) ([]item, error) {
	list, err := d.Chats.UnreadChats(ctx, p.ID, row)
	if err != nil {
		return nil, err
	}
	var out []item
	for _, ch := range list {
		unread := "1 unread message"
		if ch.Unread != 1 {
			unread = strconv.FormatInt(ch.Unread, 10) + " unread messages"
		}
		out = append(out, item{kind: "chat", ref: strconv.FormatInt(ch.ID, 10), title: ch.Name, detail: unread, link: "/talk/r/" + strconv.FormatInt(ch.ID, 10)})
	}
	return out, nil
}

// orUntitled is a title, or "(no title)".
func orUntitled(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(no title)"
	}
	return s
}

// oneLine is text on one line, cut to 200 characters (a mail's subject
// is a stranger's words: data for the model, kept short).
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:199]) + "…"
	}
	return s
}
