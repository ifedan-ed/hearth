// Package quickadd reads a task typed on one line, as Todoist's quick add
// does: "Call the bank tomorrow 9am #Errands /Phone @money p1" is the task
// "Call the bank", due tomorrow at 09:00, in the list Errands, its section
// Phone, the label money, highest priority. Repeats ("every monday",
// "every 2 weeks") become an RFC 5545 rule with the first date it falls on,
// from the day named beside it ("tomorrow 9am every mon") when there is one.
//
// It is pure: the clock, the zone and the names of lists and sections come
// in, the reading and the places of the words it took (for highlighting
// them as they are typed) go out. The tasks API parses with it on the
// server, so what is highlighted and what is saved are one reading.
package quickadd

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Kind is what a highlighted part of the line means.
type Kind string

// The kinds of parts.
const (
	KindDate     Kind = "date"
	KindRepeat   Kind = "repeat"
	KindPriority Kind = "priority"
	KindList     Kind = "list"
	KindSection  Kind = "section"
	KindLabel    Kind = "label"
)

// Span is one part the parser took, in UTF-16 code units (what a browser's
// string indexes count), End exclusive.
type Span struct {
	Start int  `json:"start"`
	End   int  `json:"end"`
	Kind  Kind `json:"kind"`
}

// Names are the lists and sections a #list or /section may name, as the
// person sees them.
type Names struct {
	Lists    []string
	Sections []string
}

// Result is the line read.
type Result struct {
	// Title is the line without the parts taken, spaces tidied.
	Title string
	// HasDue: Due is set. AllDay: only its date counts (in the zone of
	// the clock given to Parse); otherwise it is a moment.
	HasDue bool
	AllDay bool
	Due    time.Time
	// RRule is a repeat rule as RFC 5545 writes it ("FREQ=WEEKLY;BYDAY=MO"),
	// its first occurrence being Due.
	RRule string
	// Priority as RFC 5545 and Apple's Reminders keep it: 1 high, 5 medium,
	// 9 low, 0 none (p1, p2, p3, p4 in Todoist's words; !!!, !!, !).
	Priority int
	// HasPriority: a priority was typed (p4 sets it to none on purpose).
	HasPriority bool
	// List and Section are names from Names, as given there; Labels are
	// the @words without their @.
	List    string
	Section string
	Labels  []string
	Spans   []Span
}

// word is one space-separated word of the line: its text in lower case
// without trailing commas or full stops (key), and its byte range.
type word struct {
	key        string
	raw        string
	start, end int
}

// split cuts the line into words, keeping where each is.
func split(s string) []word {
	var out []word
	i := 0
	for i < len(s) {
		r, n := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			i += n
			continue
		}
		j := i
		for j < len(s) {
			r, n := utf8.DecodeRuneInString(s[j:])
			if unicode.IsSpace(r) {
				break
			}
			j += n
		}
		raw := s[i:j]
		out = append(out, word{key: strings.TrimRight(strings.ToLower(raw), ",."), raw: raw, start: i, end: j})
		i = j
	}
	return out
}

// match is what a reader found at a word: how many words it took and
// what they mean.
type match struct {
	n    int
	kind Kind
	// apply writes the meaning into the state being built.
	apply func(st *state)
}

// state collects the line's meaning while reading.
type state struct {
	now      time.Time
	date     *time.Time // a day (midnight in now's zone)
	clock    *clockTime // a time of day
	guess    bool       // clock is a word's ("tonight"): one written out takes its place
	moment   *time.Time // a full moment ("in 3 hours")
	rule     *repeat
	priority int
	hasPrio  bool
	list     string
	section  string
	labels   []string
}

// clockTime is a time of day.
type clockTime struct{ h, m int }

// Parse reads a line typed into quick add. now is the moment of typing in
// the zone the person sees times in; dates and times are read there.
func Parse(text string, now time.Time, names Names) Result {
	ws := split(text)
	st := &state{now: now}
	taken := make([]bool, len(ws))
	var spans []Span
	for i := 0; i < len(ws); {
		m, ok := st.read(ws, i, names)
		if !ok {
			i++
			continue
		}
		m.apply(st)
		for k := i; k < i+m.n; k++ {
			taken[k] = true
		}
		spans = append(spans, Span{Start: ws[i].start, End: ws[i+m.n-1].end, Kind: m.kind})
		i += m.n
	}
	var title []string
	for i, w := range ws {
		if !taken[i] {
			title = append(title, w.raw)
		}
	}
	res := Result{Title: strings.Join(title, " "), Priority: st.priority, HasPriority: st.hasPrio,
		List: st.list, Section: st.section, Labels: st.labels}
	st.resolve(&res)
	res.Spans = utf16Spans(text, spans)
	return res
}

