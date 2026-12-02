package pim

// Tasks (VTODO) as the web app sees them, and what the tasks screen does:
// make, change, complete (recurring ones advance), nest, move. Edits are
// written onto the stored component, so what other apps put on a task
// (alarms, attendees, X-properties) survives.

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"

	"hearth/internal/fault"
)

// Task statuses (RFC 5545 3.8.1.11).
const (
	TaskNeedsAction = "NEEDS-ACTION"
	TaskInProcess   = "IN-PROCESS"
	TaskCompleted   = "COMPLETED"
	TaskCancelled   = "CANCELLED"
)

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
	// Order is the manual order (X-APPLE-SORT-ORDER, as Nextcloud Tasks
	// and Apple Reminders keep it); lower first.
	Order    *int64     `json:"order,omitempty"`
	RRule    string     `json:"rrule,omitempty"`
	Created  *time.Time `json:"created,omitempty"`
	Modified *time.Time `json:"modified,omitempty"`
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
	text := func(n string) string {
		if p := c.Props.Get(n); p != nil {
			if v, err := p.Text(); err == nil {
				return v
			}
			return p.Value
		}
		return ""
	}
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
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil {
		t.RRule = p.Value
	}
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
		return w.Time.Format("2006-01-02")
	}
	return w.Time.UTC().Format(time.RFC3339)
}

// setWhen writes DTSTART or DUE from "2026-11-30" or an RFC 3339 time
// ("" removes it). Times are stored in UTC.
func setWhen(c *ical.Component, name, v string) error {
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
		p.SetDateTime(t.UTC())
	}
	c.Props.Set(p)
	return nil
}

