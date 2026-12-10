package forms

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"hearth/internal/fault"
	"hearth/internal/fieldrules"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// A form's body: its questions in sections, as the editor saves it and
// the fill page draws it. The body is checked whole on every save
// (Check), so the fill page and the answers' checks can trust it: ids
// are unique, each question's settings fit its kind, and a rule names
// only questions before it.

// Body is a form's questions in sections. A form has at least one
// section; the first has no title of its own (the form's is shown).
type Body struct {
	Sections []Section `json:"sections" minItems:"1" maxItems:"50"`
}

// Section is a page of the form: the person sees one at a time on the
// fill page and goes on with Next. A section whose rule does not hold is
// skipped, with every question in it.
type Section struct {
	// ID is the editor's own name for it, unique in the form.
	ID          string     `json:"id" pattern:"^[a-z0-9]{1,16}$"`
	Title       string     `json:"title,omitempty" maxLength:"200"`
	Description string     `json:"description,omitempty" maxLength:"2000"`
	ShowIf      *Rule      `json:"showIf,omitempty"`
	Questions   []Question `json:"questions" maxItems:"200"`
}

// The kinds of question. Each is one column of the answers' table, but
// a choice grid, which is one column per row.
const (
	KindShort    = "short"    // one line of text
	KindLong     = "long"     // a paragraph
	KindNumber   = "number"   // a number, within min and max
	KindEmail    = "email"    // an email address
	KindPhone    = "phone"    // a phone number
	KindDate     = "date"     // a date (YYYY-MM-DD)
	KindTime     = "time"     // a time of day (HH:MM)
	KindSingle   = "single"   // one of the choices, as buttons
	KindMultiple = "multiple" // several of the choices
	KindDropdown = "dropdown" // one of the choices, from a list
	KindScale    = "scale"    // a whole number from min (0 or 1) to max (2 to 10)
	KindRating   = "rating"   // one to five stars
	KindGrid     = "grid"     // one choice (or several) per row
	KindFile     = "file"     // a file, put into the owner's Files
	KindRanking  = "ranking"  // the choices put in the person's order
)

// OtherChoice is the choice a single or multiple choice question offers
// beside its own when it takes "Other": the person's own words go in the
// question's second column, and its choice column holds this word.
const OtherChoice = "Other"

// Kinds are the question kinds, in the editor's order.
var Kinds = []string{KindShort, KindLong, KindNumber, KindEmail, KindPhone, KindDate, KindTime, KindSingle, KindMultiple,
	KindDropdown, KindScale, KindRating, KindGrid, KindFile, KindRanking}

// Question is one question. Which fields count depends on its kind; the
// rest are dropped on save.
type Question struct {
	ID       string `json:"id" pattern:"^[a-z0-9]{1,16}$"`
	Kind     string `json:"kind" enum:"short,long,number,email,phone,date,time,single,multiple,dropdown,scale,rating,grid,file,ranking"`
	Title    string `json:"title" maxLength:"500"`
	Help     string `json:"help,omitempty" maxLength:"2000"`
	Required bool   `json:"required,omitempty"`
	// Choices: single, multiple and dropdown's choices; a grid's columns;
	// the items a ranking puts in order.
	Choices []string `json:"choices,omitempty" maxItems:"100"`
	// Other: a single or multiple choice question offers "Other" too,
	// with a line for the person's own words (kept with the answer, in a
	// column of its own).
	Other bool `json:"other,omitempty"`
	// Rows: a grid's rows. Multiple: a grid that takes several choices
	// per row.
	Rows     []string `json:"rows,omitempty" maxItems:"30"`
	Multiple bool     `json:"multiple,omitempty"`
	// Min and Max: a number's range; the length of a text (short, long);
	// how many choices (multiple); a scale's ends.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
	// Pattern: a short text's shape, as a regular expression the whole
	// answer must match (the syntax JavaScript and Go share:
	// fieldrules.CheckPattern); Message is said when it does not.
	Pattern string `json:"pattern,omitempty" maxLength:"500"`
	Message string `json:"message,omitempty" maxLength:"200"`
	// LowLabel and HighLabel name a scale's ends ("Not at all", "Very").
	LowLabel  string `json:"lowLabel,omitempty" maxLength:"60"`
	HighLabel string `json:"highLabel,omitempty" maxLength:"60"`
	// Types: a file's allowed extensions ("pdf", "jpg"; empty: any);
	// MaxMB its largest size (1 to 50; 0: 10).
	Types []string `json:"types,omitempty" maxItems:"30"`
	MaxMB int      `json:"maxMb,omitempty" minimum:"0" maximum:"50"`
	// ShowIf: the question is asked only when it holds.
	ShowIf *Rule `json:"showIf,omitempty"`
	// Correct and Points: the answer key, read when the form is a quiz
	// (quiz.go). Single and dropdown: the choices taken as right (one or
	// more); multiple: exactly the set to choose; short: the texts taken
	// as right (any case); number: the one right number. Points: what a
	// right answer is worth (1 when not given). Never shown to people
	// answering: the fill page draws only what it asks.
	Correct []string `json:"correct,omitempty" maxItems:"20"`
	Points  int      `json:"points,omitempty" minimum:"0" maximum:"1000"`
	// Columns are the answers' table's columns this question writes (one,
	// or one per grid row), by id. The server sets them on save; what the
	// editor sends is only a hint of which to keep.
	Columns []int64 `json:"columns,omitempty" maxItems:"30"`
}

