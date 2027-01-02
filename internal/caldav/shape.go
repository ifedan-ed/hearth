package caldav

// Shaping calendar-data as a report asks (RFC 4791 9.6): only some
// components and properties, recurring events expanded into instances, or
// the overrides limited to a range. The output is written here rather than
// with go-ical's encoder, which refuses a component missing a property it
// requires (a reduced component legitimately does).

import (
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// shapeCalendarData applies a calendar-data element's selection to text.
func shapeCalendarData(data string, sel *node, zone *time.Location) (string, error) {
	cal, err := pim.ParseICS([]byte(data))
	if err != nil {
		return "", err
	}
	if ex := sel.child(nsCal, "expand"); ex != nil {
		from, to, ok := rangeOf(ex)
		if ok {
			cal = expand(cal, data, zone, from, to)
		}
	} else if lr := sel.child(nsCal, "limit-recurrence-set"); lr != nil {
		if from, to, ok := rangeOf(lr); ok {
			cal = limitOverrides(cal, zone, from, to)
		}
	}
	if c := sel.child(nsCal, "comp"); c != nil {
		selectComp(cal.Component, c)
	}
	return encode(cal.Component), nil
}

// rangeOf reads start and end attributes (UTC date-times).
func rangeOf(n *node) (time.Time, time.Time, bool) {
	from, ok1 := parseUTC(n.attr("start"))
	to, ok2 := parseUTC(n.attr("end"))
	if !ok1 {
		from = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if !ok2 {
		to = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return from, to, ok1 || ok2
}

func parseUTC(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102T150405Z", s)
	if err != nil {
		t, err = time.Parse("20060102", s)
	}
	return t, err == nil
}

// maxExpanded bounds the text of one object's instances.
const maxExpanded = 4 * pim.MaxObjectSize

// expand turns a recurring object into its instances in a range, in UTC,
// without rules, each with RECURRENCE-ID (RFC 4791 9.6.5). Every instance
// carries the event's whole text: a large event with so many instances
// that they pass maxExpanded is answered with its rule, as it is stored.
func expand(cal *ical.Calendar, data string, zone *time.Location, from, to time.Time) *ical.Calendar {
	occ, err := pim.OccurrencesOf(data, zone, from, to)
	if err != nil || len(occ)*len(data) > maxExpanded {
		return cal
	}
	out := &ical.Calendar{Component: &ical.Component{Name: ical.CompCalendar, Props: cal.Props}}
	for _, o := range occ {
		c := copyComp(o.Component)
		for _, p := range []string{ical.PropRecurrenceRule, ical.PropRecurrenceDates, ical.PropExceptionDates, "EXRULE"} {
			c.Props.Del(p)
		}
		if !o.Start.IsZero() {
			hadDuration := c.Props.Get(ical.PropDuration) != nil
			c.Props.Del(ical.PropDateTimeEnd)
			c.Props.Del(ical.PropDuration)
			c.Props.Set(timeProp(ical.PropDateTimeStart, o.Start, o.AllDay))
			if !o.End.Equal(o.Start) || hadDuration {
				c.Props.Set(timeProp(ical.PropDateTimeEnd, o.End, o.AllDay))
			}
		}
		if o.Recurring && !o.RecurrenceID.IsZero() {
			c.Props.Set(timeProp(ical.PropRecurrenceID, o.RecurrenceID, o.DaySlot))
		}
		out.Children = append(out.Children, c)
	}
	return out
}

// limitOverrides keeps the master and only the overrides that touch the
// range or replace an occurrence that did (RFC 4791 9.6.6).
func limitOverrides(cal *ical.Calendar, zone *time.Location, from, to time.Time) *ical.Calendar {
	keep, err := pim.OverridesIn(cal, zone, from, to)
	if err != nil {
		return cal
	}
	out := &ical.Calendar{Component: &ical.Component{Name: ical.CompCalendar, Props: cal.Props}}
	for _, c := range cal.Children {
		if c.Props.Get(ical.PropRecurrenceID) != nil && !keep[c] {
			continue
		}
		out.Children = append(out.Children, c)
	}
	return out
}

func timeProp(n string, t time.Time, allDay bool) *ical.Prop {
	p := ical.NewProp(n)
	if allDay {
		p.Value = t.Format("20060102")
		p.Params.Set("VALUE", "DATE")
	} else {
		p.Value = t.UTC().Format("20060102T150405Z")
	}
	return p
}

func copyComp(c *ical.Component) *ical.Component {
	n := &ical.Component{Name: c.Name, Props: ical.Props{}}
	for k, v := range c.Props {
		n.Props[k] = append([]ical.Prop(nil), v...)
	}
	n.Children = append(n.Children, c.Children...)
	return n
}

// selectComp keeps the properties and subcomponents a cal:comp element
// names (allprop / allcomp keep all).
func selectComp(c *ical.Component, sel *node) {
	if sel.child(nsCal, "allprop") == nil {
		if props := sel.all(nsCal, "prop"); len(props) > 0 {
			keep := map[string]bool{}
			for _, p := range props {
				keep[strings.ToUpper(p.attr("name"))] = true
			}
			for k := range c.Props {
				if !keep[k] {
					delete(c.Props, k)
				}
			}
		}
	}
	if sel.child(nsCal, "allcomp") != nil {
		return
	}
	comps := sel.all(nsCal, "comp")
	if len(comps) == 0 {
		return
	}
	byName := map[string]*node{}
	for _, s := range comps {
		byName[strings.ToUpper(s.attr("name"))] = s
	}
	var kept []*ical.Component
	for _, ch := range c.Children {
		if s, ok := byName[ch.Name]; ok {
			cp := copyComp(ch)
			selectComp(cp, s)
			kept = append(kept, cp)
		}
	}
	c.Children = kept
}

// encode writes a component tree as iCalendar text (lines folded at 75
// octets, CRLF).
func encode(c *ical.Component) string {
	var b strings.Builder
	writeComp(&b, c)
	return b.String()
}

func writeComp(b *strings.Builder, c *ical.Component) {
	line(b, "BEGIN:"+c.Name)
	names := make([]string, 0, len(c.Props))
	for k := range c.Props {
		names = append(names, k)
	}
	// VERSION and PRODID first, UID next; the rest in a stable order.
	rank := func(n string) int {
		switch n {
		case "VERSION":
			return 0
		case "PRODID":
			return 1
		case "UID":
			return 2
		}
		return 3
	}
	sort.Slice(names, func(i, j int) bool {
		if rank(names[i]) != rank(names[j]) {
			return rank(names[i]) < rank(names[j])
		}
		return names[i] < names[j]
	})
	for _, k := range names {
		for _, p := range c.Props[k] {
			line(b, propLine(p))
		}
	}
	for _, ch := range c.Children {
		writeComp(b, ch)
	}
	line(b, "END:"+c.Name)
}

func propLine(p ical.Prop) string {
	var s strings.Builder
	s.WriteString(p.Name)
	keys := make([]string, 0, len(p.Params))
	for k := range p.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s.WriteString(";" + k + "=")
		for i, v := range p.Params[k] {
			if i > 0 {
				s.WriteString(",")
			}
			if strings.ContainsAny(v, ":;,") {
				s.WriteString(`"` + strings.ReplaceAll(v, `"`, "") + `"`)
			} else {
				s.WriteString(v)
			}
		}
	}
	s.WriteString(":" + p.Value)
	return s.String()
}

// line writes one content line, folded (RFC 5545 3.1) without splitting a
// UTF-8 character.
func line(b *strings.Builder, s string) {
	limit := 75
	for len(s) > limit {
		cut := limit
		for cut > 0 && s[cut]&0xC0 == 0x80 {
			cut--
		}
		if cut == 0 { // not UTF-8: no character starts here
			cut = limit
		}
		b.WriteString(s[:cut] + "\r\n ")
		s = s[cut:]
		limit = 74 // the leading space counts
	}
	b.WriteString(s + "\r\n")
}