// applyTask writes an edit onto the component.
func applyTask(c *ical.Component, e TaskEdit, now time.Time) error {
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
		if err := setWhen(c, ical.PropDateTimeStart, *e.Start); err != nil {
			return err
		}
	}
	if e.Due != nil {
		if err := setWhen(c, ical.PropDue, *e.Due); err != nil {
			return err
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
	if e.RRule != nil {
		r := strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(*e.RRule), "RRULE:"))
		if r == "" {
			c.Props.Del(ical.PropRecurrenceRule)
		} else {
			if _, err := rrule.StrToROption(r); err != nil {
				return fault.Invalid("rrule", "Not a repeat rule this app understands")
			}
			if c.Props.Get(ical.PropDateTimeStart) == nil && c.Props.Get(ical.PropDue) == nil {
				return fault.Invalid("rrule", "A repeating task needs a start or due date")
			}
			c.Props.Set(&ical.Prop{Name: ical.PropRecurrenceRule, Params: ical.Params{}, Value: r})
		}
	}
	stamp(c, now)
	return nil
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
// completing one, as Tasks.org and OpenTasks with DAVx5 do): start and due
// move by the rule, COUNT goes down by one, the task stays open. It
// reports false when the rule has no next occurrence (the series is then
// done).
func advance(c *ical.Component, z *zones) (bool, error) {
	rp := c.Props.Get(ical.PropRecurrenceRule)
	if rp == nil {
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
	opt, err := rrule.StrToROptionInLocation(rp.Value, anchor.Time.Location())
	if err != nil {
		return false, err
	}
	opt.Dtstart = anchor.Time
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return false, err
	}
	next := r.After(anchor.Time, false)
	if next.IsZero() {
		return false, nil
	}
	shift := func(name string) {
		p := c.Props.Get(name)
		if p == nil {
			return
		}
		w, err := z.at(p)
		if err != nil {
			return
		}
		var t time.Time
		if w.AllDay {
			days := int(next.Sub(anchor.Time).Round(24*time.Hour) / (24 * time.Hour))
			t = w.Time.AddDate(0, 0, days)
		} else {
			t = w.Time.Add(next.Sub(anchor.Time))
		}
		np := ical.NewProp(name)
		if w.AllDay {
			np.SetDate(t)
		} else {
			np.SetDateTime(t.UTC())
		}
		c.Props.Set(np)
	}
	shift(ical.PropDateTimeStart)
	shift(ical.PropDue)
	if opt.Count > 0 {
		if opt.Count <= 1 {
			c.Props.Del(ical.PropRecurrenceRule)
		} else {
			parts := strings.Split(rp.Value, ";")
			for i, p := range parts {
				if strings.HasPrefix(strings.ToUpper(p), "COUNT=") {
					parts[i] = "COUNT=" + strconv.Itoa(opt.Count-1)
				}
			}
			c.Props.Set(&ical.Prop{Name: ical.PropRecurrenceRule, Params: ical.Params{}, Value: strings.Join(parts, ";")})
		}
	}
	setStatus(c, TaskNeedsAction, time.Now())
	c.Props.Del(ical.PropPercentComplete)
	return true, nil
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
// order where set, then due date, then creation.
func (s *Service) Tasks(ctx context.Context, u User, lists []Collection) ([]Task, error) {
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
	if !list.Has(CompTodo) {
		return Task{}, fault.Invalid("not_task_list", "This calendar does not hold tasks")
	}
	if e.Summary == nil || strings.TrimSpace(*e.Summary) == "" {
		return Task{}, fault.Invalid("summary", "Give the task a title")
	}
	now := timeNow()
	uid := NewUID()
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
	if err := applyTask(c, e, now); err != nil {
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
	return s.editTask(ctx, u, list, uri, etag, func(c *ical.Component, _ *zones) error { return applyTask(c, e, timeNow()) })
}

// checkParent refuses a parent that would make a loop (a task under its
// own subtask).
func (s *Service) checkParent(ctx context.Context, u User, list Collection, uri, parent string) error {
	all, err := s.Tasks(ctx, u, []Collection{list})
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

// CompleteTask marks a task done or open again. A repeating task being
// completed moves to its next occurrence instead (and is done only when
// the rule ends). With children, its open subtasks (all levels) are
// completed too. It returns every task it changed.
func (s *Service) CompleteTask(ctx context.Context, u User, list Collection, uri, etag string, done, children bool) ([]Task, error) {
	var changed []Task
	t, err := s.editTask(ctx, u, list, uri, etag, func(c *ical.Component, z *zones) error {
		now := timeNow()
		if done && c.Props.Get(ical.PropRecurrenceRule) != nil {
			more, err := advance(c, z)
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
	kids := map[string][]Task{}
	for _, x := range all {
		if x.Parent != "" {
			kids[x.Parent] = append(kids[x.Parent], x)
		}
	}
	queue := []string{t.UID}
	for len(queue) > 0 && len(changed) < 10000 {
		p := queue[0]
		queue = queue[1:]
		for _, k := range kids[p] {
			queue = append(queue, k.UID)
			if k.Status == TaskCompleted || k.Status == TaskCancelled {
				continue
			}
			ct, err := s.editTask(ctx, u, list, k.URI, k.ETag, func(c *ical.Component, _ *zones) error {
				setStatus(c, TaskCompleted, timeNow())
				stamp(c, timeNow())
				return nil
			})
			if err != nil {
				return changed, err
			}
			changed = append(changed, ct)
		}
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
	all, err := s.Tasks(ctx, u, []Collection{list})
	if err != nil {
		return err
	}
	for _, k := range all {
		if k.Parent != t.UID {
			continue
		}
		if children {
			if err := s.DeleteTask(ctx, u, list, k.URI, "", true); err != nil {
				return err
			}
			continue
		}
		up := t.Parent
		if _, err := s.editTask(ctx, u, list, k.URI, k.ETag, func(c *ical.Component, _ *zones) error {
			return applyTask(c, TaskEdit{Parent: &up}, timeNow())
		}); err != nil {
			return err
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
	for _, k := range all {
		if k.Parent == t.UID {
			if _, err := s.MoveTask(ctx, u, from, k.URI, to); err != nil {
				return Task{}, err
			}
		}
	}
	if t.Parent != "" {
		stays := false
		for _, k := range all {
			stays = stays || k.UID == t.Parent
		}
		if stays {
			none := ""
			return s.UpdateTask(ctx, u, to, moved.URI, "", TaskEdit{Parent: &none})
		}
	}
	return s.Task(ctx, u, to, moved.URI)
}