// Rule is when a question or section is shown: all of the conditions
// hold, or any of them.
type Rule struct {
	Match      string      `json:"match" enum:"all,any"`
	Conditions []Condition `json:"conditions" minItems:"1" maxItems:"10"`
}

// Condition is a test of an earlier question's answer.
type Condition struct {
	Question string `json:"question" pattern:"^[a-z0-9]{1,16}$"`
	Op       string `json:"op" enum:"is,not,contains,answered,empty,gt,lt"`
	Value    string `json:"value,omitempty" maxLength:"500"`
}

// The largest file a question may take (Maintainer, 2026-11-27: public forms
// may take uploads from anyone with the link, at most 50 MB a file).
const (
	maxFileMB     = 50
	defaultFileMB = 10
	maxQuestions  = 300
	// A ranking puts 2 to 20 items in order: more is not a ranking anyone
	// does well on a phone.
	maxRanked = 20
	// The most points one question is worth in a quiz.
	maxPoints = 1000
)

var idShape = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// extShape is a file extension as a question lists it, without its dot.
var extShape = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

func bad(code, msg string) error { return fault.Invalid(code, msg) }

// Check checks a body and keeps of each question only what its kind
// uses. Errors name the question ("Question 3: ...").
func (b *Body) Check() error {
	if len(b.Sections) == 0 {
		return bad("form_sections", "A form needs a section")
	}
	ids := map[string]bool{}
	// before: the questions before the one being checked, with their
	// kinds and choices, for its rule.
	before := map[string]*Question{}
	n := 0
	for si := range b.Sections {
		sec := &b.Sections[si]
		if !idShape.MatchString(sec.ID) || ids[sec.ID] {
			return bad("form_ids", "Every section and question needs its own id")
		}
		ids[sec.ID] = true
		sec.Title, sec.Description = strings.TrimSpace(sec.Title), strings.TrimSpace(sec.Description)
		if sec.ShowIf != nil && si == 0 {
			return bad("form_rule", "The first section is always shown")
		}
		if err := checkRule(sec.ShowIf, before, "Section "+strconv.Itoa(si+1)); err != nil {
			return err
		}
		for qi := range sec.Questions {
			n++
			q := &sec.Questions[qi]
			name := "Question " + strconv.Itoa(n)
			if n > maxQuestions {
				return bad("form_questions", "A form takes at most 300 questions")
			}
			if !idShape.MatchString(q.ID) || ids[q.ID] {
				return bad("form_ids", "Every section and question needs its own id")
			}
			ids[q.ID] = true
			if err := q.check(name); err != nil {
				return err
			}
			if err := checkRule(q.ShowIf, before, name); err != nil {
				return err
			}
			before[q.ID] = q
		}
	}
	return nil
}

