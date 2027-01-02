package sched

// Reminders (VALARM, RFC 5545 3.6.6) through the job scheduler. Each
// object with alarms has one row in pim_alarms (its next reminder) and one
// keyed job at that time: the scheduler wakes for it to the second. When
// it fires, the reminder goes out and the next one is planned from there.
//
// Who is reminded: the calendar's owner. Attendees have their own copy in
// their own calendar, with their own alarms; people a calendar is shared
// with are not reminded of its events, so
// sharing a calendar with a group does not set off everyone's phone.

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/pim"
)

// Reminder kinds as stored.
const (
	actionDisplay = "display"
	actionEmail   = "email"
)

// lateLimit: a reminder more than this late (the server was down) is
// skipped rather than sent long after it mattered.
const lateLimit = 6 * time.Hour

// alarmHit is one reminder: when, for which occurrence, and how.
type alarmHit struct {
	Fire   time.Time
	Occ    pim.Occurrence
	Action string
}

// nextAlarms are the first reminders of a calendar text strictly after
// `after`, read in zone: all those of one moment (a notification and a
// mail, two occurrences), each once.
func nextAlarms(data string, zone *time.Location, after time.Time) []alarmHit {
	cal, err := pim.ParseICS([]byte(data))
	if err != nil {
		return nil
	}
	// Reminders fire up to a month after their occurrence's start (a
	// positive trigger), and any time before it.
	occs, err := pim.OccurrencesIn(cal, zone, after.Add(-31*24*time.Hour), after.Add(400*24*time.Hour), 0)
	if err != nil {
		return nil
	}
	var best []alarmHit
	consider := func(t time.Time, occ pim.Occurrence, action string) {
		if !t.After(after) {
			return
		}
		if len(best) > 0 && t.After(best[0].Fire) {
			return
		}
		if len(best) > 0 && t.Before(best[0].Fire) {
			best = nil
		}
		for _, h := range best {
			if h.Action == action && h.Occ.Start.Equal(occ.Start) {
				return
			}
		}
		best = append(best, alarmHit{Fire: t, Occ: occ, Action: action})
	}
	absolute, snoozed := map[time.Time]bool{}, map[*ical.Component]bool{}
	for _, occ := range occs {
		c := occ.Component
		if over(c) {
			continue // a finished task or a cancelled event reminds no one
		}
		lastAck := utcProp(c, "X-MOZ-LASTACK")
		for _, a := range c.Children {
			if a.Name != ical.CompAlarm {
				continue
			}
			action := actionDisplay
			if strings.EqualFold(text(a, ical.PropAction), "EMAIL") {
				action = actionEmail
			}
			ack := utcProp(a, "ACKNOWLEDGED")
			for _, t := range triggers(a, occ) {
				if t.IsZero() || (!ack.IsZero() && !t.After(ack)) || (!lastAck.IsZero() && !t.After(lastAck)) {
					continue
				}
				if isAbsolute(a) {
					// An absolute trigger on a series fires once, not per occurrence.
					if absolute[t] {
						continue
					}
					absolute[t] = true
				}
				consider(t, occ, action)
			}
		}
		// Thunderbird's snooze: X-MOZ-SNOOZE-TIME (or -<occurrence> for
		// one of a series) is when to remind again. A series' occurrences
		// share the component: each snooze is of one of them.
		if snoozed[c] {
			continue
		}
		snoozed[c] = true
		for name, props := range c.Props {
			of, ok := strings.CutPrefix(name, "X-MOZ-SNOOZE-TIME")
			if !ok {
				continue
			}
			for _, p := range props {
				if t, err := time.Parse("20060102T150405Z", p.Value); err == nil {
					consider(t, snoozedOne(occs, c, of, t), actionDisplay)
				}
			}
		}
	}
	return best
}

