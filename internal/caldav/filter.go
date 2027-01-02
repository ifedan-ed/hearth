package caldav

// The filters of calendar-query (RFC 4791 9.7) and addressbook-query
// (RFC 6352 10.5), evaluated on the stored text. The store narrows a
// time-range query by its index first; this decides exactly.

import (
	"strings"
	"time"
	"unicode"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-vcard"

	"hearth/internal/fault"
	"hearth/internal/pim"
)

var errBadFilter = fault.New(400, "bad_request", "The filter could not be read")

// errCollation is the precondition for a collation we do not know.
func errCollation() error { return pre(403, "<cal:supported-collation/>") }

// textMatch is a text-match element.
type textMatch struct {
	text      string
	collation string
	negate    bool
	matchType string // CardDAV: equals, contains, starts-with, ends-with
}

func readTextMatch(n *node, defaultCollation string) (*textMatch, error) {
	if n == nil {
		return nil, nil
	}
	tm := &textMatch{text: n.text, collation: n.attr("collation"), negate: n.attr("negate-condition") == "yes",
		matchType: n.attr("match-type")}
	if tm.collation == "" {
		tm.collation = defaultCollation
	}
	switch tm.collation {
	case "i;ascii-casemap", "i;octet", "i;unicode-casemap":
	default:
		return nil, errCollation()
	}
	if tm.matchType == "" {
		tm.matchType = "contains"
	}
	switch tm.matchType {
	case "equals", "contains", "starts-with", "ends-with":
	default:
		return nil, errBadFilter
	}
	return tm, nil
}

// fold applies a collation to a string.
func fold(s, collation string) string {
	switch collation {
	case "i;octet":
		return s
	case "i;ascii-casemap":
		return strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 32
			}
			return r
		}, s)
	}
	return strings.Map(unicode.ToLower, s)
}

func (tm *textMatch) matches(v string) bool {
	a, b := fold(v, tm.collation), fold(tm.text, tm.collation)
	var ok bool
	switch tm.matchType {
	case "equals":
		ok = a == b
	case "starts-with":
		ok = strings.HasPrefix(a, b)
	case "ends-with":
		ok = strings.HasSuffix(a, b)
	default:
		ok = strings.Contains(a, b)
	}
	return ok != tm.negate
}

// calFilter is a parsed cal:filter: its single VCALENDAR comp-filter.
type compFilter struct {
	name     string
	notDef   bool
	from, to time.Time
	hasRange bool
	props    []*propFilter
	comps    []*compFilter
}

type propFilter struct {
	name     string
	notDef   bool
	from, to time.Time
	hasRange bool
	text     *textMatch
	params   []*paramFilter
}

type paramFilter struct {
	name   string
	notDef bool
	text   *textMatch
}

func readCompFilter(n *node) (*compFilter, error) {
	cf := &compFilter{name: strings.ToUpper(n.attr("name"))}
	if cf.name == "" {
		return nil, errBadFilter
	}
	if n.child(nsCal, "is-not-defined") != nil {
		cf.notDef = true
	}
	if tr := n.child(nsCal, "time-range"); tr != nil {
		f, t, ok := rangeOf(tr)
		if !ok {
			return nil, errBadFilter
		}
		cf.from, cf.to, cf.hasRange = f, t, true
	}
	for _, p := range n.all(nsCal, "prop-filter") {
		pf, err := readPropFilter(p)
		if err != nil {
			return nil, err
		}
		cf.props = append(cf.props, pf)
	}
	for _, c := range n.all(nsCal, "comp-filter") {
		sub, err := readCompFilter(c)
		if err != nil {
			return nil, err
		}
		cf.comps = append(cf.comps, sub)
	}
	return cf, nil
}

func readPropFilter(n *node) (*propFilter, error) {
	pf := &propFilter{name: strings.ToUpper(n.attr("name"))}
	if pf.name == "" {
		return nil, errBadFilter
	}
	pf.notDef = n.child(nsCal, "is-not-defined") != nil
	if tr := n.child(nsCal, "time-range"); tr != nil {
		f, t, ok := rangeOf(tr)
		if !ok {
			return nil, errBadFilter
		}
		pf.from, pf.to, pf.hasRange = f, t, true
	}
	tm, err := readTextMatch(n.child(nsCal, "text-match"), "i;ascii-casemap")
	if err != nil {
		return nil, err
	}
	pf.text = tm
	for _, p := range n.all(nsCal, "param-filter") {
		pa := &paramFilter{name: strings.ToUpper(p.attr("name")), notDef: p.child(nsCal, "is-not-defined") != nil}
		if pa.text, err = readTextMatch(p.child(nsCal, "text-match"), "i;ascii-casemap"); err != nil {
			return nil, err
		}
		pf.params = append(pf.params, pa)
	}
	return pf, nil
}

