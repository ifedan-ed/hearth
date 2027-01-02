package pim

// Tasks (VTODO) as the web app sees them, and what the tasks screen does:
// make, change, complete (recurring ones advance), nest, move, group into
// sections. Edits are written onto the stored component, so what other
// apps put on a task (alarms, attendees, X-properties) survives.
//
// How each part is kept, so Apple's Reminders, Thunderbird and DAVx5 read
// the same task (docs/decisions.md, "Tasks as Todoist has them"): lists
// are calendars holding VTODO; a subtask is RELATED-TO;RELTYPE=PARENT;
// priority is PRIORITY 1 (high), 5 (medium), 9 (low) as Apple writes it;
// due is DUE, a date or a time with its TZID; a repeat is RRULE; a
// reminder is a VALARM; the manual order is X-APPLE-SORT-ORDER; a section
// is X-HEARTH-SECTION, which Hearth puts back when a client that does not
// know it sends the task without it.

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/google/uuid"
	"github.com/teambition/rrule-go"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Task statuses (RFC 5545 3.8.1.11).
const (
	TaskNeedsAction = "NEEDS-ACTION"
	TaskInProcess   = "IN-PROCESS"
	TaskCompleted   = "COMPLETED"
	TaskCancelled   = "CANCELLED"
)

// PropSection is the property naming a task's section in its list. Only
// Hearth writes it; keepHearthProps puts it back when a client drops it.
const PropSection = "X-HEARTH-SECTION"

// Task is one task.
type Task struct {
	List        int64  `json:"list"`
	URI         string `json:"uri"`
	ETag        string `json:"etag"`
	UID         string `json:"uid"`
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	// Start and Due: "2026-11-30" for a day, or an RFC 3339 time.
	Start string `json:"start,omitempty"`
	Due   string `json:"due,omitempty"`
	// Priority: 0 none, 1 (highest) to 9 (lowest).
	Priority   int        `json:"priority"`
	Percent    int        `json:"percent"`
	Status     string     `json:"status"`
	Completed  *time.Time `json:"completed,omitempty"`
	Categories []string   `json:"categories"`
	// Parent is the UID of the task this one is a subtask of.
	Parent string `json:"parent,omitempty"`
	// Order is the manual order (X-APPLE-SORT-ORDER, as Apple
	// Reminders and other task apps keep it); lower first.
	Order    *int64     `json:"order,omitempty"`
	RRule    string     `json:"rrule,omitempty"`
	Created  *time.Time `json:"created,omitempty"`
	Modified *time.Time `json:"modified,omitempty"`
	// Section is the section of its list it is in ("" for none).
	Section string `json:"section,omitempty"`
	// Alarms are its reminders (VALARM): a duration from the due
	// (RelatedEnd) or a moment.
	Alarms []Alarm `json:"alarms,omitempty"`
}

// TaskEdit is a change to a task: nil fields stay as they are.
type TaskEdit struct {
	Summary     *string   `json:"summary,omitempty"`
	Description *string   `json:"description,omitempty"`
	Start       *string   `json:"start,omitempty" doc:"\"\" removes it"`
	Due         *string   `json:"due,omitempty" doc:"\"\" removes it"`
	Priority    *int      `json:"priority,omitempty" minimum:"0" maximum:"9"`
	Percent     *int      `json:"percent,omitempty" minimum:"0" maximum:"100"`
	Status      *string   `json:"status,omitempty" enum:"NEEDS-ACTION,IN-PROCESS,COMPLETED,CANCELLED"`
	Categories  *[]string `json:"categories,omitempty"`
	Parent      *string   `json:"parent,omitempty" doc:"A task's UID; \"\" makes it a top-level task"`
	Order       *int64    `json:"order,omitempty"`
	RRule       *string   `json:"rrule,omitempty" doc:"\"\" stops it repeating"`
	Section     *string   `json:"section,omitempty" maxLength:"100" doc:"A section of its list; \"\" for none"`
	Alarms      *[]Alarm  `json:"alarms,omitempty" maxItems:"20" doc:"The reminders; an empty list removes them"`
	// Zone is where a timed start or due is written (DUE;TZID=...), as
	// Apple's Reminders writes them; empty writes UTC.
	Zone string `json:"zone,omitempty" maxLength:"64" doc:"IANA zone timed dates are written in; empty for UTC"`
}

var errTaskDate = fault.Invalid("task_date", "Give dates as 2026-11-30 or 2026-11-30T17:00:00Z")

