// Package pim is the Copilot's calendar, contacts and tasks module:
// what is on, who someone is, what is open; and making an event or a
// task once the person says yes. Changing what is there (events,
// invitations, tasks, contacts) is a second module offered on demand
// (actions.go).
//
// Every call goes through pim.Service as the person: the calendars,
// address books and task lists they own and those shared with them,
// with the share's rights (an event or task is only made where they may
// write).
package pim

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	pimsvc "hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// eventLink opens one event in Calendar: its day, with the event open
// (Calendar reads ?event=<calendar>/<uri>/<recurrence id>, the last part
// empty for a whole series or a single event).
func eventLink(day string, calendar int64, uri, recurrence string) string {
	return "/calendar/day/" + day + "?event=" + url.QueryEscape(strconv.FormatInt(calendar, 10)+"/"+uri+"/"+recurrence)
}

// Deps is what the module works with.
type Deps struct {
	PIM *pimsvc.Service
	// Sched is the calendars' scheduling (invitations and answers): the
	// actions say on their card who it will tell, and how (Reach). Nil
	// leaves the actions out.
	Sched *sched.Service
}

const (
	maxEvents = 40
	maxTasks  = 50
)

var access = tool.Access{Area: "pim", Check: "pim.Service as the person: their calendars, address books and task lists and those shared with them"}

// write is the check of the two actions.
var write = tool.Access{Area: "pim", Check: "pim.Service as the person: write permission on the calendar or task list; subscriptions refused"}

type module struct{ Deps }

// Module is the calendar, contacts and tasks tools.
func Module(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "pim", Tools: []*tool.Tool{m.events(), m.contacts(), m.tasks(), m.createEvent(), m.createTask()}}
}

func (m module) events() *tool.Tool {
	return &tool.Tool{
		Name:        "list_events",
		Areas:       tool.Areas{tool.AreaCalendar: tool.Whole},
		Title:       "Look at the calendar",
		Description: "List the person's events between two days (their calendars and those shared with them), optionally only those whose title or place contains words.",
		Params: `{"type":"object","properties":{"from":{"type":"string","description":"First day, 2026-11-30"},"to":{"type":"string","description":"Last day, included"},` +
			`"query":{"type":"string"}},"required":["from","to"]}`,
		Access: access, Cites: []string{"event"}, Parallel: true,
		// Recurring events are expanded over the whole range.
		Timeout: 30 * time.Second, MaxResult: 16000,
		Label: func(a tool.Args) string {
			return "Looking at the calendar from " + a.Str("from") + " to " + a.Str("to")
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			z := c.Person.Location()
			from, ok1 := tool.ParseDay(c.Args.Str("from"), z)
			to, ok2 := tool.ParseDay(c.Args.Str("to"), z)
			if !ok1 || !ok2 || to.Before(from) {
				return tool.Result{}, tool.Refuse("from and to are days like 2026-11-30, to not before from")
			}
			if to.Sub(from) > 400*24*time.Hour {
				return tool.Result{}, tool.Refuse("ask for at most a year at a time")
			}
			cals, err := m.PIM.Collections(ctx, c.Person.PIM, pimsvc.KindCalendar)
			if err != nil {
				return tool.Result{}, err
			}
			names := map[int64]string{}
			var use []pimsvc.Collection
			for _, cal := range cals {
				if !cal.Hidden && cal.Has(pimsvc.CompEvent) {
					use = append(use, cal)
					names[cal.ID] = cal.Name
				}
			}
			views, err := m.PIM.Views(ctx, c.Person.PIM, use, from, to.AddDate(0, 0, 1))
			if err != nil {
				return tool.Result{}, err
			}
			q := strings.ToLower(c.Args.Str("query"))
			sort.SliceStable(views, func(i, j int) bool { return views[i].Start.Before(views[j].Start) })
			var lines []string
			for _, v := range views {
				if q != "" && !strings.Contains(strings.ToLower(v.Title+" "+v.Location), q) {
					continue
				}
				if len(lines) == maxEvents {
					lines = append(lines, "... more; ask for a shorter time")
					break
				}
				when, day := eventWhen(v, z)
				detail := when
				if v.Location != "" {
					detail += " · " + v.Location
				}
				ref := strconv.FormatInt(v.CalendarID, 10) + "/" + v.URI + "/" + v.RecurrenceID
				n, err := c.Sources.Number(ctx, "event", ref, v.Title, eventLink(day, v.CalendarID, v.URI, v.RecurrenceID), detail)
				if err != nil {
					return tool.Result{}, err
				}
				line := fmt.Sprintf("[%d] %s (%s, calendar %s", n, v.Title, when, names[v.CalendarID])
				if v.Location != "" {
					line += ", at " + v.Location
				}
				if v.Organizer != "" {
					line += ", organised by " + v.Organizer
				}
				if v.MyPartStat != "" {
					line += ", your answer " + strings.ToLower(v.MyPartStat)
				}
				// What the actions name it by (change_event and the rest).
				line += fmt.Sprintf("; calendar %d, uri %s", v.CalendarID, v.URI)
				if v.RecurrenceID != "" {
					line += ", recurrence_id " + v.RecurrenceID
				}
				lines = append(lines, line+")")
			}
			if len(lines) == 0 {
				return tool.Result{Text: "No events then.", Note: "no events"}, nil
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(lines), "event")}, nil
		},
	}
}