// calQuery is a whole calendar filter, ready to test objects.
type calQuery struct {
	root *compFilter // VCALENDAR
	zone *time.Location
}

// topRange is the component and range of the filter's first level, for
// the store's index ("", zero times: none).
func (q calQuery) topRange() (string, time.Time, time.Time, bool) {
	for _, c := range q.root.comps {
		if c.hasRange && !c.notDef {
			return c.name, c.from, c.to, true
		}
	}
	return "", time.Time{}, time.Time{}, false
}

func (q calQuery) topComponent() string {
	for _, c := range q.root.comps {
		if !c.notDef {
			return c.name
		}
	}
	return ""
}

// match tests one stored object.
func (q calQuery) match(data string) bool {
	cal, err := pim.ParseICS([]byte(data))
	if err != nil {
		return false
	}
	if q.root.name != ical.CompCalendar {
		return false
	}
	return q.compMatches(q.root, []*ical.Component{cal.Component}, data, nil)
}

// compMatches: a comp-filter holds when some component of its name, among
// the candidates, passes every test inside it (or, with is-not-defined,
// when there is none).
func (q calQuery) compMatches(f *compFilter, cands []*ical.Component, data string, parent []*ical.Component) bool {
	var named []*ical.Component
	for _, c := range cands {
		if c.Name == f.name {
			named = append(named, c)
		}
	}
	if f.notDef {
		return len(named) == 0
	}
	if len(named) == 0 {
		return false
	}
	if f.hasRange && !q.inRange(f, named, data, parent) {
		return false
	}
	for _, c := range named {
		if q.oneMatches(f, c, data, named) {
			return true
		}
	}
	return false
}

func (q calQuery) oneMatches(f *compFilter, c *ical.Component, data string, siblings []*ical.Component) bool {
	for _, pf := range f.props {
		if !q.propMatches(pf, c) {
			return false
		}
	}
	for _, sub := range f.comps {
		if !q.compMatches(sub, c.Children, data, siblings) {
			return false
		}
	}
	return true
}

// inRange is the time-range test: an event or task when any of its
// occurrences overlaps; an alarm when it fires in the range for any
// occurrence of its parent.
func (q calQuery) inRange(f *compFilter, named []*ical.Component, data string, parent []*ical.Component) bool {
	switch f.name {
	case ical.CompEvent, ical.CompToDo, ical.CompJournal:
		occ, err := pim.OccurrencesOf(data, q.zone, f.from, f.to)
		return err == nil && len(occ) > 0
	case ical.CompAlarm:
		for _, a := range named {
			if q.alarmInRange(a, data, f.from, f.to) {
				return true
			}
		}
		return false
	case ical.CompFreeBusy:
		return true
	}
	return true
}

// alarmInRange: a trigger relative to the start fires at start+offset;
// so occurrences that start in [from-offset, to-offset) fire in range.
func (q calQuery) alarmInRange(a *ical.Component, data string, from, to time.Time) bool {
	tp := a.Props.Get(ical.PropTrigger)
	if tp == nil {
		return false
	}
	if tp.Params.Get("VALUE") == "DATE-TIME" {
		t, err := time.Parse("20060102T150405Z", tp.Value)
		return err == nil && !t.Before(from) && t.Before(to)
	}
	d, err := tp.Duration()
	if err != nil {
		return false
	}
	related := tp.Params.Get("RELATED")
	occ, err := pim.OccurrencesOf(data, q.zone, from.Add(-d).Add(-366*24*time.Hour), to.Add(-d).Add(366*24*time.Hour))
	if err != nil {
		return false
	}
	for _, o := range occ {
		base := o.Start
		if related == "END" {
			base = o.End
		}
		fire := base.Add(d)
		if !fire.Before(from) && fire.Before(to) {
			return true
		}
	}
	return false
}

func (q calQuery) propMatches(pf *propFilter, c *ical.Component) bool {
	props := c.Props[pf.name]
	if pf.notDef {
		return len(props) == 0
	}
	if len(props) == 0 {
		return false
	}
	for _, p := range props {
		if q.onePropMatches(pf, p) {
			return true
		}
	}
	return false
}

