package forms

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Which questions and sections a person is asked, from their answers so
// far: the server's side of the rules the fill page (fill.js, shown())
// also follows while the person types. The server decides: what a
// hidden question was sent is dropped, and a hidden required question is
// not required. testdata/logic.json holds the cases both sides follow.

// Value is one question's answer as the rules and the checks read it.
type Value struct {
	// Text: a text, a choice, a date, a time, a file's name.
	Text string `json:"text,omitempty"`
	// List: several choices.
	List []string `json:"list,omitempty"`
	// Num: a number, a scale's or a rating's, when given.
	Num *float64 `json:"num,omitempty"`
	// Rows: a grid's choices by row.
	Rows map[string][]string `json:"rows,omitempty"`
	// Other: the person's own words beside the choice Other. Alone it is
	// no answer: Other must be chosen too.
	Other string `json:"other,omitempty"`
}

// Empty says nothing was given.
func (v Value) Empty() bool {
	if strings.TrimSpace(v.Text) != "" || len(v.List) > 0 || v.Num != nil {
		return false
	}
	for _, r := range v.Rows {
		if len(r) > 0 {
			return false
		}
	}
	return true
}

// Answers are a person's answers by question id.
type Answers map[string]Value

// Shown are the sections and questions asked, by id, given the answers:
// in order, a section when its rule holds, a question when its section is
// asked and its rule holds. A rule reads only answers to questions that
// are themselves asked; a question skipped counts as not answered.
func (b *Body) Shown(ans Answers) map[string]bool {
	shown := map[string]bool{}
	kinds := map[string]*Question{}
	read := func(id string) Value {
		if !shown[id] {
			return Value{}
		}
		return ans[id]
	}
	for si := range b.Sections {
		sec := &b.Sections[si]
		if !sec.ShowIf.holds(kinds, read) {
			for qi := range sec.Questions {
				kinds[sec.Questions[qi].ID] = &sec.Questions[qi]
			}
			continue
		}
		shown[sec.ID] = true
		for qi := range sec.Questions {
			q := &sec.Questions[qi]
			if q.ShowIf.holds(kinds, read) {
				shown[q.ID] = true
			}
			kinds[q.ID] = q
		}
	}
	return shown
}

// holds says whether a rule holds (no rule: always).
func (r *Rule) holds(qs map[string]*Question, read func(string) Value) bool {
	if r == nil {
		return true
	}
	any := r.Match == "any"
	for _, c := range r.Conditions {
		q := qs[c.Question]
		ok := q != nil && c.holds(q, read(c.Question))
		if any && ok {
			return true
		}
		if !any && !ok {
			return false
		}
	}
	return !any
}

// numeric kinds compare as numbers; dates and times as their text, which
// sorts as they do (YYYY-MM-DD, HH:MM).
func numeric(kind string) bool { return kind == KindNumber || kind == KindScale || kind == KindRating }

// oneThousand is a number with one comma that may set its thousands apart
// ("1,500"): never read, as it may mean either.
var oneThousand = regexp.MustCompile(`^[+-]?[1-9]\d{0,2},\d{3}$`)

// readNum reads a number as people write it: with a point or a comma
// before its decimals (fill.js's numberOf reads the same).
func readNum(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if !oneThousand.MatchString(s) {
		s = strings.Replace(s, ",", ".", 1)
	}
	return strconv.ParseFloat(s, 64)
}

// holds says whether one condition holds for the answer v to q.
func (c Condition) holds(q *Question, v Value) bool {
	switch c.Op {
	case "answered":
		return !v.Empty()
	case "empty":
		return v.Empty()
	case "is":
		return c.is(q, v)
	case "not":
		if q.Kind == KindMultiple {
			return !slices.Contains(v.List, c.Value)
		}
		return !c.is(q, v)
	case "contains":
		if q.Kind == KindMultiple {
			return slices.Contains(v.List, c.Value)
		}
		return c.Value != "" && strings.Contains(strings.ToLower(v.Text), strings.ToLower(c.Value))
	case "gt", "lt":
		if numeric(q.Kind) {
			want, err := readNum(c.Value)
			if err != nil || v.Num == nil {
				return false
			}
			return c.Op == "gt" && *v.Num > want || c.Op == "lt" && *v.Num < want
		}
		if v.Text == "" {
			return false
		}
		return c.Op == "gt" && v.Text > c.Value || c.Op == "lt" && v.Text < c.Value
	}
	return false
}

// is: the answer is the value: the same number, the same choice, the
// same text in any case.
func (c Condition) is(q *Question, v Value) bool {
	switch {
	case numeric(q.Kind):
		want, err := readNum(c.Value)
		return err == nil && v.Num != nil && *v.Num == want
	case q.Kind == KindSingle || q.Kind == KindDropdown || q.Kind == KindDate || q.Kind == KindTime:
		return v.Text != "" && v.Text == c.Value
	}
	return v.Text != "" && strings.EqualFold(strings.TrimSpace(v.Text), strings.TrimSpace(c.Value))
}