// snoozedOne is the occurrence of c a snooze until t is for: the one its
// name tells ("-" and the start in microseconds), else the nearest to t.
func snoozedOne(occs []pim.Occurrence, c *ical.Component, of string, t time.Time) pim.Occurrence {
	if us, err := strconv.ParseInt(strings.TrimPrefix(of, "-"), 10, 64); err == nil {
		t = time.UnixMicro(us)
	}
	var best pim.Occurrence
	for _, o := range occs {
		if o.Component == c && (best.Component == nil || o.Start.Sub(t).Abs() < best.Start.Sub(t).Abs()) {
			best = o
		}
	}
	return best
}

// over says whether an event or task is cancelled, or a task completed.
func over(c *ical.Component) bool {
	st := strings.ToUpper(text(c, ical.PropStatus))
	return st == "CANCELLED" || c.Name == ical.CompToDo && (st == "COMPLETED" || c.Props.Get(ical.PropCompleted) != nil)
}

func utcProp(c *ical.Component, name string) time.Time {
	if p := c.Props.Get(name); p != nil {
		if t, err := time.Parse("20060102T150405Z", strings.TrimSpace(p.Value)); err == nil {
			return t
		}
	}
	return time.Time{}
}

func isAbsolute(a *ical.Component) bool {
	p := a.Props.Get(ical.PropTrigger)
	return p != nil && (strings.EqualFold(p.Params.Get(ical.ParamValue), "DATE-TIME") || strings.HasSuffix(p.Value, "Z") && !strings.Contains(p.Value, "P"))
}

// triggers are the times one alarm fires for one occurrence: its trigger
// and its repeats.
func triggers(a *ical.Component, occ pim.Occurrence) []time.Time {
	p := a.Props.Get(ical.PropTrigger)
	if p == nil {
		return nil
	}
	var first time.Time
	if isAbsolute(a) {
		t, err := time.Parse("20060102T150405Z", strings.TrimSpace(p.Value))
		if err != nil {
			return nil
		}
		first = t
	} else {
		d, err := p.Duration()
		if err != nil {
			return nil
		}
		anchor := occ.Start
		if strings.EqualFold(p.Params.Get(ical.ParamRelated), "END") {
			anchor = occ.End
		}
		if anchor.IsZero() {
			return nil
		}
		first = anchor.Add(d)
		// Whole days are calendar days: "1 day before" is the same time
		// the day before, also when the clocks change (RFC 5545 3.3.6).
		if days := d / (24 * time.Hour); d%(24*time.Hour) == 0 && !strings.Contains(p.Value, "T") {
			first = anchor.AddDate(0, 0, int(days))
		}
	}
	out := []time.Time{first}
	if rp, dp := a.Props.Get(ical.PropRepeat), a.Props.Get(ical.PropDuration); rp != nil && dp != nil {
		n, _ := strconv.Atoi(strings.TrimSpace(rp.Value))
		step, err := dp.Duration()
		if err == nil && step > 0 {
			for i := 1; i <= n && i <= 20; i++ {
				out = append(out, first.Add(time.Duration(i)*step))
			}
		}
	}
	return out
}

// alarmJob is the reminder job's payload.
type alarmJob struct {
	Object int64 `json:"object"`
}

func alarmKey(id int64) string { return "obj:" + strconv.FormatInt(id, 10) }

// planAlarms works out an object's next reminder after now and puts its
// job in place (or removes the row when there is none).
func (s *Service) planAlarms(ctx context.Context, obj pim.Object, coll pim.Collection) error {
	owner, err := s.pim.UserByID(ctx, coll.OwnerID)
	if err != nil {
		return err
	}
	return s.planFrom(ctx, obj, coll.Zone(owner.Zone), owner.ID, s.now())
}

