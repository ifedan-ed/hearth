package pim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	pimsvc "hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// The calendar, task and contact actions, offered on demand
// (tool.OnDemand): change or move an event, cancel one, invite people to
// one, answer an invitation, change or complete a task, add or change a
// contact. Each is a proposal showing every field before and after, and
// who will be told (the calendars' scheduling sends invitations, updates,
// cancellations and answers by itself when an event is saved: the card
// says to whom and how, from sched.Reach); nothing changes before the
// person's yes. Every write goes through pim.Service as the person, with
// the version the proposal was made from (If-Match), so a change made
// meanwhile by someone else is refused, never written over.

// Actions is the calendar, task and contact actions module.
func Actions(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "pim_actions",
		Tools: []*tool.Tool{m.changeEvent(), m.cancelEvent(), m.invite(), m.answer(), m.changeTask(), m.completeTask(), m.saveContact()},
		OnDemand: &tool.OnDemand{Summary: "change, cancel, invite to, answer events; change, complete tasks; save contacts",
			Hints: []string{"move", "reschedule", "postpone", "cancel", "invite", "accept", "decline", "complete"}}}
}

// on: the actions need scheduling, which says who a change tells.
func (m module) on() bool { return m.PIM != nil && m.Sched != nil }

var (
	eventWrite = tool.Access{Area: "pim", Check: "pim.Service as the person: write permission on the calendar, subscriptions refused; only the organizer changes an event others are invited to; written only over the version shown (If-Match)"}
	taskWrite  = tool.Access{Area: "pim", Check: "pim.Service as the person: write permission on the task list; written only over the version shown (If-Match)"}
	cardWrite  = tool.Access{Area: "pim", Check: "pim.Service as the person: write permission on the address book; written only over the version shown (If-Match)"}
)