// todoOf is the task's component (the master: Hearth edits the series).
func todoOf(cal *ical.Calendar) *ical.Component {
	var first *ical.Component
	for _, c := range cal.Children {
		if c.Name != ical.CompToDo {
			continue
		}
		if c.Props.Get(ical.PropRecurrenceID) == nil {
			return c
		}
		if first == nil {
			first = c
		}
	}
	return first
}

// followed says whether a task repeats by its rule: one that cannot be
// walked (unwalkable) is not followed. z is nil for a new task.
func followed(c *ical.Component, rule string, z *zones) bool {
	p := c.Props.Get(ical.PropDateTimeStart)
	if p == nil {
		p = c.Props.Get(ical.PropDue)
	}
	if z == nil {
		z = newZones(ical.NewCalendar(), time.UTC)
	}
	w, err := z.at(p)
	if err != nil {
		return true
	}
	_, err = ruleOptions(rule, w)
	var no unwalkable
	return !errors.As(err, &no)
}

// taskOf reads a stored task.
func taskOf(o Object, list int64, zone *time.Location) (Task, bool) {
	cal, err := ParseICS([]byte(o.Data))
	if err != nil {
		return Task{}, false
	}
	c := todoOf(cal)
	if c == nil {
		return Task{}, false
	}
	z := newZones(cal, zone)
	t := Task{List: list, URI: o.URI, ETag: o.ETag, UID: o.UID, Categories: []string{}, Status: TaskNeedsAction}
	text := func(n string) string { return text(c, n) }
	t.Summary, t.Description = text(ical.PropSummary), text(ical.PropDescription)
	t.Start = whenString(z, c.Props.Get(ical.PropDateTimeStart))
	t.Due = whenString(z, c.Props.Get(ical.PropDue))
	if p := c.Props.Get(ical.PropPriority); p != nil {
		t.Priority, _ = strconv.Atoi(strings.TrimSpace(p.Value))
	}
	if p := c.Props.Get(ical.PropPercentComplete); p != nil {
		t.Percent, _ = strconv.Atoi(strings.TrimSpace(p.Value))
	}
	if p := c.Props.Get(ical.PropStatus); p != nil && p.Value != "" {
		t.Status = strings.ToUpper(p.Value)
	}
	if w, err := z.at(c.Props.Get(ical.PropCompleted)); err == nil {
		tm := w.Time.UTC()
		t.Completed = &tm
		if t.Status == TaskNeedsAction || t.Status == TaskInProcess {
			t.Status = TaskCompleted // a COMPLETED time without status
		}
	}
	for _, p := range c.Props[ical.PropCategories] {
		for _, x := range splitEsc(p.Value, ',') {
			if x = strings.TrimSpace(x); x != "" {
				t.Categories = append(t.Categories, x)
			}
		}
	}
	for _, p := range c.Props[ical.PropRelatedTo] {
		rel := strings.ToUpper(p.Params.Get("RELTYPE"))
		if rel == "" || rel == "PARENT" {
			t.Parent = p.Value
		}
	}
	if p := c.Props.Get("X-APPLE-SORT-ORDER"); p != nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(p.Value), 10, 64); err == nil {
			t.Order = &n
		}
	}
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil && followed(c, p.Value, z) {
		t.RRule = p.Value
	}
	t.Section = strings.TrimSpace(text(PropSection))
	t.Alarms = alarmsOf(c)
	for n, dst := range map[string]**time.Time{ical.PropCreated: &t.Created, ical.PropLastModified: &t.Modified} {
		if w, err := z.at(c.Props.Get(n)); err == nil {
			tm := w.Time.UTC()
			*dst = &tm
		}
	}
	return t, true
}

// whenString writes a date as "2026-11-30" and a time as RFC 3339 (UTC
// for a zoned time, the zone's offset kept for nothing: the browser shows
// it in the person's zone).
func whenString(z *zones, p *ical.Prop) string {
	if p == nil {
		return ""
	}
	w, err := z.at(p)
	if err != nil {
		return ""
	}
	if w.AllDay {
		return dateText(w.Time, time.DateOnly)
	}
	return w.Time.UTC().Format(time.RFC3339)
}

// setWhen writes DTSTART or DUE from "2026-11-30" or an RFC 3339 time
// ("" removes it). A time is written in zone with its TZID (the
// VTIMEZONE is added on storing), or in UTC when zone is nil or UTC.
func setWhen(c *ical.Component, name, v string, zone *time.Location) error {
	v = strings.TrimSpace(v)
	if v == "" {
		c.Props.Del(name)
		return nil
	}
	p := ical.NewProp(name)
	if len(v) == 10 {
		d, err := time.Parse("2006-01-02", v)
		if err != nil {
			return errTaskDate
		}
		p.SetDate(d)
	} else {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return errTaskDate
		}
		if zone == nil {
			zone = time.UTC
		}
		p.SetDateTime(t.In(zone))
	}
	c.Props.Set(p)
	return nil
}