func (m module) contacts() *tool.Tool {
	return &tool.Tool{
		Name:        "search_contacts",
		Areas:       tool.Areas{tool.AreaCalendar: tool.Whole},
		Title:       "Look up contacts",
		Description: "Find people in the person's address books by name, address, phone or organisation.",
		Params:      `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`,
		Access:      access, Cites: []string{"contact"}, Parallel: true,
		Timeout: 20 * time.Second, MaxResult: 8000,
		Label: func(a tool.Args) string { return "Looking up " + a.Str("query") + " in contacts" },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			q := c.Args.Str("query")
			if q == "" {
				return tool.Result{}, tool.Refuse("query is empty")
			}
			books, err := m.PIM.Collections(ctx, c.Person.PIM, pimsvc.KindAddressBook)
			if err != nil {
				return tool.Result{}, err
			}
			ids := make([]int64, len(books))
			for i, b := range books {
				ids[i] = b.ID
			}
			found, err := m.PIM.Search(ctx, c.Person.PIM, pimsvc.KindAddressBook, pimsvc.CompCard, q, ids, 20)
			if err != nil {
				return tool.Result{}, err
			}
			hit := map[string]bool{}
			for _, o := range found {
				hit[strconv.FormatInt(o.CollectionID, 10)+"/"+o.URI] = true
			}
			all, err := m.PIM.ContactSummaries(ctx, c.Person.PIM, books)
			if err != nil {
				return tool.Result{}, err
			}
			var lines []string
			for _, p := range all {
				ref := strconv.FormatInt(p.Book, 10) + "/" + p.URI
				if !hit[ref] {
					continue
				}
				detail := strings.Join(tool.NonEmpty(p.Email, p.Phone, p.Org), " · ")
				n, err := c.Sources.Number(ctx, "contact", ref, p.FN, "/contacts/c/"+strconv.FormatInt(p.Book, 10)+"/"+url.PathEscape(p.URI), detail)
				if err != nil {
					return tool.Result{}, err
				}
				lines = append(lines, fmt.Sprintf("[%d] %s (%s; book %d, uri %s)", n, p.FN, detail, p.Book, p.URI))
			}
			if len(lines) == 0 {
				return tool.Result{Text: "No contacts match " + strconv.Quote(q) + ".", Note: "nothing found"}, nil
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(lines), "found")}, nil
		},
	}
}

