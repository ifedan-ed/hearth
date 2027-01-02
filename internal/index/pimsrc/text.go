package pimsrc

import (
	"strings"
	"time"

	"hearth/internal/pim"
)

// Writing an event, a task or a contact as the text the index holds:
// its title first, then labelled lines ("Where: Room 4"), then its long
// text. Labels make a part readable on its own, for the passage a search
// shows and for the model that reads it; the title is also the index's
// title, which the name finder searches.

// untitled stands for an entry with no title.
const untitled = "(no title)"

// described is an object ready for the index.
type described struct {
	title  string
	text   string
	people []string
	date   time.Time
}

// describe reads a stored object into its text.
func describe(o pim.Object, coll pim.Collection) (described, error) {
	switch o.Component {
	case pim.CompEvent:
		e, err := pim.ReadEvent(o, coll, "")
		if err != nil {
			return described{}, err
		}
		return event(o, e), nil
	case pim.CompTodo:
		t, err := pim.ReadTask(o, coll)
		if err != nil {
			return described{}, err
		}
		return task(o, t), nil
	}
	c, err := pim.ReadContact(o)
	if err != nil {
		return described{}, err
	}
	return contact(o, c), nil
}

// lines gathers a document's text.
type lines struct{ b strings.Builder }

// add writes "Label: value" when there is a value.
func (l *lines) add(label, value string) {
	if value = strings.TrimSpace(value); value != "" {
		l.b.WriteString(label + ": " + value + "\n")
	}
}

// long writes a longer text as its own paragraph.
func (l *lines) long(value string) {
	if value = strings.TrimSpace(value); value != "" {
		l.b.WriteString("\n" + value + "\n")
	}
}

// orUntitled is a title, or the stand-in for none.
func orUntitled(s string) string {
	if s = strings.TrimSpace(s); s != "" {
		return s
	}
	return untitled
}

// event writes an event: one document for a whole series (its rule in
// words, not each occurrence).
func event(o pim.Object, e pim.Event) described {
	d := described{title: orUntitled(e.Title), date: o.Modified}
	// The event's own start; o.Start is widened for range queries.
	if st, ok := pim.StartOf(e); ok {
		d.date = st.At
	}
	var l lines
	l.b.WriteString(d.title + "\n")
	l.add("When", when(e))
	l.add("Repeats", repeats(e.RRule))
	if e.Status == "CANCELLED" {
		l.add("Status", "cancelled")
	}
	l.add("Where", e.Location)
	if e.Organizer != nil {
		l.add("Organiser", person(*e.Organizer))
		d.people = addPerson(d.people, e.Organizer.Email)
	}
	var who []string
	for _, a := range e.Attendees {
		who = append(who, person(a))
		d.people = addPerson(d.people, a.Email)
	}
	l.add("Attendees", strings.Join(who, ", "))
	l.add("Categories", strings.Join(e.Categories, ", "))
	l.add("Link", e.URL)
	l.long(e.Description)
	d.text = l.b.String()
	return d
}

// when writes an event's times as its calendar shows them: wall times
// with their zone, or days.
func when(e pim.Event) string {
	if e.AllDay {
		// End is the day after the last.
		last := e.End
		if t, err := time.Parse("2006-01-02", e.End); err == nil {
			last = t.AddDate(0, 0, -1).Format("2006-01-02")
		}
		if last == "" || last <= e.Start {
			return e.Start + " (all day)"
		}
		return e.Start + " to " + last + " (all day)"
	}
	start, end := wall(e.Start), wall(e.End)
	out := start
	switch {
	case end == "" || end == start:
	case len(start) >= 10 && strings.HasPrefix(end, start[:10]):
		out += " to " + strings.TrimSpace(end[10:])
	default:
		out += " to " + end
	}
	if e.TimeZone != "" {
		out += " (" + e.TimeZone + ")"
	}
	return out
}

// wall is a wall time "2026-12-03T14:00:00" as "2026-12-03 14:00".
func wall(s string) string {
	t, err := time.Parse("2006-01-02T15:04:05", s)
	if err != nil {
		return s
	}
	return t.Format("2006-01-02 15:04")
}

// repeats writes a recurrence rule's frequency in words, with the rule
// itself for what the words leave out ("weekly (FREQ=WEEKLY;BYDAY=MO)").
func repeats(rule string) string {
	if rule == "" {
		return ""
	}
	words := map[string]string{"DAILY": "daily", "WEEKLY": "weekly", "MONTHLY": "monthly", "YEARLY": "yearly"}
	for _, part := range strings.Split(rule, ";") {
		if v, ok := strings.CutPrefix(strings.ToUpper(part), "FREQ="); ok && words[v] != "" {
			return words[v] + " (" + rule + ")"
		}
	}
	return rule
}

// person writes an attendee as "Name <address>".
func person(a pim.Attendee) string {
	switch {
	case a.Name != "" && a.Email != "":
		return a.Name + " <" + a.Email + ">"
	case a.Name != "":
		return a.Name
	}
	return a.Email
}

// addPerson adds an address to the people a document is filtered by,
// lower case, once.
func addPerson(people []string, email string) []string {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return people
	}
	for _, p := range people {
		if p == email {
			return people
		}
	}
	return append(people, email)
}

// statuses are a task's states in words.
var statuses = map[string]string{pim.TaskNeedsAction: "to do", pim.TaskInProcess: "in progress", pim.TaskCompleted: "done", pim.TaskCancelled: "cancelled"}

// task writes a task. Its date is when it is due, else when it last
// changed.
func task(o pim.Object, t pim.Task) described {
	d := described{title: orUntitled(t.Summary), date: o.Modified}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if due, err := time.Parse(layout, t.Due); err == nil {
			d.date = due
			break
		}
	}
	var l lines
	l.b.WriteString(d.title + "\n")
	due := strings.Replace(t.Due, "T", " ", 1)
	if at, zulu := strings.CutSuffix(due, "Z"); zulu {
		due = strings.TrimSuffix(at, ":00") + " UTC"
	}
	l.add("Due", due)
	l.add("Status", statuses[t.Status])
	l.add("Categories", strings.Join(t.Categories, ", "))
	l.long(t.Description)
	d.text = l.b.String()
	return d
}

// contact writes a card.
func contact(o pim.Object, c pim.Contact) described {
	d := described{title: orUntitled(c.FN), date: o.Modified}
	var l lines
	l.b.WriteString(d.title + "\n")
	l.add("Nickname", c.Nickname)
	l.add("Organisation", strings.Join(nonEmpty(c.Org, c.Department), ", "))
	l.add("Title", c.Title)
	for _, e := range c.Emails {
		l.add("Email", typed(e))
		d.people = addPerson(d.people, e.Value)
	}
	for _, p := range c.Phones {
		l.add("Phone", typed(p))
	}
	for _, a := range c.Addresses {
		l.add("Address", strings.Join(nonEmpty(a.POBox, a.Extended, a.Street, a.Locality, a.Region, a.Postal, a.Country), ", "))
	}
	for _, u := range c.URLs {
		l.add("Web", u.Value)
	}
	l.add("Birthday", c.Birthday)
	l.add("Groups", strings.Join(c.Groups, ", "))
	l.long(c.Note)
	d.text = l.b.String()
	return d
}

// typed writes a value with its kind ("ada@example.org (work)").
func typed(t pim.Typed) string {
	if t.Type == "" || t.Type == "other" {
		return t.Value
	}
	return t.Value + " (" + t.Type + ")"
}

// nonEmpty keeps the values that say something.
func nonEmpty(vals ...string) []string {
	var out []string
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