// errTaskZone refuses a zone this server does not know.
var errTaskZone = fault.Invalid("zone", "Not a time zone this server knows")

// editZone is the zone an edit writes times in.
func editZone(e TaskEdit) (*time.Location, error) {
	if e.Zone == "" {
		return time.UTC, nil
	}
	l := LoadZone(e.Zone)
	if l == nil {
		return nil, errTaskZone
	}
	return l, nil
}

// applyTask writes an edit onto the component. z reads what is stored
// (nil for a new task).
func applyTask(c *ical.Component, e TaskEdit, now time.Time, z *zones) error {
	zone, err := editZone(e)
	if err != nil {
		return err
	}
	if e.Summary != nil {
		c.Props.SetText(ical.PropSummary, strings.TrimSpace(*e.Summary))
	}
	if e.Description != nil {
		if *e.Description == "" {
			c.Props.Del(ical.PropDescription)
		} else {
			c.Props.SetText(ical.PropDescription, *e.Description)
		}
	}
	if e.Start != nil {
		if err := setWhen(c, ical.PropDateTimeStart, *e.Start, zone); err != nil {
			return err
		}
	}
	if e.Due != nil {
		var oldDue When
		if z != nil {
			oldDue, _ = z.at(c.Props.Get(ical.PropDue))
		}
		if err := setWhen(c, ical.PropDue, *e.Due, zone); err != nil {
			return err
		}
		// A reminder at the moment the task was due (Apple's Reminders
		// writes its reminder so) moves with the due.
		if z != nil && !oldDue.AllDay && !oldDue.Time.IsZero() {
			if newDue, err := z.at(c.Props.Get(ical.PropDue)); err == nil && !newDue.AllDay {
				moveAbsoluteAlarms(c, func(t time.Time) (time.Time, bool) { return newDue.Time, t.Equal(oldDue.Time) })
			}
		}
		// DUE and DURATION may not both be there (RFC 5545 3.6.2).
		if *e.Due != "" {
			c.Props.Del(ical.PropDuration)
		}
	}
	if s, d := c.Props.Get(ical.PropDateTimeStart), c.Props.Get(ical.PropDue); s != nil && d != nil {
		// A day start with a timed due (or the reverse) is not allowed;
		// keep the due's kind.
		if (len(s.Value) == 8) != (len(d.Value) == 8) {
			c.Props.Del(ical.PropDateTimeStart)
		}
	}
	if (e.Start != nil || e.Due != nil) && undated(c) {
		// A repeat counts from a date: with the last date gone it goes too.
		c.Props.Del(ical.PropRecurrenceRule)
	}
	if e.Priority != nil {
		if *e.Priority == 0 {
			c.Props.Del(ical.PropPriority)
		} else {
			c.Props.Set(&ical.Prop{Name: ical.PropPriority, Params: ical.Params{}, Value: strconv.Itoa(clamp(*e.Priority, 1, 9))})
		}
	}
	if e.Percent != nil {
		c.Props.Set(&ical.Prop{Name: ical.PropPercentComplete, Params: ical.Params{}, Value: strconv.Itoa(clamp(*e.Percent, 0, 100))})
	}
	if e.Status != nil {
		setStatus(c, *e.Status, now)
	}
	if e.Categories != nil {
		var keep []string
		for _, x := range *e.Categories {
			if x = strings.TrimSpace(x); x != "" {
				keep = append(keep, x)
			}
		}
		c.Props.Del(ical.PropCategories)
		if len(keep) > 0 {
			p := ical.NewProp(ical.PropCategories)
			p.SetTextList(keep)
			c.Props.Set(p)
		}
	}
	if e.Parent != nil {
		var keep []ical.Prop
		for _, p := range c.Props[ical.PropRelatedTo] {
			rel := strings.ToUpper(p.Params.Get("RELTYPE"))
			if rel != "" && rel != "PARENT" {
				keep = append(keep, p)
			}
		}
		if *e.Parent != "" {
			p := ical.NewProp(ical.PropRelatedTo)
			p.Value = *e.Parent
			p.Params.Set("RELTYPE", "PARENT")
			keep = append(keep, *p)
		}
		if len(keep) > 0 {
			c.Props[ical.PropRelatedTo] = keep
		} else {
			c.Props.Del(ical.PropRelatedTo)
		}
	}
	if e.Order != nil {
		c.Props.Set(&ical.Prop{Name: "X-APPLE-SORT-ORDER", Params: ical.Params{}, Value: strconv.FormatInt(*e.Order, 10)})
	}
	if e.Section != nil {
		setSection(c, *e.Section)
	}
	if e.Alarms != nil {
		for _, a := range *e.Alarms {
			if a.Trigger == "" || len(a.Trigger) > 40 {
				return fault.Invalid("alarm", "A reminder needs a time")
			}
		}
		applyAlarms(c, *e.Alarms)
	}
	if e.RRule != nil {
		r := strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(*e.RRule), "RRULE:"))
		if r == "" {
			c.Props.Del(ical.PropRecurrenceRule)
		} else {
			if _, err := rrule.StrToROption(r); err != nil {
				return fault.Invalid("rrule", "Not a repeat rule this app understands")
			}
			if undated(c) {
				return fault.Invalid("rrule", "A repeating task needs a start or due date")
			}
			if !followed(c, r, z) {
				return errUnfollowed
			}
			c.Props.Set(&ical.Prop{Name: ical.PropRecurrenceRule, Params: ical.Params{}, Value: r})
		}
	}
	stamp(c, now)
	return nil
}