func (m module) tasks() *tool.Tool {
	return &tool.Tool{
		Name:        "list_tasks",
		Areas:       tool.Areas{tool.AreaCalendar: tool.Whole},
		Title:       "Look at tasks",
		Description: "List the person's tasks (open ones unless done is true), soonest due first, optionally only those whose title contains words.",
		Params:      `{"type":"object","properties":{"query":{"type":"string"},"done":{"type":"boolean","description":"Completed tasks instead"}}}`,
		Access:      access, Cites: []string{"task"}, Parallel: true,
		Timeout: 20 * time.Second, MaxResult: 20000,
		Label: func(tool.Args) string { return "Looking at tasks" },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			lists, err := m.PIM.TaskLists(ctx, c.Person.PIM)
			if err != nil {
				return tool.Result{}, err
			}
			names := map[int64]string{}
			for _, l := range lists {
				names[l.ID] = l.Name
			}
			tasks, err := m.PIM.Tasks(ctx, c.Person.PIM, lists)
			if err != nil {
				return tool.Result{}, err
			}
			done, q := c.Args.Bool("done"), strings.ToLower(c.Args.Str("query"))
			var keep []pimsvc.Task
			for _, t := range tasks {
				isDone := t.Status == pimsvc.TaskCompleted || t.Status == "CANCELLED"
				if isDone != done || (q != "" && !strings.Contains(strings.ToLower(t.Summary+" "+t.Description), q)) {
					continue
				}
				keep = append(keep, t)
			}
			// Soonest due first; no due date last.
			sort.SliceStable(keep, func(i, j int) bool {
				a, b := keep[i].Due, keep[j].Due
				return a != "" && (b == "" || a < b)
			})
			var lines []string
			for _, t := range keep {
				if len(lines) == maxTasks {
					lines = append(lines, "... more")
					break
				}
				detail := names[t.List]
				if t.Due != "" {
					detail = "due " + dueText(t.Due, c.Person.Location()) + " · " + detail
				}
				n, err := c.Sources.Number(ctx, "task", strconv.FormatInt(t.List, 10)+"/"+t.URI, t.Summary,
					"/tasks/t/"+strconv.FormatInt(t.List, 10)+"/"+url.PathEscape(t.URI), detail)
				if err != nil {
					return tool.Result{}, err
				}
				line := fmt.Sprintf("[%d] %s (%s", n, t.Summary, detail)
				if t.Priority > 0 {
					line += fmt.Sprintf(", priority %d", t.Priority)
				}
				if t.Description != "" {
					line += "; " + tool.OneLine(t.Description, 200)
				}
				lines = append(lines, line+fmt.Sprintf("; list %d, uri %s)", t.List, t.URI))
			}
			if len(lines) == 0 {
				return tool.Result{Text: "No such tasks.", Note: "none"}, nil
			}
			return tool.Result{Text: strings.Join(lines, "\n"), Note: tool.Count(len(keep), "task")}, nil
		},
	}
}