// check keeps what the question's kind uses and checks it.
func (q *Question) check(name string) error {
	if !slices.Contains(Kinds, q.Kind) {
		return bad("form_kind", name+": unknown kind")
	}
	q.Title = strings.TrimSpace(q.Title)
	if q.Title == "" {
		return bad("form_title", name+" needs a title")
	}
	q.Help = strings.TrimSpace(q.Help)
	kept := Question{ID: q.ID, Kind: q.Kind, Title: q.Title, Help: q.Help, Required: q.Required, ShowIf: q.ShowIf, Columns: q.Columns}
	choices := func(min int) error {
		seen := map[string]bool{}
		for _, c := range q.Choices {
			c = strings.TrimSpace(c)
			if c == "" || utf8.RuneCountInString(c) > 255 || seen[strings.ToLower(c)] {
				return bad("form_choices", name+": choices must be different and 1 to 255 characters")
			}
			seen[strings.ToLower(c)] = true
			kept.Choices = append(kept.Choices, c)
		}
		if len(kept.Choices) < min {
			return bad("form_choices", name+" needs "+strconv.Itoa(min)+" or more choices")
		}
		return nil
	}
	whole := func(f *float64) bool { return f == nil || *f == float64(int64(*f)) }
	switch q.Kind {
	case KindShort, KindLong:
		if !whole(q.Min) || !whole(q.Max) || q.Min != nil && *q.Min < 0 || q.Max != nil && *q.Max < 1 {
			return bad("form_range", name+": lengths are whole numbers")
		}
		kept.Min, kept.Max = q.Min, q.Max
		if q.Kind == KindShort && q.Pattern != "" {
			if err := fieldrules.CheckPattern(q.Pattern); err != nil {
				msg := "the pattern cannot be used"
				if f, ok := fault.As(err); ok {
					msg = f.Message
				}
				return bad("form_pattern", name+": "+msg)
			}
			kept.Pattern, kept.Message = q.Pattern, strings.TrimSpace(q.Message)
		}
	case KindNumber:
		kept.Min, kept.Max = q.Min, q.Max
	case KindSingle, KindDropdown:
		if err := choices(1); err != nil {
			return err
		}
		kept.Other = q.Other && q.Kind == KindSingle
	case KindMultiple:
		if err := choices(1); err != nil {
			return err
		}
		kept.Other = q.Other
		if !whole(q.Min) || !whole(q.Max) || q.Min != nil && *q.Min < 0 || q.Max != nil && *q.Max < 1 {
			return bad("form_range", name+": how many choices is a whole number")
		}
		kept.Min, kept.Max = q.Min, q.Max
	case KindScale:
		lo, hi := 1.0, 5.0
		if q.Min != nil {
			lo = *q.Min
		}
		if q.Max != nil {
			hi = *q.Max
		}
		if (lo != 0 && lo != 1) || hi < 2 || hi > 10 || hi != float64(int(hi)) {
			return bad("form_scale", name+": a scale runs from 0 or 1 to 2 to 10")
		}
		kept.Min, kept.Max = &lo, &hi
		kept.LowLabel, kept.HighLabel = strings.TrimSpace(q.LowLabel), strings.TrimSpace(q.HighLabel)
	case KindGrid:
		if err := choices(1); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, r := range q.Rows {
			r = strings.TrimSpace(r)
			if r == "" || utf8.RuneCountInString(r) > 100 || seen[strings.ToLower(r)] {
				return bad("form_rows", name+": rows must be different and 1 to 100 characters")
			}
			seen[strings.ToLower(r)] = true
			kept.Rows = append(kept.Rows, r)
		}
		if len(kept.Rows) == 0 {
			return bad("form_rows", name+" needs a row")
		}
		kept.Multiple = q.Multiple
	case KindRanking:
		if err := choices(2); err != nil {
			return err
		}
		if len(kept.Choices) > maxRanked {
			return bad("form_choices", name+": a ranking has 2 to 20 items")
		}
	case KindFile:
		for _, t := range q.Types {
			t = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(t), "."))
			if !extShape.MatchString(t) {
				return bad("form_types", name+": file types are extensions such as pdf or jpg")
			}
			if !slices.Contains(kept.Types, t) {
				kept.Types = append(kept.Types, t)
			}
		}
		kept.MaxMB = q.MaxMB
		if kept.MaxMB == 0 {
			kept.MaxMB = defaultFileMB
		}
		if kept.MaxMB < 1 || kept.MaxMB > maxFileMB {
			return bad("form_size", name+": a file is at most 50 MB")
		}
	}
	if kept.Min != nil && kept.Max != nil && *kept.Min > *kept.Max {
		return bad("form_range", name+": the least is above the most")
	}
	if kept.Other {
		for _, c := range kept.Choices {
			if strings.EqualFold(c, OtherChoice) {
				return bad("form_choices", name+": Other is offered by its switch; take out the choice named Other")
			}
		}
	}
	if err := kept.checkKey(q.Correct, q.Points, name); err != nil {
		return err
	}
	*q = kept
	return nil
}

// choiceList are the values the question's choice column takes: its
// choices, and Other when it offers it.
func (q *Question) choiceList() []string {
	if !q.Other {
		return q.Choices
	}
	return append(slices.Clip(q.Choices), OtherChoice)
}

// checkRule checks a rule names only questions before it, and asks of
// each what its kind can answer.
func checkRule(r *Rule, before map[string]*Question, name string) error {
	if r == nil {
		return nil
	}
	if r.Match != "all" && r.Match != "any" {
		r.Match = "all"
	}
	if len(r.Conditions) == 0 || len(r.Conditions) > 10 {
		return bad("form_rule", name+": a rule has 1 to 10 conditions")
	}
	for _, c := range r.Conditions {
		q := before[c.Question]
		if q == nil {
			return bad("form_rule", name+": a rule can only use questions before it")
		}
		if !slices.Contains(opsOf(q.Kind), c.Op) {
			return bad("form_rule", name+": that test does not fit the question it uses")
		}
		if (c.Op == "is" || c.Op == "not") && len(q.Choices) > 0 && q.Kind != KindGrid && !slices.Contains(q.choiceList(), c.Value) {
			return bad("form_rule", name+": the rule names a choice the question does not have")
		}
		if (c.Op == "gt" || c.Op == "lt") && (q.Kind == KindNumber || q.Kind == KindScale || q.Kind == KindRating) {
			if _, err := strconv.ParseFloat(c.Value, 64); err != nil {
				return bad("form_rule", name+": the rule compares with a number")
			}
		}
	}
	return nil
}