// undated says whether a task has neither a start nor a due date.
func undated(c *ical.Component) bool {
	return c.Props.Get(ical.PropDateTimeStart) == nil && c.Props.Get(ical.PropDue) == nil
}

func clamp(v, lo, hi int) int { return max(lo, min(hi, v)) }

// stamp marks a component changed (DTSTAMP, LAST-MODIFIED, SEQUENCE).
func stamp(c *ical.Component, now time.Time) {
	c.Props.SetDateTime(ical.PropDateTimeStamp, now.UTC())
	c.Props.SetDateTime(ical.PropLastModified, now.UTC())
	seq := 0
	if p := c.Props.Get(ical.PropSequence); p != nil {
		seq, _ = strconv.Atoi(strings.TrimSpace(p.Value))
	}
	c.Props.Set(&ical.Prop{Name: ical.PropSequence, Params: ical.Params{}, Value: strconv.Itoa(seq + 1)})
}

// setStatus sets STATUS with COMPLETED and PERCENT-COMPLETE in step, as
// other apps read completion from any of the three.
func setStatus(c *ical.Component, status string, now time.Time) {
	c.Props.Set(&ical.Prop{Name: ical.PropStatus, Params: ical.Params{}, Value: status})
	if status == TaskCompleted {
		c.Props.SetDateTime(ical.PropCompleted, now.UTC())
		c.Props.Set(&ical.Prop{Name: ical.PropPercentComplete, Params: ical.Params{}, Value: "100"})
		return
	}
	c.Props.Del(ical.PropCompleted)
	if p := c.Props.Get(ical.PropPercentComplete); p != nil && p.Value == "100" {
		c.Props.Del(ical.PropPercentComplete)
	}
}