func (m module) createEvent() *tool.Tool {
	return &tool.Tool{
		Name:        "create_event",
		Areas:       tool.Areas{tool.AreaCalendar: tool.Whole},
		Title:       "Add an event",
		Kind:        tool.Action,
		Description: "Put an event in one of the person's calendars (their default one unless another is named). Invites no one.",
		Params: `{"type":"object","properties":{"title":{"type":"string"},"start":{"type":"string","description":"2026-11-30T14:00 (local time), or 2026-11-30 for all day"},` +
			`"end":{"type":"string","description":"Like start; for all day the last day. Leave out for an hour"},"location":{"type":"string"},"description":{"type":"string"},` +
			`"calendar":{"type":"integer","description":"A calendar id; leave out for the default"}},"required":["title","start"]}`,
		Access: write, Cites: []string{"event"},
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Making the event " + strconv.Quote(a.Str("title")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			z := c.Person.Location()
			title := c.Args.Str("title")
			if title == "" {
				return tool.Proposal{}, tool.Refuse("the event needs a title")
			}
			start, allDay, ok := tool.ParseWhen(c.Args.Str("start"), z)
			if !ok {
				return tool.Proposal{}, tool.Refuse("start is not a time like 2026-11-30T14:00 or a day like 2026-11-30")
			}
			end := start.Add(time.Hour)
			if allDay {
				end = start
			}
			if e := c.Args.Str("end"); e != "" {
				t, endAllDay, ok := tool.ParseWhen(e, z)
				if !ok || endAllDay != allDay || t.Before(start) {
					return tool.Proposal{}, tool.Refuse("end must be like start and not before it")
				}
				end = t
			}
			cal, err := m.eventCalendar(ctx, c.Person, c.Args.Num("calendar"))
			if err != nil {
				return tool.Proposal{}, err
			}
			c.Args["calendar"] = float64(cal.ID)
			// Written back in the form they were read in: the confirmed run
			// makes this proposal again from them, and a day must stay a day.
			form := time.RFC3339
			if allDay {
				form = "2006-01-02"
			}
			c.Args["start"], c.Args["end"] = start.Format(form), end.Format(form)
			fields := []tool.ActionField{{Label: "Title", Value: title}, {Label: "When", Value: whenText(start, end, allDay)}, {Label: "Calendar", Value: cal.Name}}
			if l := c.Args.Str("location"); l != "" {
				fields = append(fields, tool.ActionField{Label: "Where", Value: l})
			}
			if d := c.Args.Str("description"); d != "" {
				fields = append(fields, tool.ActionField{Label: "Notes", Value: tool.Clip(d, 2000)})
			}
			return tool.Proposal{Summary: "Add " + strconv.Quote(title) + " to your calendar", Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			z := c.Person.Location()
			cal, err := m.PIM.Collection(ctx, c.Person.PIM, c.Args.Num("calendar"))
			if err != nil {
				return tool.Result{}, err
			}
			start, allDay, _ := tool.ParseWhen(c.Args.Str("start"), z)
			end, _, _ := tool.ParseWhen(c.Args.Str("end"), z)
			e := pimsvc.Event{Title: c.Args.Str("title"), Location: c.Args.Str("location"), Description: c.Args.Str("description")}
			if allDay {
				e.AllDay, e.Start, e.End = true, start.Format("2006-01-02"), end.AddDate(0, 0, 1).Format("2006-01-02")
			} else {
				e.Start, e.End, e.TimeZone = start.Format("2006-01-02T15:04:05"), end.Format("2006-01-02T15:04:05"), z.String()
			}
			made, err := m.PIM.CreateEvent(ctx, c.Person.PIM, cal, e)
			if err != nil {
				return tool.Result{}, err
			}
			day := start.Format("2006-01-02")
			link := eventLink(day, cal.ID, made.URI, "")
			n, err := c.Sources.Number(ctx, "event", strconv.FormatInt(cal.ID, 10)+"/"+made.URI+"/", made.Title, link, start.Format("2006-01-02 15:04"))
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s is in the calendar %s.", n, made.Title, cal.Name), Note: "event added", Link: link}, nil
		},
	}
}

func (m module) createTask() *tool.Tool {
	return &tool.Tool{
		Name:        "create_task",
		Areas:       tool.Areas{tool.AreaCalendar: tool.Whole},
		Title:       "Add a task",
		Kind:        tool.Action,
		Description: "Add a task to one of the person's task lists (their default list, the Inbox unless they chose another, unless one is named).",
		Params: `{"type":"object","properties":{"title":{"type":"string"},"due":{"type":"string","description":"2026-11-30, or 2026-11-30T17:00 local time"},` +
			`"notes":{"type":"string"},"list":{"type":"integer","description":"A task list id"}},"required":["title"]}`,
		Access: write, Cites: []string{"task"},
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Adding the task " + strconv.Quote(a.Str("title")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			title := c.Args.Str("title")
			if title == "" {
				return tool.Proposal{}, tool.Refuse("the task needs a title")
			}
			list, err := m.taskList(ctx, c.Person, c.Args.Num("list"))
			if err != nil {
				return tool.Proposal{}, err
			}
			c.Args["list"] = float64(list.ID)
			fields := []tool.ActionField{{Label: "Task", Value: title}, {Label: "List", Value: list.Name}}
			if d := c.Args.Str("due"); d != "" {
				t, allDay, ok := tool.ParseWhen(d, c.Person.Location())
				if !ok {
					return tool.Proposal{}, tool.Refuse("due is not a day like 2026-11-30 or a time like 2026-11-30T17:00")
				}
				if allDay {
					c.Args["due"] = t.Format("2006-01-02")
					fields = append(fields, tool.ActionField{Label: "Due", Value: t.Format("Mon 2 Jan 2006")})
				} else {
					c.Args["due"] = t.UTC().Format(time.RFC3339)
					fields = append(fields, tool.ActionField{Label: "Due", Value: t.Format("Mon 2 Jan 2006, 15:04")})
				}
			}
			if n := c.Args.Str("notes"); n != "" {
				fields = append(fields, tool.ActionField{Label: "Notes", Value: tool.Clip(n, 2000)})
			}
			return tool.Proposal{Summary: "Add the task " + strconv.Quote(title), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			list, err := m.PIM.Collection(ctx, c.Person.PIM, c.Args.Num("list"))
			if err != nil {
				return tool.Result{}, err
			}
			title, notes, due := c.Args.Str("title"), c.Args.Str("notes"), c.Args.Str("due")
			e := pimsvc.TaskEdit{Summary: &title}
			if notes != "" {
				e.Description = &notes
			}
			if due != "" {
				e.Due = &due
			}
			t, err := m.PIM.CreateTask(ctx, c.Person.PIM, list, e)
			if err != nil {
				return tool.Result{}, err
			}
			link := "/tasks/t/" + strconv.FormatInt(list.ID, 10) + "/" + url.PathEscape(t.URI)
			n, err := c.Sources.Number(ctx, "task", strconv.FormatInt(list.ID, 10)+"/"+t.URI, t.Summary, link, list.Name)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s is in the list %s.", n, t.Summary, list.Name), Note: "task added", Link: link}, nil
		},
	}
}