// none is how an empty value shows on a card.
func none(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

// beforeAfter is a card's line for a value that changes.
func beforeAfter(label, before, after string) tool.ActionField {
	return tool.ActionField{Label: label, Value: none(before) + "\n→ " + none(after)}
}

// changedSince refuses a confirmed change when the item is no longer
// the version the proposal was made from (the first proposal records
// its etag in the arguments), so the person never confirms one change
// and gets another.
func changedSince(c *tool.Call, etag, what string) error {
	if seen := c.Args.Str("etag"); seen != "" && seen != etag {
		return tool.Refuse(what + " changed after this was proposed; look at it again and propose the change anew")
	}
	c.Args["etag"] = etag
	return nil
}

// conflict turns the service's If-Match refusal into words for the model.
func conflict(err error, what string) error {
	if errors.Is(err, pimsvc.ErrPrecondition) {
		return tool.Refuse(what + " changed while waiting; look at it again and propose the change anew")
	}
	return err
}

// Events.

// writableCalendar is a calendar of events the person may change.
func (m module) writableCalendar(ctx context.Context, p tool.Person, id int64) (pimsvc.Collection, error) {
	if id == 0 {
		return pimsvc.Collection{}, tool.Refuse("calendar names no calendar (the id from list_events)")
	}
	c, err := m.PIM.Collection(ctx, p.PIM, id)
	if err != nil {
		return c, err
	}
	if !c.Has(pimsvc.CompEvent) {
		return c, tool.Refuse(c.Name + " holds no events")
	}
	if !c.Writable || c.Kind == pimsvc.KindSubscription {
		return c, tool.Refuse("you may only read the calendar " + c.Name)
	}
	return c, nil
}

// event is one event (or occurrence) of a calendar the person may
// change, with the checks every event action makes: it is theirs to see
// in full (another's private event shows only as busy and is never
// written back), and it is the version the proposal was made from.
func (m module) event(ctx context.Context, c *tool.Call, rid string) (pimsvc.Collection, pimsvc.Event, error) {
	coll, err := m.writableCalendar(ctx, c.Person, c.Args.Num("calendar"))
	if err != nil {
		return coll, pimsvc.Event{}, err
	}
	uri := c.Args.Str("uri")
	if uri == "" {
		return coll, pimsvc.Event{}, tool.Refuse("uri names no event (the uri from list_events)")
	}
	e, err := m.PIM.GetEvent(ctx, c.Person.PIM, coll, uri, rid)
	if err != nil {
		return coll, e, err
	}
	if !coll.Owned && (e.Class == "PRIVATE" || e.Class == "CONFIDENTIAL") {
		return coll, e, tool.Refuse("this event is private; only the calendar's owner can change it")
	}
	return coll, e, changedSince(c, e.ETag, strconv.Quote(e.Title))
}

// organizedByOther is the organizer of an event others are invited to,
// when it is not the person (with their own mailbox's address, Addressed):
// only they may change it.
func organizedByOther(e pimsvc.Event, me pimsvc.User) string {
	if e.Organizer == nil || len(e.Attendees) == 0 || me.Is(e.Organizer.Email) {
		return ""
	}
	return who(*e.Organizer)
}

// scheduler is who scheduling acts as on a calendar: its owner, also when
// another person with write access makes the change.
func (m module) scheduler(ctx context.Context, me pimsvc.User, coll pimsvc.Collection) (pimsvc.User, error) {
	if coll.Owned {
		return m.PIM.Addressed(ctx, me), nil
	}
	owner, _, err := m.PIM.Owner(ctx, coll.ID)
	return owner, err
}

// who is a person of an event by name and address.
func who(a pimsvc.Attendee) string {
	if a.Name != "" && !strings.EqualFold(a.Name, a.Email) {
		return a.Name + " <" + a.Email + ">"
	}
	return a.Email
}

// span is an event's start and end in the person's zone; for an all-day
// event the end is the day after the last.
func span(e pimsvc.Event, z *time.Location) (time.Time, time.Time) {
	if e.AllDay {
		s, _ := time.ParseInLocation("2006-01-02", e.Start, z)
		en, _ := time.ParseInLocation("2006-01-02", e.End, z)
		if !en.After(s) {
			en = s.AddDate(0, 0, 1)
		}
		return s, en
	}
	at := func(v, zone string) time.Time {
		loc := pimsvc.LoadZone(zone)
		if loc == nil {
			loc = z // floating: the same wall time wherever one is
		}
		t, _ := time.ParseInLocation("2006-01-02T15:04:05", v, loc)
		return t.In(z)
	}
	endZone := e.TimeZone
	if e.EndTimeZone != "" {
		endZone = e.EndTimeZone
	}
	return at(e.Start, e.TimeZone), at(e.End, endZone)
}

// eventWhenText is an event's time on a card.
func eventWhenText(e pimsvc.Event, z *time.Location) string {
	s, en := span(e, z)
	if e.AllDay {
		return whenText(s, en.AddDate(0, 0, -1), true)
	}
	return whenText(s, en, false)
}

// setSpan writes new times into an event as the web calendar does: a
// day ("2006-01-02", end the day after the last) or a wall time in the
// person's zone.
func setSpan(e *pimsvc.Event, start, end time.Time, allDay bool, z *time.Location) {
	e.AllDay, e.EndTimeZone = allDay, ""
	if allDay {
		e.Start, e.End, e.TimeZone = start.Format("2006-01-02"), end.Format("2006-01-02"), ""
		return
	}
	e.Start, e.End, e.TimeZone = start.In(z).Format("2006-01-02T15:04:05"), end.In(z).Format("2006-01-02T15:04:05"), z.String()
}

// told lists who scheduling tells of a change, and how (sched.Reach):
// in Hearth, by mail, or (refused before anything is sent when must is
// set) not at all.
func (m module) told(ctx context.Context, people []pimsvc.Attendee, me pimsvc.User, must bool) (string, error) {
	var lines []string
	for _, a := range people {
		if me.Is(a.Email) {
			continue
		}
		switch m.Sched.Reach(ctx, me, a.Email) {
		case sched.ReachHere:
			lines = append(lines, who(a)+": in Hearth (their calendar and a notification)")
		case sched.ReachMail:
			lines = append(lines, who(a)+": by mail, with the event to answer from their calendar")
		default:
			if must {
				return "", tool.Refuse(a.Email + " cannot be reached: there is no account here with that address and this server sends no mail")
			}
			lines = append(lines, who(a)+": not told (no account here, and this server sends no mail)")
		}
	}
	return strings.Join(lines, "\n"), nil
}

// eventPlan is a change of an event, worked out the same way for the
// card and the run.
type eventPlan struct {
	coll   pimsvc.Collection
	shown  pimsvc.Event // as the person sees it (the occurrence named)
	next   pimsvc.Event // what is saved
	scope  string
	rid    string // passed to UpdateEvent
	fields []tool.ActionField
}

func (m module) changeEvent() *tool.Tool {
	return &tool.Tool{
		Name:  "change_event",
		Areas: tool.Areas{tool.AreaCalendar: tool.Whole},
		Title: "Change an event",
		Kind:  tool.Action,
		Description: "Change or move an event of the person's (calendar, uri and recurrence_id from list_events): only the fields given change; " +
			"\"\" clears location or description. start alone moves it keeping its length. For one occurrence of a series give recurrence_id and scope this. " +
			"People invited are told by the calendar.",
		Params: `{"type":"object","properties":{"calendar":{"type":"integer"},"uri":{"type":"string"},"recurrence_id":{"type":"string"},` +
			`"scope":{"type":"string","enum":["all","this"]},"title":{"type":"string"},"start":{"type":"string","description":"2026-11-30T14:00 (local time), or 2026-11-30 for all day"},` +
			`"end":{"type":"string","description":"Like start; for all day the last day"},"location":{"type":"string"},"description":{"type":"string"}},"required":["calendar","uri"]}`,
		Access: eventWrite, Needs: m.on, Cites: []string{"event"},
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(tool.Args) string { return "Changing the event" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			p, err := m.planChange(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Change " + strconv.Quote(p.shown.Title), Fields: p.fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p, err := m.planChange(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			saved, err := m.PIM.UpdateEvent(ctx, c.Person.PIM, p.coll, p.shown.URI, p.shown.ETag, p.scope, p.rid, p.next)
			if err != nil {
				return tool.Result{}, conflict(err, strconv.Quote(p.shown.Title))
			}
			day, _ := span(saved, c.Person.Location())
			link := eventLink(day.Format("2006-01-02"), p.coll.ID, p.shown.URI, p.rid)
			return tool.Result{Text: fmt.Sprintf("Done: %s is now %s.", strconv.Quote(saved.Title), eventWhenText(saved, c.Person.Location())), Note: "event changed", Link: link}, nil
		},
	}
}

// planChange works out an event's change: what is saved, through which
// scope, and the card's lines before and after.
func (m module) planChange(ctx context.Context, c *tool.Call) (eventPlan, error) {
	z, me := c.Person.Location(), m.PIM.Addressed(ctx, c.Person.PIM)
	rid, scope := c.Args.Str("recurrence_id"), c.Args.Str("scope")
	switch scope {
	case "":
		scope = pimsvc.ScopeAll
	case pimsvc.ScopeAll, pimsvc.ScopeThis:
	default:
		return eventPlan{}, tool.Refuse("scope is all or this")
	}
	if scope == pimsvc.ScopeThis && rid == "" {
		return eventPlan{}, tool.Refuse("scope this needs the occurrence's recurrence_id")
	}
	coll, shown, err := m.event(ctx, c, rid)
	if err != nil {
		return eventPlan{}, err
	}
	if org := organizedByOther(shown, me); org != "" {
		return eventPlan{}, tool.Refuse("you are invited to this event by " + org + "; only they can change it (answer it with answer_invitation)")
	}
	p := eventPlan{coll: coll, shown: shown, scope: scope, next: shown}
	if scope == pimsvc.ScopeThis {
		p.rid = rid
	} else if rid != "" {
		// The whole series: its own fields, not one occurrence's (an
		// override's would lose the series' rule).
		if p.next, err = m.PIM.GetEvent(ctx, me, coll, shown.URI, ""); err != nil {
			return eventPlan{}, err
		}
	}
	p.fields = []tool.ActionField{{Label: "Event", Value: shown.Title}, {Label: "Calendar", Value: coll.Name}}
	changed := false
	if _, ok := c.Args["title"]; ok {
		t := c.Args.Str("title")
		if t == "" {
			return eventPlan{}, tool.Refuse("an event needs a title")
		}
		if t != shown.Title {
			p.next.Title, changed = t, true
			p.fields = append(p.fields, beforeAfter("Title", shown.Title, t))
		}
	}
	_, hasStart := c.Args["start"]
	_, hasEnd := c.Args["end"]
	if hasStart || hasEnd {
		s0, e0 := span(shown, z)
		start, end, allDay := s0, e0, shown.AllDay
		if hasStart {
			t, ad, ok := tool.ParseWhen(c.Args.Str("start"), z)
			if !ok {
				return eventPlan{}, tool.Refuse("start is not a time like 2026-11-30T14:00 or a day like 2026-11-30")
			}
			switch {
			case ad != shown.AllDay && !hasEnd:
				// From all day to a time or back: an hour, or the one day.
				end = t.Add(time.Hour)
				if ad {
					end = t.AddDate(0, 0, 1)
				}
			case ad:
				// As many days as before, whatever the clocks do in them.
				end = t.AddDate(0, 0, int(math.Round(e0.Sub(s0).Hours()/24)))
			default:
				end = t.Add(e0.Sub(s0))
			}
			start, allDay = t, ad
		}
		if hasEnd {
			t, ad, ok := tool.ParseWhen(c.Args.Str("end"), z)
			if !ok || ad != allDay {
				return eventPlan{}, tool.Refuse("end must be like start (a day, or a time)")
			}
			if ad {
				t = t.AddDate(0, 0, 1) // the last day, included
			}
			end = t
		}
		if end.Before(start) || (allDay && !end.After(start)) {
			return eventPlan{}, tool.Refuse("the event would end before it starts")
		}
		if !start.Equal(s0) || !end.Equal(e0) || allDay != shown.AllDay {
			setSpan(&p.next, start, end, allDay, z)
			if scope == pimsvc.ScopeAll && rid != "" {
				// New times of one occurrence move the whole series by as
				// much (UpdateEvent's rebase).
				p.rid = rid
			}
			p.fields = append(p.fields, beforeAfter("When", eventWhenText(shown, z), eventWhenText(p.next, z)))
			changed = true
		}
	}
	for _, f := range []struct{ arg, label string }{{"location", "Where"}, {"description", "Notes"}} {
		if _, ok := c.Args[f.arg]; !ok {
			continue
		}
		now := c.Args.Str(f.arg)
		was := shown.Location
		if f.arg == "description" {
			was = shown.Description
		}
		if now == was {
			continue
		}
		if f.arg == "location" {
			p.next.Location = now
		} else {
			p.next.Description = now
		}
		p.fields = append(p.fields, beforeAfter(f.label, tool.Clip(was, 2000), tool.Clip(now, 2000)))
		changed = true
	}
	if !changed {
		return eventPlan{}, tool.Refuse("the change changes nothing")
	}
	if shown.RRule != "" || rid != "" {
		applies := "every occurrence of the series"
		if scope == pimsvc.ScopeThis {
			applies = "this occurrence only (" + eventWhenText(shown, z) + ")"
		} else if p.rid != "" {
			applies += ", moved by as much as this one"
		}
		p.fields = append(p.fields, tool.ActionField{Label: "Applies to", Value: applies})
	}
	told, err := m.told(ctx, shown.Attendees, me, false)
	if err != nil {
		return eventPlan{}, err
	}
	if told != "" {
		p.fields = append(p.fields, tool.ActionField{Label: "Told of the change", Value: told})
	}
	c.Args["calendar"], c.Args["uri"], c.Args["scope"] = float64(coll.ID), shown.URI, scope
	return p, nil
}

func (m module) cancelEvent() *tool.Tool {
	return &tool.Tool{
		Name:  "cancel_event",
		Areas: tool.Areas{tool.AreaCalendar: tool.Whole},
		Title: "Cancel an event",
		Kind:  tool.Action,
		Description: "Cancel (delete) an event of the person's (calendar, uri, recurrence_id from list_events); scope this cancels one occurrence of a series. " +
			"People invited are told; an invitation the person cancels declines it.",
		Params: `{"type":"object","properties":{"calendar":{"type":"integer"},"uri":{"type":"string"},"recurrence_id":{"type":"string"},` +
			`"scope":{"type":"string","enum":["all","this"]}},"required":["calendar","uri"]}`,
		Access: eventWrite, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(tool.Args) string { return "Cancelling the event" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			_, e, scope, fields, err := m.planCancel(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			what := "Cancel " + strconv.Quote(e.Title)
			if scope == pimsvc.ScopeThis {
				what += " on " + eventWhenText(e, c.Person.Location())
			}
			return tool.Proposal{Summary: what, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			coll, e, scope, _, err := m.planCancel(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			rid := ""
			if scope == pimsvc.ScopeThis {
				rid = e.RecurrenceID
			}
			if err := m.PIM.DeleteEvent(ctx, c.Person.PIM, coll, e.URI, e.ETag, scope, rid); err != nil {
				return tool.Result{}, conflict(err, strconv.Quote(e.Title))
			}
			return tool.Result{Text: "Done: " + strconv.Quote(e.Title) + " is cancelled.", Note: "event cancelled"}, nil
		},
	}
}

// planCancel is the event a cancellation removes, its scope and its card,
// which says what scheduling then does for the calendar's owner.
func (m module) planCancel(ctx context.Context, c *tool.Call) (pimsvc.Collection, pimsvc.Event, string, []tool.ActionField, error) {
	z := c.Person.Location()
	rid, scope := c.Args.Str("recurrence_id"), c.Args.Str("scope")
	switch {
	case scope == "" || scope == pimsvc.ScopeAll:
		scope, rid = pimsvc.ScopeAll, ""
	case scope == pimsvc.ScopeThis && rid != "":
	default:
		return pimsvc.Collection{}, pimsvc.Event{}, "", nil, tool.Refuse("scope is all, or this with the occurrence's recurrence_id")
	}
	coll, e, err := m.event(ctx, c, rid)
	if err != nil {
		return coll, e, "", nil, err
	}
	when := eventWhenText(e, z)
	if scope == pimsvc.ScopeAll && e.RRule != "" {
		when = "every occurrence, from " + when
	}
	fields := []tool.ActionField{{Label: "Event", Value: e.Title}, {Label: "When", Value: when}, {Label: "Calendar", Value: coll.Name}}
	me, err := m.scheduler(ctx, c.Person.PIM, coll)
	if err != nil {
		return coll, e, "", nil, err
	}
	if org := organizedByOther(e, me); org != "" {
		// An attendee's copy: deleting it declines (sched.attendeeChanged).
		told, err := m.told(ctx, []pimsvc.Attendee{*e.Organizer}, me, false)
		if err != nil {
			return coll, e, "", nil, err
		}
		label, whose := "Your invitation", "your"
		if !coll.Owned {
			label, whose = "Invitation of "+coll.OwnerName, "their"
		}
		fields = append(fields, tool.ActionField{Label: label, Value: "removed from " + whose + " calendar and declined; told: " + told})
	} else if told, err := m.told(ctx, e.Attendees, me, false); err != nil {
		return coll, e, "", nil, err
	} else if told != "" {
		fields = append(fields, tool.ActionField{Label: "Told it is cancelled", Value: told})
	}
	c.Args["scope"] = scope
	return coll, e, scope, fields, nil
}

func (m module) invite() *tool.Tool {
	return &tool.Tool{
		Name:  "invite_people",
		Areas: tool.Areas{tool.AreaCalendar: tool.Whole},
		Title: "Invite people to an event",
		Kind:  tool.Action,
		Description: "Invite people to an event of the person's (calendar and uri from list_events) by their email addresses (search_contacts finds them). " +
			"The calendar sends the invitations; the person becomes the organizer.",
		Params: `{"type":"object","properties":{"calendar":{"type":"integer"},"uri":{"type":"string"},` +
			`"people":{"type":"array","items":{"type":"string"},"description":"Addresses, or Name <address>"}},"required":["calendar","uri","people"]}`,
		Access: eventWrite, Needs: m.on,
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Inviting " + tool.Count(len(a.Strs("people")), "person") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			_, e, added, fields, err := m.planInvite(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: fmt.Sprintf("Invite %s to %s", tool.Count(len(added), "person"), strconv.Quote(e.Title)), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			coll, e, added, _, err := m.planInvite(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			next := e
			next.Attendees = append(slices.Clone(e.Attendees), added...)
			if _, err := m.PIM.UpdateEvent(ctx, c.Person.PIM, coll, e.URI, e.ETag, pimsvc.ScopeAll, "", next); err != nil {
				return tool.Result{}, conflict(err, strconv.Quote(e.Title))
			}
			names := make([]string, len(added))
			for i, a := range added {
				names[i] = a.Email
			}
			return tool.Result{Text: "Done: invited " + strings.Join(names, ", ") + " to " + strconv.Quote(e.Title) + ".", Note: "invited"}, nil
		},
	}
}

// planInvite is an invitation: the event (the series), the people added
// and the card, which says how each is told and that those already
// invited hear of the change.
func (m module) planInvite(ctx context.Context, c *tool.Call) (pimsvc.Collection, pimsvc.Event, []pimsvc.Attendee, []tool.ActionField, error) {
	me := m.PIM.Addressed(ctx, c.Person.PIM)
	fail := func(err error) (pimsvc.Collection, pimsvc.Event, []pimsvc.Attendee, []tool.ActionField, error) {
		return pimsvc.Collection{}, pimsvc.Event{}, nil, nil, err
	}
	if me.OrganizerAddress() == "" {
		return fail(tool.Refuse("your account has no email address, which invitations are sent from; set one in Settings"))
	}
	coll, e, err := m.event(ctx, c, "")
	if err != nil {
		return fail(err)
	}
	if org := organizedByOther(e, me); org != "" {
		return fail(tool.Refuse("you are invited to this event by " + org + "; only they can invite others"))
	}
	have := map[string]bool{}
	for _, a := range e.Attendees {
		have[strings.ToLower(a.Email)] = true
	}
	var added []pimsvc.Attendee
	var clean []any
	for _, s := range c.Args.Strs("people") {
		a, err := mail.ParseAddress(s)
		if err != nil {
			return fail(tool.Refuse(strconv.Quote(s) + " is not an email address; search_contacts finds people's addresses"))
		}
		if me.Is(a.Address) || have[strings.ToLower(a.Address)] {
			continue
		}
		have[strings.ToLower(a.Address)] = true
		added = append(added, pimsvc.Attendee{Email: a.Address, Name: a.Name})
		clean = append(clean, a.String())
	}
	if len(added) == 0 {
		return fail(tool.Refuse("everyone named is invited already"))
	}
	invited, err := m.told(ctx, added, me, true)
	if err != nil {
		return fail(err)
	}
	when := eventWhenText(e, c.Person.Location())
	if e.RRule != "" {
		when = "every occurrence, from " + when
	}
	organizer := "you (" + me.OrganizerAddress() + ")"
	if !coll.Owned {
		owner, err := m.scheduler(ctx, me, coll)
		if err != nil {
			return fail(err)
		}
		organizer = coll.OwnerName + " (" + owner.OrganizerAddress() + ")"
	}
	fields := []tool.ActionField{{Label: "Event", Value: e.Title}, {Label: "When", Value: when}, {Label: "Invited now", Value: invited},
		{Label: "Organizer", Value: organizer}}
	if others, err := m.told(ctx, e.Attendees, me, false); err != nil {
		return fail(err)
	} else if others != "" {
		fields = append(fields, tool.ActionField{Label: "Already invited, told of the change", Value: others})
	}
	c.Args["people"] = clean
	return coll, e, added, fields, nil
}

// answers are an invitation's answers as the model names them.
var answers = map[string]string{"accept": "ACCEPTED", "accepted": "ACCEPTED", "decline": "DECLINED", "declined": "DECLINED",
	"tentative": "TENTATIVE", "maybe": "TENTATIVE"}

func (m module) answer() *tool.Tool {
	return &tool.Tool{
		Name:  "answer_invitation",
		Areas: tool.Areas{tool.AreaCalendar: tool.Whole},
		Title: "Answer an invitation",
		Kind:  tool.Action,
		Description: "Accept, decline or tentatively accept an invitation in the person's calendar (calendar, uri, recurrence_id from list_events; " +
			"recurrence_id answers one occurrence). The organizer is told.",
		Params: `{"type":"object","properties":{"calendar":{"type":"integer"},"uri":{"type":"string"},"recurrence_id":{"type":"string"},` +
			`"answer":{"type":"string","enum":["accepted","declined","tentative"]}},"required":["calendar","uri","answer"]}`,
		Access:  tool.Access{Area: "pim", Check: "pim.Service as the person: their own answer on an event of a calendar they may write to, as an attendee by their address; If-Match on the version shown"},
		Needs:   m.on,
		Timeout: 30 * time.Second, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Answering " + strings.ToLower(a.Str("answer")) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			_, e, ans, fields, err := m.planAnswer(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: answerWords(ans) + " " + strconv.Quote(e.Title), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			coll, e, ans, _, err := m.planAnswer(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			if _, err := m.PIM.Respond(ctx, c.Person.PIM, coll, e.URI, e.ETag, c.Args.Str("recurrence_id"), ans); err != nil {
				return tool.Result{}, conflict(err, strconv.Quote(e.Title))
			}
			return tool.Result{Text: "Done: answered " + strings.ToLower(ans) + " to " + strconv.Quote(e.Title) + ".", Note: strings.ToLower(ans)}, nil
		},
	}
}

// answerWords is an answer as a card's summary starts.
func answerWords(ans string) string {
	switch ans {
	case "ACCEPTED":
		return "Accept"
	case "DECLINED":
		return "Decline"
	}
	return "Tentatively accept"
}

// planAnswer is an answer to an invitation: the person must be among
// the attendees by their own address.
func (m module) planAnswer(ctx context.Context, c *tool.Call) (pimsvc.Collection, pimsvc.Event, string, []tool.ActionField, error) {
	me := m.PIM.Addressed(ctx, c.Person.PIM)
	ans, ok := answers[strings.ToLower(c.Args.Str("answer"))]
	if !ok {
		return pimsvc.Collection{}, pimsvc.Event{}, "", nil, tool.Refuse("answer is accepted, declined or tentative")
	}
	coll, e, err := m.event(ctx, c, c.Args.Str("recurrence_id"))
	if err != nil {
		return coll, e, "", nil, err
	}
	i := slices.IndexFunc(e.Attendees, func(a pimsvc.Attendee) bool { return me.Is(a.Email) })
	if i < 0 || e.Organizer == nil {
		return coll, e, "", nil, tool.Refuse("you are not invited to " + strconv.Quote(e.Title) + " by your address")
	}
	now := e.Attendees[i].PartStat
	if now == "" {
		now = "NEEDS-ACTION"
	}
	if now == ans {
		return coll, e, "", nil, tool.Refuse("that is your answer already")
	}
	told, err := m.told(ctx, []pimsvc.Attendee{*e.Organizer}, me, false)
	if err != nil {
		return coll, e, "", nil, err
	}
	fields := []tool.ActionField{{Label: "Event", Value: e.Title}, {Label: "When", Value: eventWhenText(e, c.Person.Location())},
		beforeAfter("Your answer", strings.ToLower(now), strings.ToLower(ans)), {Label: "Organizer told", Value: told}}
	c.Args["answer"] = strings.ToLower(ans)
	return coll, e, ans, fields, nil
}

// Tasks.

// task is a task of a list the person may change, as the proposal saw it.
func (m module) task(ctx context.Context, c *tool.Call) (pimsvc.Collection, pimsvc.Task, error) {
	id, uri := c.Args.Num("list"), c.Args.Str("uri")
	if id == 0 || uri == "" {
		return pimsvc.Collection{}, pimsvc.Task{}, tool.Refuse("list and uri name the task (from list_tasks)")
	}
	lists, err := m.PIM.TaskLists(ctx, c.Person.PIM)
	if err != nil {
		return pimsvc.Collection{}, pimsvc.Task{}, err
	}
	i := slices.IndexFunc(lists, func(l pimsvc.Collection) bool { return l.ID == id })
	if i < 0 {
		return pimsvc.Collection{}, pimsvc.Task{}, tool.Refuse("there is no such task list of yours")
	}
	list := lists[i]
	if !list.Writable || list.Kind == pimsvc.KindSubscription {
		return list, pimsvc.Task{}, tool.Refuse("you may only read the list " + list.Name)
	}
	t, err := m.PIM.Task(ctx, c.Person.PIM, list, uri)
	if err != nil {
		return list, t, err
	}
	return list, t, changedSince(c, t.ETag, strconv.Quote(t.Summary))
}

// dueText is a task's due day or time on a card.
func dueText(due string, z *time.Location) string {
	if due == "" {
		return ""
	}
	if d, err := time.Parse("2006-01-02", due); err == nil {
		return d.Format("Mon 2 Jan 2006")
	}
	if t, err := time.Parse(time.RFC3339, due); err == nil {
		return t.In(z).Format("Mon 2 Jan 2006, 15:04")
	}
	return due
}

func (m module) changeTask() *tool.Tool {
	return &tool.Tool{
		Name:        "change_task",
		Areas:       tool.Areas{tool.AreaCalendar: tool.Whole},
		Title:       "Change a task",
		Kind:        tool.Action,
		Description: "Change a task of the person's (list and uri from list_tasks): only the fields given change; due \"\" removes the due date. priority 1 (highest) to 9, 0 none.",
		Params: `{"type":"object","properties":{"list":{"type":"integer"},"uri":{"type":"string"},"title":{"type":"string"},` +
			`"due":{"type":"string","description":"2026-11-30, or 2026-11-30T17:00 local time"},"notes":{"type":"string"},"priority":{"type":"integer"}},"required":["list","uri"]}`,
		Access: taskWrite, Needs: m.on,
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(tool.Args) string { return "Changing the task" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			_, t, _, fields, err := m.planTask(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			return tool.Proposal{Summary: "Change the task " + strconv.Quote(t.Summary), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			list, t, edit, _, err := m.planTask(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			saved, err := m.PIM.UpdateTask(ctx, c.Person.PIM, list, t.URI, t.ETag, edit)
			if err != nil {
				return tool.Result{}, conflict(err, strconv.Quote(t.Summary))
			}
			return tool.Result{Text: "Done: changed the task " + strconv.Quote(saved.Summary) + ".", Note: "task changed",
				Link: "/tasks/t/" + strconv.FormatInt(list.ID, 10) + "/" + saved.URI}, nil
		},
	}
}

// planTask is a task's change: the edit (only what changes) and the
// card's lines before and after.
func (m module) planTask(ctx context.Context, c *tool.Call) (pimsvc.Collection, pimsvc.Task, pimsvc.TaskEdit, []tool.ActionField, error) {
	z := c.Person.Location()
	list, t, err := m.task(ctx, c)
	if err != nil {
		return list, t, pimsvc.TaskEdit{}, nil, err
	}
	var e pimsvc.TaskEdit
	fields := []tool.ActionField{{Label: "Task", Value: t.Summary}, {Label: "List", Value: list.Name}}
	if _, ok := c.Args["title"]; ok {
		v := c.Args.Str("title")
		if v == "" {
			return list, t, e, nil, tool.Refuse("a task needs a title")
		}
		if v != t.Summary {
			e.Summary = &v
			fields = append(fields, beforeAfter("Title", t.Summary, v))
		}
	}
	if _, ok := c.Args["due"]; ok {
		v := c.Args.Str("due")
		if v != "" {
			at, allDay, ok := tool.ParseWhen(v, z)
			if !ok {
				return list, t, e, nil, tool.Refuse("due is not a day like 2026-11-30 or a time like 2026-11-30T17:00")
			}
			if allDay {
				v = at.Format("2006-01-02")
			} else {
				v = at.UTC().Format(time.RFC3339)
			}
		}
		if dueText(v, z) != dueText(t.Due, z) {
			e.Due = &v
			fields = append(fields, beforeAfter("Due", dueText(t.Due, z), dueText(v, z)))
		}
	}
	if _, ok := c.Args["notes"]; ok {
		if v := c.Args.Raw("notes"); v != t.Description {
			e.Description = &v
			fields = append(fields, beforeAfter("Notes", tool.Clip(t.Description, 2000), tool.Clip(v, 2000)))
		}
	}
	if _, ok := c.Args["priority"]; ok {
		v := int(c.Args.Num("priority"))
		if v < 0 || v > 9 {
			return list, t, e, nil, tool.Refuse("priority is 1 (highest) to 9, or 0 for none")
		}
		if v != t.Priority {
			e.Priority = &v
			fields = append(fields, beforeAfter("Priority", priorityText(t.Priority), priorityText(v)))
		}
	}
	if len(fields) == 2 {
		return list, t, e, nil, tool.Refuse("the change changes nothing")
	}
	return list, t, e, fields, nil
}

func priorityText(p int) string {
	if p == 0 {
		return ""
	}
	return strconv.Itoa(p)
}

func (m module) completeTask() *tool.Tool {
	return &tool.Tool{
		Name:        "complete_task",
		Areas:       tool.Areas{tool.AreaCalendar: tool.Whole},
		Title:       "Complete a task",
		Kind:        tool.Action,
		Description: "Mark a task of the person's done (list and uri from list_tasks), or open again with done false. A repeating task moves to its next date.",
		Params:      `{"type":"object","properties":{"list":{"type":"integer"},"uri":{"type":"string"},"done":{"type":"boolean"}},"required":["list","uri"]}`,
		Access:      taskWrite, Needs: m.on,
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(tool.Args) string { return "Completing the task" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			_, t, done, fields, err := m.planComplete(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			verb := "Complete "
			if !done {
				verb = "Open again "
			}
			return tool.Proposal{Summary: verb + strconv.Quote(t.Summary), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			list, t, done, _, err := m.planComplete(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			if _, err := m.PIM.CompleteTask(ctx, c.Person.PIM, list, t.URI, t.ETag, done, false); err != nil {
				return tool.Result{}, conflict(err, strconv.Quote(t.Summary))
			}
			word := "done"
			if !done {
				word = "open again"
			}
			return tool.Result{Text: "Done: " + strconv.Quote(t.Summary) + " is " + word + ".", Note: word}, nil
		},
	}
}

// planComplete is a task to mark done or open again, and its card.
func (m module) planComplete(ctx context.Context, c *tool.Call) (pimsvc.Collection, pimsvc.Task, bool, []tool.ActionField, error) {
	done := true
	if _, ok := c.Args["done"]; ok {
		done = c.Args.Bool("done")
	}
	list, t, err := m.task(ctx, c)
	if err != nil {
		return list, t, done, nil, err
	}
	isDone := t.Status == pimsvc.TaskCompleted
	if isDone == done && t.RRule == "" {
		return list, t, done, nil, tool.Refuse("it is that way already")
	}
	state := map[bool]string{true: "done", false: "open"}
	fields := []tool.ActionField{{Label: "Task", Value: t.Summary}, {Label: "List", Value: list.Name}, beforeAfter("State", state[isDone], state[done])}
	if done && t.RRule != "" {
		fields[2] = tool.ActionField{Label: "State", Value: "it repeats: this time is done and it moves to its next date (" + dueText(t.Due, c.Person.Location()) + " now)"}
	}
	c.Args["done"] = done
	return list, t, done, fields, nil
}

// Contacts.

// contactFields are the contact fields the Copilot sets, in the card's
// order: what a person usually asks to add or correct.
var contactFields = []struct{ arg, label string }{
	{"name", "Name"}, {"given", "Given name"}, {"family", "Family name"}, {"emails", "Email"}, {"phones", "Phone"},
	{"org", "Organisation"}, {"title", "Job title"}, {"birthday", "Birthday"}, {"note", "Note"},
}

// contactValue is one of contactFields' values of a contact, as text.
func contactValue(p pimsvc.Contact, arg string) string {
	typed := func(ts []pimsvc.Typed) string {
		v := make([]string, len(ts))
		for i, t := range ts {
			v[i] = t.Value
		}
		return strings.Join(v, ", ")
	}
	switch arg {
	case "name":
		return p.FN
	case "given":
		return p.Name.Given
	case "family":
		return p.Name.Family
	case "emails":
		return typed(p.Emails)
	case "phones":
		return typed(p.Phones)
	case "org":
		return p.Org
	case "title":
		return p.Title
	case "birthday":
		return p.Birthday
	}
	return p.Note
}

// retyped are a list's new values, keeping the type of each value that
// was there (work, home), "other" for the new ones.
func retyped(old []pimsvc.Typed, values []string) []pimsvc.Typed {
	out := make([]pimsvc.Typed, 0, len(values))
	for _, v := range values {
		typ := "other"
		if i := slices.IndexFunc(old, func(t pimsvc.Typed) bool { return strings.EqualFold(t.Value, v) }); i >= 0 {
			typ = old[i].Type
		}
		out = append(out, pimsvc.Typed{Type: typ, Value: v})
	}
	return out
}

// setContact writes one argument into a contact.
func setContact(p *pimsvc.Contact, arg string, a tool.Args) {
	switch arg {
	case "name":
		p.FN = a.Str(arg)
	case "given":
		p.Name.Given = a.Str(arg)
	case "family":
		p.Name.Family = a.Str(arg)
	case "emails":
		p.Emails = retyped(p.Emails, a.Strs(arg))
	case "phones":
		p.Phones = retyped(p.Phones, a.Strs(arg))
	case "org":
		p.Org = a.Str(arg)
	case "title":
		p.Title = a.Str(arg)
	case "birthday":
		p.Birthday = a.Str(arg)
	case "note":
		p.Note = a.Raw(arg)
	}
}

func (m module) saveContact() *tool.Tool {
	return &tool.Tool{
		Name:  "save_contact",
		Areas: tool.Areas{tool.AreaCalendar: tool.Whole},
		Title: "Add or change a contact",
		Kind:  tool.Action,
		Description: "Add a contact to the person's address book (book: an id; leave out for their first), or change one (book and uri from search_contacts): " +
			"only the fields given change; emails and phones are the whole new lists.",
		Params: `{"type":"object","properties":{"book":{"type":"integer"},"uri":{"type":"string"},"name":{"type":"string","description":"The name shown"},` +
			`"given":{"type":"string"},"family":{"type":"string"},"emails":{"type":"array","items":{"type":"string"}},"phones":{"type":"array","items":{"type":"string"}},` +
			`"org":{"type":"string"},"title":{"type":"string"},"birthday":{"type":"string","description":"2026-11-30, or --11-30 without the year"},"note":{"type":"string"}}}`,
		Access: cardWrite, Needs: m.on, Cites: []string{"contact"},
		Timeout: 20 * time.Second, MaxResult: 2000,
		Label: func(tool.Args) string { return "Saving the contact" },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			_, old, next, fields, err := m.planContact(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			if old == nil {
				return tool.Proposal{Summary: "Add " + strconv.Quote(next.FN) + " to your contacts", Fields: fields}, nil
			}
			return tool.Proposal{Summary: "Change the contact " + strconv.Quote(old.FN), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			book, old, next, _, err := m.planContact(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			var saved pimsvc.Contact
			if old == nil {
				saved, err = m.PIM.CreateContact(ctx, c.Person.PIM, book, next)
			} else {
				saved, err = m.PIM.UpdateContact(ctx, c.Person.PIM, book, old.URI, old.ETag, next)
			}
			if err != nil {
				return tool.Result{}, conflict(err, "the contact")
			}
			link := "/contacts/c/" + strconv.FormatInt(book.ID, 10) + "/" + saved.URI
			n, err := c.Sources.Number(ctx, "contact", strconv.FormatInt(book.ID, 10)+"/"+saved.URI, saved.FN, link, book.Name)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: fmt.Sprintf("Done: [%d] %s is saved in %s (book %d, uri %s).", n, saved.FN, book.Name, book.ID, saved.URI), Note: "contact saved", Link: link}, nil
		},
	}
}

// planContact is a contact to add (old nil) or change, the contact as it
// will be saved, and the card: every field set for a new one; before and
// after of each changed one.
func (m module) planContact(ctx context.Context, c *tool.Call) (pimsvc.Collection, *pimsvc.Contact, pimsvc.Contact, []tool.ActionField, error) {
	fail := func(err error) (pimsvc.Collection, *pimsvc.Contact, pimsvc.Contact, []tool.ActionField, error) {
		return pimsvc.Collection{}, nil, pimsvc.Contact{}, nil, err
	}
	books, err := m.PIM.Collections(ctx, c.Person.PIM, pimsvc.KindAddressBook)
	if err != nil {
		return fail(err)
	}
	id := c.Args.Num("book")
	i := slices.IndexFunc(books, func(b pimsvc.Collection) bool {
		return (id != 0 && b.ID == id) || (id == 0 && b.Owned && b.Writable)
	})
	if i < 0 {
		if id != 0 {
			return fail(tool.Refuse("there is no such address book of yours"))
		}
		return fail(tool.Refuse("you have no address book"))
	}
	book := books[i]
	if !book.Writable {
		return fail(tool.Refuse("you may only read the address book " + book.Name))
	}
	var old *pimsvc.Contact
	var next pimsvc.Contact
	if uri := c.Args.Str("uri"); uri != "" {
		p, err := m.PIM.Contact(ctx, c.Person.PIM, book, uri)
		if err != nil {
			return fail(err)
		}
		if err := changedSince(c, p.ETag, strconv.Quote(p.FN)); err != nil {
			return fail(err)
		}
		old, next = &p, p
		next.Emails, next.Phones = slices.Clone(p.Emails), slices.Clone(p.Phones)
	}
	fields := []tool.ActionField{{Label: "Address book", Value: book.Name}}
	for _, f := range contactFields {
		if _, ok := c.Args[f.arg]; !ok {
			continue
		}
		before := contactValue(next, f.arg)
		setContact(&next, f.arg, c.Args)
		after := contactValue(next, f.arg)
		if f.arg == "note" {
			before, after = tool.Clip(before, 2000), tool.Clip(after, 2000)
		}
		switch {
		case before == after:
		case old == nil:
			fields = append(fields, tool.ActionField{Label: f.label, Value: after})
		default:
			fields = append(fields, beforeAfter(f.label, before, after))
		}
	}
	for _, e := range next.Emails {
		if _, err := mail.ParseAddress(e.Value); err != nil {
			return fail(tool.Refuse(strconv.Quote(e.Value) + " is not an email address"))
		}
	}
	if len(fields) == 1 {
		if old == nil {
			return fail(tool.Refuse("give the contact a name, an address or a phone number"))
		}
		return fail(tool.Refuse("the change changes nothing"))
	}
	if next.FN == "" && next.Name.Given == "" && next.Name.Family == "" && next.Org == "" && len(next.Emails) == 0 {
		return fail(tool.Refuse("a contact needs a name, an organisation or an address"))
	}
	if old == nil && next.FN == "" {
		// What the card shows is the name the book will show.
		next.FN = strings.TrimSpace(strings.Join(tool.NonEmpty(next.Name.Given, next.Name.Family), " "))
		if next.FN == "" {
			next.FN = tool.NonEmpty(next.Org, contactValue(next, "emails"))[0]
		}
	}
	c.Args["book"] = float64(book.ID)
	return book, old, next, fields, nil
}