// advance moves a repeating task to its next occurrence (Hearth's way of
// completing one, as Todoist, Tasks.org and OpenTasks do): start and due
// move by the rule and the task stays open. Occurrences already past are
// skipped, so an overdue daily task moves to today or later, as Todoist
// does: for a task with a time, the next one after now; for a day, today
// or later. Each occurrence used counts against COUNT. Times keep their
// form (TZID, UTC or floating) and their wall-clock time across summer
// time; a reminder set at a moment moves by as much as the task. It
// reports false when the rule has no next occurrence (the series is then
// done), as a rule without any date has none.
func advance(c *ical.Component, z *zones, now time.Time) (bool, error) {
	rp := c.Props.Get(ical.PropRecurrenceRule)
	if rp == nil || undated(c) {
		return false, nil
	}
	anchorName := ical.PropDateTimeStart
	if c.Props.Get(anchorName) == nil {
		anchorName = ical.PropDue
	}
	anchor, err := z.at(c.Props.Get(anchorName))
	if err != nil {
		return false, err
	}
	opt, err := ruleOptions(rp.Value, anchor)
	var no unwalkable
	if errors.As(err, &no) {
		return false, nil // it does not repeat
	}
	if err != nil {
		return false, err
	}
	opt.Dtstart = anchor.Time
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return false, err
	}
	cutoff := now
	if anchor.AllDay {
		n := now.In(anchor.Time.Location())
		cutoff = time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, n.Location())
	}
	var next time.Time
	used := 0
	for step := r.Iterator(); used < 100000 && (used == 0 || next.Before(cutoff)); {
		t, ok := step()
		if !ok {
			return false, nil
		}
		if t.After(anchor.Time) {
			next, used = t, used+1
		}
	}
	days := int(math.Round(next.Sub(anchor.Time).Hours() / 24))
	shift := func(name string) {
		p := c.Props.Get(name)
		if p == nil {
			return
		}
		w, err := z.at(p)
		if err != nil {
			return
		}
		np := ical.NewProp(name)
		switch {
		case w.AllDay:
			np.SetDate(w.Time.AddDate(0, 0, days))
		case w.Floating:
			np.Value = next.Add(w.Time.Sub(anchor.Time)).In(z.floating).Format(fmtDateTime)
		default:
			loc := time.UTC
			if tz := p.Params.Get(ical.PropTimezoneID); tz != "" {
				loc = z.get(tz)
				np.Params.Set(ical.PropTimezoneID, tz)
			}
			t := next.Add(w.Time.Sub(anchor.Time)).In(loc)
			if loc == time.UTC {
				np.SetDateTime(t)
			} else {
				np.Value = t.Format(fmtDateTime) // the client's own TZID name, kept
			}
		}
		c.Props.Set(np)
	}
	shift(ical.PropDateTimeStart)
	shift(ical.PropDue)
	by := next.Sub(anchor.Time)
	if anchor.AllDay {
		by = time.Duration(days) * 24 * time.Hour
	}
	moveAbsoluteAlarms(c, func(t time.Time) (time.Time, bool) { return t.Add(by), true })
	if opt.Count > 0 {
		if left := opt.Count - used; left <= 1 {
			c.Props.Del(ical.PropRecurrenceRule)
		} else {
			parts := strings.Split(rp.Value, ";")
			for i, p := range parts {
				if strings.HasPrefix(strings.ToUpper(p), "COUNT=") {
					parts[i] = "COUNT=" + strconv.Itoa(left)
				}
			}
			c.Props.Set(&ical.Prop{Name: ical.PropRecurrenceRule, Params: ical.Params{}, Value: strings.Join(parts, ";")})
		}
	}
	setStatus(c, TaskNeedsAction, now)
	c.Props.Del(ical.PropPercentComplete)
	return true, nil
}

// moveAbsoluteAlarms moves the reminders set at a moment (TRIGGER;
// VALUE=DATE-TIME) that to accepts to the moment it gives.
func moveAbsoluteAlarms(c *ical.Component, to func(time.Time) (time.Time, bool)) {
	for _, a := range c.Children {
		p := a.Props.Get(ical.PropTrigger)
		if a.Name != ical.CompAlarm || p == nil {
			continue
		}
		t, err := time.Parse(fmtUTC, strings.TrimSpace(p.Value))
		if err != nil {
			continue
		}
		if n, ok := to(t); ok {
			p.Value = n.UTC().Format(fmtUTC)
		}
	}
}

// setSection writes a task's section ("" removes it), as escaped text
// without a VALUE parameter (go-ical adds VALUE=TEXT to X- properties).
func setSection(c *ical.Component, v string) {
	if v = strings.TrimSpace(v); v == "" {
		c.Props.Del(PropSection)
		return
	}
	p := ical.NewProp(PropSection)
	p.SetText(v)
	p.Params.Del(ical.ParamValue)
	c.Props.Set(p)
}

// keepHearthProps puts Hearth's own task properties back onto a task a
// CalDAV client sent without them (it did not know them and wrote the
// task anew), so a section chosen in Hearth survives an edit on a phone.
// The text is returned unchanged unless something is put back.
func keepHearthProps(old string, data []byte) []byte {
	if !strings.Contains(old, PropSection) || bytes.Contains(data, []byte(PropSection)) {
		return data
	}
	oc, err := ParseICS([]byte(old))
	if err != nil {
		return data
	}
	nc, err := ParseICS(data)
	if err != nil {
		return data
	}
	o, n := todoOf(oc), todoOf(nc)
	if o == nil || n == nil {
		return data
	}
	p := o.Props.Get(PropSection)
	if p == nil {
		return data
	}
	n.Props.Set(p)
	out, err := EncodeICS(nc)
	if err != nil {
		return data
	}
	return out
}

// TaskLists are the user's calendars that hold tasks.
func (s *Service) TaskLists(ctx context.Context, u User) ([]Collection, error) {
	all, err := s.Collections(ctx, u, "")
	if err != nil {
		return nil, err
	}
	out := []Collection{}
	for _, c := range all {
		if c.Kind != KindAddressBook && c.Has(CompTodo) {
			out = append(out, c)
		}
	}
	return out, nil
}