// opsOf are the tests a rule may make of a kind's answer.
func opsOf(kind string) []string {
	switch kind {
	case KindSingle, KindDropdown:
		return []string{"is", "not", "answered", "empty"}
	case KindMultiple:
		return []string{"contains", "not", "answered", "empty"}
	case KindNumber, KindScale, KindRating, KindDate, KindTime:
		return []string{"is", "not", "gt", "lt", "answered", "empty"}
	case KindShort, KindLong, KindEmail, KindPhone:
		return []string{"is", "not", "contains", "answered", "empty"}
	}
	// A grid, a ranking or a file: given or not.
	return []string{"answered", "empty"}
}

// Questions are a body's questions in order.
func (b *Body) Questions() []*Question {
	var out []*Question
	for si := range b.Sections {
		for qi := range b.Sections[si].Questions {
			out = append(out, &b.Sections[si].Questions[qi])
		}
	}
	return out
}

// specs are the columns the body's questions write, in order, each with
// the column it kept before (Question.Columns) as its id.
func (b *Body) specs() []tables.ColumnSpec {
	var out []tables.ColumnSpec
	for _, q := range b.Questions() {
		for i, sp := range q.columns() {
			if i < len(q.Columns) {
				sp.ID = q.Columns[i]
			}
			out = append(out, sp)
		}
	}
	return out
}

// columnIDs are the columns the body's questions write, as recorded.
func (b *Body) columnIDs() []int64 {
	var out []int64
	for _, q := range b.Questions() {
		out = append(out, q.Columns...)
	}
	return out
}

// setColumns records the columns KeepColumns made for specs, in the same
// order, on the questions.
func (b *Body) setColumns(made []cols.Column) {
	i := 0
	for _, q := range b.Questions() {
		n := len(q.columns())
		q.Columns = make([]int64, n)
		for j := range n {
			q.Columns[j] = made[i].ID
			i++
		}
	}
}

// columns are the table columns a question writes: their titles, kinds
// and settings. Values are checked by the form (answer.go) before the
// table's own check, so the columns carry only what keeps rows typed in
// Tables: choices, a number's range.
func (q *Question) columns() []tables.ColumnSpec {
	one := func(kind string, set cols.ColumnSettings) []tables.ColumnSpec {
		return []tables.ColumnSpec{{Title: q.Title, Kind: kind, Settings: set}}
	}
	switch q.Kind {
	case KindLong:
		return one("note", cols.ColumnSettings{MaxLength: 10000})
	case KindNumber, KindScale:
		return one("number", cols.ColumnSettings{Min: q.Min, Max: q.Max})
	case KindEmail:
		return one("email", cols.ColumnSettings{})
	case KindPhone:
		return one("phone", cols.ColumnSettings{})
	case KindDate:
		return one("date", cols.ColumnSettings{})
	case KindSingle, KindDropdown, KindMultiple:
		kind := "choice"
		if q.Kind == KindMultiple {
			kind = "multichoice"
		}
		out := one(kind, cols.ColumnSettings{Choices: q.choiceList()})
		if q.Other {
			// The person's own words beside "Other", in a column of its own
			// so the choice column stays one of the choices.
			out = append(out, tables.ColumnSpec{Title: q.Title + " (Other)", Kind: "text", Settings: cols.ColumnSettings{MaxLength: maxOther}})
		}
		return out
	case KindRanking:
		// The items in the person's order: a list column keeps its order.
		return one("multichoice", cols.ColumnSettings{Choices: q.Choices})
	case KindRating:
		return one("rating", cols.ColumnSettings{})
	case KindFile:
		// The file's address in the owner's Files (/files/id/<id>), which
		// opens it for whoever may read it there.
		return one("url", cols.ColumnSettings{})
	case KindGrid:
		kind := "choice"
		if q.Multiple {
			kind = "multichoice"
		}
		out := make([]tables.ColumnSpec, len(q.Rows))
		for i, r := range q.Rows {
			out[i] = tables.ColumnSpec{Title: q.Title + " [" + r + "]", Kind: kind, Settings: cols.ColumnSettings{Choices: q.Choices}}
		}
		return out
	}
	// short and time: text (a time is kept as HH:MM, which sorts as text).
	return one("text", cols.ColumnSettings{MaxLength: 1000})
}