func (s *Service) planFrom(ctx context.Context, obj pim.Object, zone *time.Location, userID int64, after time.Time) error {
	if !strings.Contains(obj.Data, "BEGIN:VALARM") && !strings.Contains(obj.Data, "X-MOZ-SNOOZE-TIME") {
		return s.q.ClearAlarm(ctx, store.ClearAlarmParams{ObjectID: obj.ID, UserID: userID})
	}
	hits := nextAlarms(obj.Data, zone, after)
	if len(hits) == 0 {
		return s.q.ClearAlarm(ctx, store.ClearAlarmParams{ObjectID: obj.ID, UserID: userID})
	}
	hit := hits[0]
	if err := s.q.SetAlarm(ctx, store.SetAlarmParams{ObjectID: obj.ID, UserID: userID, FireAt: hit.Fire, Occurrence: hit.Occ.Start,
		Action: hit.Action}); err != nil {
		return err
	}
	_, err := s.jobs.Enqueue(ctx, kindAlarm, alarmKey(obj.ID), alarmJob{Object: obj.ID}, hit.Fire)
	return err
}

// fire is the reminder job: send what is due, plan the next.
func (s *Service) fire(ctx context.Context, payload json.RawMessage) error {
	var j alarmJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	rows, err := s.q.AlarmsOf(ctx, j.Object)
	if err != nil || len(rows) == 0 {
		return err
	}
	obj, err := s.pim.ObjectByID(ctx, j.Object)
	if errors.Is(err, pim.ErrNotFound) {
		return nil // deleted meanwhile; its rows went with it
	}
	if err != nil {
		return err
	}
	owner, coll, err := s.pim.Owner(ctx, obj.CollectionID)
	if err != nil {
		return err
	}
	zone := coll.Zone(owner.Zone)
	now := s.now()
	for _, row := range rows {
		if row.UserID != owner.ID {
			continue
		}
		if row.FireAt.After(now.Add(time.Second)) {
			// Planned again for later since this job was made.
			_, err := s.jobs.Enqueue(ctx, kindAlarm, alarmKey(obj.ID), alarmJob{Object: obj.ID}, row.FireAt)
			return err
		}
		if now.Sub(row.FireAt) <= lateLimit {
			for _, hit := range nextAlarms(obj.Data, zone, row.FireAt.Add(-time.Nanosecond)) {
				if hit.Fire.Equal(row.FireAt) {
					s.remind(ctx, owner, coll, obj, hit, zone)
				}
			}
		}
		if err := s.planFrom(ctx, obj, zone, owner.ID, row.FireAt); err != nil {
			return err
		}
	}
	return nil
}

// remind sends one reminder: a notification, or a mail.
func (s *Service) remind(ctx context.Context, owner pim.User, coll pim.Collection, obj pim.Object, hit alarmHit, zone *time.Location) {
	c := hit.Occ.Component
	title := text(c, ical.PropSummary)
	isTask := c.Name == ical.CompToDo
	if title == "" {
		title = "Untitled event"
		if isTask {
			title = "Untitled task"
		}
	}
	if owner.PickedZone() == nil && pim.LoadZone(coll.TimeZone) == nil {
		// Nobody picked a zone: said in the event's own, not in UTC.
		zone = nil
	}
	when := occurrenceText(hit.Occ, zone)
	kind, link := notifications.KindCalendar, "/calendar"
	if isTask {
		// A task is reminded of its due, and the reminder opens it.
		due := hit.Occ
		due.Start = due.End
		when = "due " + occurrenceText(due, zone)
		kind, link = notifications.KindTasks, "/tasks/t/"+strconv.FormatInt(coll.ID, 10)+"/"+url.PathEscape(obj.URI)
	}
	switch hit.Action {
	case actionEmail:
		if !s.mailOn() || owner.Email == "" {
			return
		}
		if u, err := s.q.GetUser(ctx, owner.ID); err != nil || u.DisabledAt != nil {
			return // nothing is mailed to a disabled account
		}
		m, err := mail.EventMessage(owner.Email, mail.Event{Kind: "reminder", Site: s.origin, Title: title, When: when, Location: text(c, ical.PropLocation),
			Description: text(c, ical.PropDescription), Link: s.origin + link})
		if err == nil {
			s.queueMail(ctx, queuedMail{Message: m})
		}
	default:
		// The suite's one notification stream: the bell, the tab's live
		// update, and later the phone, all from this.
		s.notifyAs(ctx, owner.ID, kind, "Reminder: "+title+", "+when, link)
	}
}