// Tasks lists the tasks of the lists given, ordered for showing: manual
// order where set, then due date, then creation. Tasks stored as each
// other's parents, in a circle, are top-level ones here: under each other
// no list would show them.
func (s *Service) Tasks(ctx context.Context, u User, lists []Collection) ([]Task, error) {
	out, err := s.storedTasks(ctx, u, lists)
	if err != nil {
		return nil, err
	}
	openCircles(out)
	return out, nil
}

// openCircles takes the parent from each task that is, over others or
// directly, its own.
func openCircles(ts []Task) {
	type key struct {
		list int64
		uid  string
	}
	at := map[key]int{}
	for i, t := range ts {
		at[key{t.List, t.UID}] = i
	}
	above := func(i int) (int, bool) {
		if ts[i].Parent == "" {
			return 0, false
		}
		j, ok := at[key{ts[i].List, ts[i].Parent}]
		return j, ok
	}
	met := make([]int, len(ts)) // on the way up from which task, from 1
	for i := range ts {
		j, ok := i, true
		for ok && met[j] == 0 {
			met[j] = i + 1
			j, ok = above(j)
		}
		for ok && met[j] == i+1 && ts[j].Parent != "" {
			up, _ := above(j)
			ts[j].Parent = ""
			j = up
		}
	}
}

// storedTasks are Tasks with the parents as they are stored.
func (s *Service) storedTasks(ctx context.Context, u User, lists []Collection) ([]Task, error) {
	out := []Task{}
	for _, l := range lists {
		if !l.Has(CompTodo) {
			continue
		}
		objs, err := s.Objects(ctx, u, l)
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			if o.Component != CompTodo {
				continue
			}
			if t, ok := taskOf(o, l.ID, l.zone()); ok {
				out = append(out, t)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return taskLess(out[i], out[j]) })
	return out, nil
}

func taskLess(a, b Task) bool {
	if (a.Order != nil) != (b.Order != nil) {
		return a.Order != nil
	}
	if a.Order != nil && *a.Order != *b.Order {
		return *a.Order < *b.Order
	}
	if (a.Due != "") != (b.Due != "") {
		return a.Due != ""
	}
	if a.Due != b.Due {
		return a.Due < b.Due
	}
	if a.Created != nil && b.Created != nil {
		return a.Created.Before(*b.Created)
	}
	return a.Summary < b.Summary
}

// Task reads one task.
func (s *Service) Task(ctx context.Context, u User, list Collection, uri string) (Task, error) {
	o, err := s.Object(ctx, u, list, uri)
	if err != nil {
		return Task{}, err
	}
	t, ok := taskOf(o, list.ID, list.zone())
	if !ok {
		return Task{}, ErrNotFound
	}
	return t, nil
}

// CreateTask adds a task to a list.
func (s *Service) CreateTask(ctx context.Context, u User, list Collection, e TaskEdit) (Task, error) {
	return s.CreateTaskAsked(ctx, u, list, e, "")
}

// askedSpace is the namespace of the UIDs of tasks made under a key.
var askedSpace = uuid.MustParse("7461736b-6b65-4000-8000-686561727468")

// askedUID is the UID of the task a person's request with a key makes: the
// key is in the UID, so the task itself says that it was made.
func askedUID(u User, key string) string {
	return uuid.NewSHA1(askedSpace, []byte(strconv.FormatInt(u.ID, 10)+":"+key)).String()
}

// TaskAsked finds the task a person's request with this key made before, in
// whichever list it is by now. No key, no task.
func (s *Service) TaskAsked(ctx context.Context, u User, key string) (Task, bool, error) {
	if key == "" {
		return Task{}, false, nil
	}
	lists, err := s.TaskLists(ctx, u)
	if err != nil {
		return Task{}, false, err
	}
	ids := make([]int64, len(lists))
	for i, l := range lists {
		ids[i] = l.ID
	}
	rows, err := s.q.ObjectsByUIDIn(ctx, store.ObjectsByUIDInParams{Collections: ids, Uid: askedUID(u, key)})
	if err != nil {
		return Task{}, false, err
	}
	for _, r := range rows {
		for _, l := range lists {
			if l.ID == r.CollectionID {
				t, ok := taskOf(objectOf(r), l.ID, l.zone())
				return t, ok, nil
			}
		}
	}
	return Task{}, false, nil
}