func (q calQuery) onePropMatches(pf *propFilter, p ical.Prop) bool {
	if pf.hasRange {
		t, err := propTime(p, q.zone)
		if err != nil || t.Before(pf.from) || !t.Before(pf.to) {
			return false
		}
	}
	if pf.text != nil {
		if !pf.text.matches(pim.TextOf(&p)) {
			return false
		}
	}
	for _, pa := range pf.params {
		vals := p.Params.Values(pa.name)
		if pa.notDef {
			if len(vals) > 0 {
				return false
			}
			continue
		}
		if len(vals) == 0 {
			return false
		}
		if pa.text != nil {
			any := false
			for _, v := range vals {
				if pa.text.matches(v) {
					any = true
				}
			}
			if !any {
				return false
			}
		}
	}
	return true
}

// propTime reads a date or date-time property for a prop-filter range.
func propTime(p ical.Prop, zone *time.Location) (time.Time, error) {
	if tz := p.Params.Get(ical.PropTimezoneID); tz != "" {
		if l := pim.LoadZone(tz); l != nil {
			zone = l
		}
	}
	v := p.Value
	switch {
	case strings.HasSuffix(v, "Z"):
		return time.Parse("20060102T150405Z", v)
	case len(v) == 8:
		return time.ParseInLocation("20060102", v, zone)
	}
	return time.ParseInLocation("20060102T150405", v, zone)
}

// readCalFilter reads a cal:filter element.
func readCalFilter(n *node, zone *time.Location) (calQuery, error) {
	if n == nil {
		return calQuery{}, errBadFilter
	}
	if err := boundTests(n.size()); err != nil {
		return calQuery{}, err
	}
	root := n.child(nsCal, "comp-filter")
	if root == nil {
		return calQuery{}, errBadFilter
	}
	cf, err := readCompFilter(root)
	if err != nil {
		return calQuery{}, err
	}
	return calQuery{root: cf, zone: zone}, nil
}

// cardQuery is an addressbook-query filter.
type cardQuery struct {
	allOf bool
	props []cardPropFilter
}

type cardPropFilter struct {
	name   string
	allOf  bool
	notDef bool
	texts  []*textMatch
	params []cardParamFilter
}

type cardParamFilter struct {
	name   string
	notDef bool
	text   *textMatch
}

func readCardFilter(n *node) (cardQuery, error) {
	var q cardQuery
	if n == nil {
		return q, nil
	}
	if err := boundTests(n.size()); err != nil {
		return q, err
	}
	q.allOf = n.attr("test") == "allof"
	for _, p := range n.all(nsCard, "prop-filter") {
		pf := cardPropFilter{name: strings.ToUpper(p.attr("name")), allOf: p.attr("test") == "allof", notDef: p.child(nsCard, "is-not-defined") != nil}
		if pf.name == "" {
			return q, errBadFilter
		}
		for _, t := range p.all(nsCard, "text-match") {
			tm, err := readTextMatch(t, "i;unicode-casemap")
			if err != nil {
				return q, err
			}
			pf.texts = append(pf.texts, tm)
		}
		for _, pa := range p.all(nsCard, "param-filter") {
			tm, err := readTextMatch(pa.child(nsCard, "text-match"), "i;unicode-casemap")
			if err != nil {
				return q, err
			}
			pf.params = append(pf.params, cardParamFilter{name: strings.ToUpper(pa.attr("name")), notDef: pa.child(nsCard, "is-not-defined") != nil, text: tm})
		}
		q.props = append(q.props, pf)
	}
	return q, nil
}

func (q cardQuery) match(data string) bool {
	if len(q.props) == 0 {
		return true
	}
	cards, err := pim.ParseVCards([]byte(data))
	if err != nil || len(cards) == 0 {
		return false
	}
	c := cards[0]
	for _, pf := range q.props {
		ok := pf.matches(c)
		if q.allOf && !ok {
			return false
		}
		if !q.allOf && ok {
			return true
		}
	}
	return q.allOf
}

func (pf cardPropFilter) matches(c vcard.Card) bool {
	fields := c[pf.name]
	if pf.notDef {
		return len(fields) == 0
	}
	if len(fields) == 0 {
		return false
	}
	tests := len(pf.texts) + len(pf.params)
	if tests == 0 {
		return true
	}
	for _, f := range fields {
		passed := 0
		for _, tm := range pf.texts {
			if tm.matches(f.Value) {
				passed++
			}
		}
		for _, pa := range pf.params {
			vals := f.Params[pa.name]
			switch {
			case pa.notDef && len(vals) == 0:
				passed++
			case !pa.notDef && len(vals) > 0 && pa.text == nil:
				passed++
			case !pa.notDef && pa.text != nil:
				for _, v := range vals {
					if pa.text.matches(v) {
						passed++
						break
					}
				}
			}
		}
		if (pf.allOf && passed == tests) || (!pf.allOf && passed > 0) {
			return true
		}
	}
	return false
}