// whenText is an event's time on a card: a day or days (end is the last
// day, included), or a start and end time.
func whenText(start, end time.Time, allDay bool) string {
	switch {
	case allDay && end.Equal(start):
		return start.Format("Mon 2 Jan 2006")
	case allDay:
		return start.Format("Mon 2 Jan 2006") + " to " + end.Format("Mon 2 Jan 2006")
	case end.YearDay() != start.YearDay() || end.Year() != start.Year():
		return start.Format("Mon 2 Jan 2006, 15:04") + " to " + end.Format("Mon 2 Jan 2006, 15:04")
	}
	return start.Format("Mon 2 Jan 2006, 15:04") + " to " + end.Format("15:04")
}

// eventWhen is an occurrence's time as text, and its first day.
func eventWhen(v pimsvc.View, z *time.Location) (string, string) {
	if v.AllDay {
		end, _ := time.Parse("2006-01-02", v.EndDay)
		last := end.AddDate(0, 0, -1).Format("2006-01-02")
		if last == v.Day || v.EndDay == "" {
			return v.Day + " (all day)", v.Day
		}
		return v.Day + " to " + last + " (all day)", v.Day
	}
	s, e := v.Start.In(z), v.End.In(z)
	if s.Format("2006-01-02") == e.Format("2006-01-02") {
		return s.Format("2006-01-02 15:04") + "–" + e.Format("15:04"), s.Format("2006-01-02")
	}
	return s.Format("2006-01-02 15:04") + " to " + e.Format("2006-01-02 15:04"), s.Format("2006-01-02")
}

// eventCalendar is the calendar a new event goes in: the one named (if
// the person may write to it) or their default.
func (m module) eventCalendar(ctx context.Context, p tool.Person, id int64) (pimsvc.Collection, error) {
	if id == 0 {
		return m.PIM.DefaultCalendar(ctx, p.PIM)
	}
	c, err := m.PIM.Collection(ctx, p.PIM, id)
	if err != nil {
		return c, err
	}
	if !c.Writable || !c.Has(pimsvc.CompEvent) || c.Kind == pimsvc.KindSubscription {
		return c, tool.Refuse("you cannot add events to " + c.Name)
	}
	return c, nil
}

// taskList is the list a new task goes in: the one named (writable) or
// the person's default list.
func (m module) taskList(ctx context.Context, p tool.Person, id int64) (pimsvc.Collection, error) {
	if id == 0 {
		// None named: the person's default list (their Inbox unless they chose another).
		return m.PIM.DefaultTaskList(ctx, p.PIM)
	}
	lists, err := m.PIM.TaskLists(ctx, p.PIM)
	if err != nil {
		return pimsvc.Collection{}, err
	}
	for _, l := range lists {
		if l.ID == id && l.Writable {
			return l, nil
		}
	}
	return pimsvc.Collection{}, tool.Refuse("you cannot add tasks to that list")
}