// CreateTaskAsked is CreateTask for a request that may be sent again with
// the same key: the task is made once (TaskAsked is asked first).
func (s *Service) CreateTaskAsked(ctx context.Context, u User, list Collection, e TaskEdit, key string) (Task, error) {
	if !list.Has(CompTodo) {
		return Task{}, fault.Invalid("not_task_list", "This calendar does not hold tasks")
	}
	if e.Summary == nil || strings.TrimSpace(*e.Summary) == "" {
		return Task{}, fault.Invalid("summary", "Give the task a title")
	}
	now := s.now()
	uid := NewUID()
	if key != "" {
		uid = askedUID(u, key)
	}
	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Props.SetText(ical.PropProductID, "-//Hearth//Tasks//EN")
	c := ical.NewComponent(ical.CompToDo)
	c.Props.SetText(ical.PropUID, uid)
	c.Props.SetDateTime(ical.PropCreated, now.UTC())
	if e.Status == nil {
		st := TaskNeedsAction
		e.Status = &st
	}
	if err := applyTask(c, e, now, nil); err != nil {
		return Task{}, err
	}
	c.Props.Set(&ical.Prop{Name: ical.PropSequence, Params: ical.Params{}, Value: "0"})
	cal.Children = append(cal.Children, c)
	data, err := EncodeICS(cal)
	if err != nil {
		return Task{}, err
	}
	o, _, err := s.PutObject(ctx, u, list, uid+".ics", data, Put{IfNoneMatch: true, Origin: "web"})
	if err != nil {
		// The same request, answered at the same time, was first.
		if t, made, aerr := s.TaskAsked(ctx, u, key); aerr == nil && made {
			return t, nil
		}
		return Task{}, err
	}
	if err := s.noteSection(ctx, list, e.Section); err != nil {
		return Task{}, err
	}
	t, _ := taskOf(o, list.ID, list.zone())
	return t, nil
}

// editTask reads, changes with f and stores a task.
func (s *Service) editTask(ctx context.Context, u User, list Collection, uri, etag string, f func(c *ical.Component, z *zones) error) (Task, error) {
	o, err := s.Object(ctx, u, list, uri)
	if err != nil {
		return Task{}, err
	}
	if etag == "" {
		etag = o.ETag
	}
	cal, err := ParseICS([]byte(o.Data))
	if err != nil {
		return Task{}, &Invalid{Reason: err.Error()}
	}
	c := todoOf(cal)
	if c == nil {
		return Task{}, ErrNotFound
	}
	if err := f(c, newZones(cal, list.zone())); err != nil {
		return Task{}, err
	}
	data, err := EncodeICS(cal)
	if err != nil {
		return Task{}, err
	}
	n, _, err := s.PutObject(ctx, u, list, uri, data, Put{IfMatch: etag, Origin: "web"})
	if err != nil {
		return Task{}, err
	}
	t, _ := taskOf(n, list.ID, list.zone())
	return t, nil
}

// UpdateTask changes a task. etag is the version edited ("" for any).
func (s *Service) UpdateTask(ctx context.Context, u User, list Collection, uri, etag string, e TaskEdit) (Task, error) {
	if e.Summary != nil && strings.TrimSpace(*e.Summary) == "" {
		return Task{}, fault.Invalid("summary", "Give the task a title")
	}
	if e.Parent != nil && *e.Parent != "" {
		if err := s.checkParent(ctx, u, list, uri, *e.Parent); err != nil {
			return Task{}, err
		}
	}
	t, err := s.editTask(ctx, u, list, uri, etag, func(c *ical.Component, z *zones) error { return applyTask(c, e, s.now(), z) })
	if err != nil {
		return t, err
	}
	return t, s.noteSection(ctx, list, e.Section)
}

// checkParent refuses a parent that would make a loop (a task under its
// own subtask).
func (s *Service) checkParent(ctx context.Context, u User, list Collection, uri, parent string) error {
	all, err := s.storedTasks(ctx, u, []Collection{list})
	if err != nil {
		return err
	}
	byUID := map[string]Task{}
	self := ""
	for _, t := range all {
		byUID[t.UID] = t
		if t.URI == uri {
			self = t.UID
		}
	}
	for p, n := parent, 0; p != "" && n < 1000; n++ {
		if p == self {
			return fault.Invalid("parent_loop", "A task cannot be a subtask of its own subtask")
		}
		p = byUID[p].Parent
	}
	return nil
}

// subtasksOf is every task under root, of any depth, a parent before its
// subtasks. Each comes once and root never, whatever all holds.
func subtasksOf(all []Task, root Task) []Task {
	kids := map[string][]Task{}
	for _, t := range all {
		if t.Parent != "" {
			kids[t.Parent] = append(kids[t.Parent], t)
		}
	}
	seen := map[string]bool{root.UID: true}
	queue := []Task{root}
	for i := 0; i < len(queue); i++ {
		for _, k := range kids[queue[i].UID] {
			if !seen[k.UID] {
				seen[k.UID] = true
				queue = append(queue, k)
			}
		}
	}
	return queue[1:]
}