// read tries every reader at word i, in a fixed order; the first that
// takes something wins. Each kind is taken once: a second date in a line
// stays in the title, as Todoist leaves it.
func (st *state) read(ws []word, i int, names Names) (match, bool) {
	w := ws[i]
	switch {
	case strings.HasPrefix(w.raw, "#") && len(w.raw) > 1 && st.list == "":
		if name, n := longestName(ws, i, names.Lists); n > 0 {
			return match{n: n, kind: KindList, apply: func(st *state) { st.list = name }}, true
		}
		return match{}, false
	case strings.HasPrefix(w.raw, "/") && len(w.raw) > 1 && st.section == "":
		if name, n := longestName(ws, i, names.Sections); n > 0 {
			return match{n: n, kind: KindSection, apply: func(st *state) { st.section = name }}, true
		}
		return match{}, false
	case strings.HasPrefix(w.raw, "@") && len(w.raw) > 1 && isLabel(w.raw[1:]):
		l := w.raw[1:]
		return match{n: 1, kind: KindLabel, apply: func(st *state) { st.labels = append(st.labels, l) }}, true
	}
	if !st.hasPrio {
		if p, ok := priorityOf(w.key); ok {
			return match{n: 1, kind: KindPriority, apply: func(st *state) { st.priority, st.hasPrio = p, true }}, true
		}
	}
	if st.rule == nil && st.moment == nil {
		if r, n := readRepeat(ws, i); n > 0 {
			return match{n: n, kind: KindRepeat, apply: func(st *state) { st.rule = &r }}, true
		}
	}
	// A connecting word ("on friday", "at 9am", "by tomorrow") goes with
	// the date or time after it.
	lead := 0
	if (w.key == "on" || w.key == "at" || w.key == "by" || w.key == "due" || w.key == "starting") && i+1 < len(ws) {
		lead = 1
	}
	if st.date == nil && st.moment == nil {
		if d, c, n := readDate(ws, i+lead, st.now); n > 0 && (lead == 0 || ws[i].key != "at") {
			return match{n: lead + n, kind: KindDate, apply: func(st *state) {
				st.date = &d
				if c != nil && st.clock == nil {
					st.clock, st.guess = c, true
				}
			}}, true
		}
		if t, n := readMoment(ws, i, st.now); n > 0 && st.rule == nil {
			return match{n: n, kind: KindDate, apply: func(st *state) { st.moment = &t }}, true
		}
	}
	if (st.clock == nil || st.guess) && st.moment == nil {
		if c, n := readClock(ws, i+lead); n > 0 && (lead == 0 || ws[i].key == "at" || ws[i].key == "by") {
			guess := partOfDay(key(ws, i+lead))
			if st.clock != nil {
				if guess {
					return match{}, false
				}
				if st.clock.h > 12 && c.h < 12 && !strings.HasSuffix(ws[i+lead+n-1].key, "am") {
					c.h += 12 // "tonight at 8"
				}
			}
			return match{n: lead + n, kind: KindDate, apply: func(st *state) { st.clock, st.guess = &c, guess }}, true
		}
	}
	return match{}, false
}

// resolve turns the parts into the due date and rule.
func (st *state) resolve(res *Result) {
	loc := st.now.Location()
	today := day(st.now)
	switch {
	case st.moment != nil:
		res.HasDue, res.Due = true, *st.moment
	case st.rule != nil:
		// With a day beside it, the repeat starts there: "tomorrow every
		// mon" is due the first Monday from tomorrow on.
		from := st.now
		if st.date != nil && st.date.After(from) {
			from = *st.date
		}
		first, ok := st.rule.first(from, st.clock)
		if !ok {
			return
		}
		res.RRule = st.rule.String()
		res.HasDue, res.Due, res.AllDay = true, first, st.clock == nil
	case st.date != nil && st.clock != nil:
		d := *st.date
		res.HasDue, res.Due = true, time.Date(d.Year(), d.Month(), d.Day(), st.clock.h, st.clock.m, 0, 0, loc)
	case st.date != nil:
		res.HasDue, res.Due, res.AllDay = true, *st.date, true
	case st.clock != nil:
		// A time alone: today, or tomorrow once today's has passed.
		t := time.Date(today.Year(), today.Month(), today.Day(), st.clock.h, st.clock.m, 0, 0, loc)
		if !t.After(st.now) {
			t = t.AddDate(0, 0, 1)
		}
		res.HasDue, res.Due = true, t
	}
}

// day is the midnight starting t's day, in t's zone.
func day(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// longestName finds the longest name that the words from i spell, the
// first word without its # or / sign, case ignored. It returns the name as
// given and how many words it took.
func longestName(ws []word, i int, names []string) (string, int) {
	best, bestN := "", 0
	for _, name := range names {
		parts := strings.Fields(strings.ToLower(name))
		if len(parts) == 0 || i+len(parts) > len(ws) || len(parts) <= bestN {
			continue
		}
		ok := true
		for k, p := range parts {
			got := ws[i+k].key
			if k == 0 {
				got = strings.TrimRight(strings.ToLower(ws[i].raw[1:]), ",.")
			}
			if got != p {
				ok = false
				break
			}
		}
		if ok {
			best, bestN = name, len(parts)
		}
	}
	return best, bestN
}

// isLabel: a label is letters, digits, - and _ (so an address's @ is not one).
func isLabel(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' {
			return false
		}
	}
	return s != ""
}

// priorityOf reads Todoist's p1 to p4 and Apple's !!!, !!, ! (and the
// words !high, !medium, !low) as RFC 5545 priorities.
func priorityOf(k string) (int, bool) {
	switch k {
	case "p1", "!!!", "!high":
		return 1, true
	case "p2", "!!", "!medium", "!med":
		return 5, true
	case "p3", "!", "!low":
		return 9, true
	case "p4":
		return 0, true
	}
	return 0, false
}

// utf16Spans turns byte ranges into UTF-16 ranges.
func utf16Spans(s string, spans []Span) []Span {
	if len(spans) == 0 {
		return []Span{}
	}
	at := make([]int, len(s)+1)
	u := 0
	for i, r := range s {
		for k := i; k < i+utf8.RuneLen(r) && k < len(s); k++ {
			at[k] = u
		}
		u += len(utf16.Encode([]rune{r}))
	}
	at[len(s)] = u
	out := make([]Span, len(spans))
	for i, sp := range spans {
		out[i] = Span{Start: at[sp.Start], End: at[sp.End], Kind: sp.Kind}
	}
	return out
}