// CompleteTask marks a task done or open again. A repeating task being
// completed moves to its next occurrence instead (and is done only when
// the rule ends). With children, its open subtasks (all levels) are
// completed too. It returns every task it changed.
func (s *Service) CompleteTask(ctx context.Context, u User, list Collection, uri, etag string, done, children bool) ([]Task, error) {
	var changed []Task
	t, err := s.editTask(ctx, u, list, uri, etag, func(c *ical.Component, z *zones) error {
		now := s.now()
		if done && c.Props.Get(ical.PropRecurrenceRule) != nil {
			more, err := advance(c, z, now)
			if err != nil {
				return err
			}
			if more {
				stamp(c, now)
				return nil
			}
		}
		st := TaskNeedsAction
		if done {
			st = TaskCompleted
		}
		setStatus(c, st, now)
		stamp(c, now)
		return nil
	})
	if err != nil {
		return nil, err
	}
	changed = append(changed, t)
	if !done || !children {
		return changed, nil
	}
	all, err := s.Tasks(ctx, u, []Collection{list})
	if err != nil {
		return changed, err
	}
	for _, k := range subtasksOf(all, t) {
		if k.Status == TaskCompleted || k.Status == TaskCancelled {
			continue
		}
		ct, err := s.editTask(ctx, u, list, k.URI, k.ETag, func(c *ical.Component, _ *zones) error {
			setStatus(c, TaskCompleted, s.now())
			stamp(c, s.now())
			return nil
		})
		if err != nil {
			return changed, err
		}
		changed = append(changed, ct)
	}
	return changed, nil
}

// DeleteTask removes a task. Its subtasks go with it when children is
// set; otherwise they move up to its own parent.
func (s *Service) DeleteTask(ctx context.Context, u User, list Collection, uri, etag string, children bool) error {
	t, err := s.Task(ctx, u, list, uri)
	if err != nil {
		return err
	}
	// Before its subtasks are touched: a task changed meanwhile keeps them.
	if !matchesETag(&Object{ETag: t.ETag}, etag) {
		return ErrPrecondition
	}
	all, err := s.Tasks(ctx, u, []Collection{list})
	if err != nil {
		return err
	}
	below := subtasksOf(all, t)
	if children {
		// The deepest first: one that fails leaves no subtask without
		// its parent.
		for _, k := range slices.Backward(below) {
			if err := s.DeleteObject(ctx, u, list, k.URI, Put{Origin: "web"}); err != nil {
				return err
			}
		}
	} else {
		up := ""
		if i := slices.IndexFunc(all, func(k Task) bool { return k.UID == t.UID }); i >= 0 {
			up = all[i].Parent // none in a circle
		}
		for _, k := range below {
			if k.Parent != t.UID {
				continue
			}
			if _, err := s.editTask(ctx, u, list, k.URI, k.ETag, func(c *ical.Component, z *zones) error {
				return applyTask(c, TaskEdit{Parent: &up}, s.now(), z)
			}); err != nil {
				return err
			}
		}
	}
	return s.DeleteObject(ctx, u, list, uri, Put{IfMatch: etag, Origin: "web"})
}

// MoveTask moves a task (and its subtasks) to another list. In the new
// list it is a top-level task if its parent stayed behind.
func (s *Service) MoveTask(ctx context.Context, u User, from Collection, uri string, to Collection) (Task, error) {
	if !to.Has(CompTodo) {
		return Task{}, fault.Invalid("not_task_list", "This calendar does not hold tasks")
	}
	t, err := s.Task(ctx, u, from, uri)
	if err != nil {
		return Task{}, err
	}
	all, err := s.Tasks(ctx, u, []Collection{from})
	if err != nil {
		return Task{}, err
	}
	moved, err := s.MoveObject(ctx, u, from, uri, to, uri)
	if err != nil {
		return Task{}, err
	}
	stays := t.Parent != "" && t.Parent != t.UID && slices.ContainsFunc(all, func(k Task) bool { return k.UID == t.Parent })
	for _, k := range subtasksOf(all, t) {
		if _, err := s.MoveObject(ctx, u, from, k.URI, to, k.URI); err != nil {
			return Task{}, err
		}
	}
	if stays {
		none := ""
		return s.UpdateTask(ctx, u, to, moved.URI, "", TaskEdit{Parent: &none})
	}
	return s.Task(ctx, u, to, moved.URI)
}
