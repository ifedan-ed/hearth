// Package cols is what a column is, without a database: the sixteen
// kinds, their settings and how a value of each is checked and kept, the
// formulas of calculated columns, and the filters and sorts of a view.
// Tables (internal/tables) keeps rows under these columns; Spaces' document
// libraries keep a file's values under the same columns (space_doc_meta),
// so both import this package and neither holds a copy of it.
//
// Values are JSON under the column's key: text as strings, numbers as
// numbers, yes/no as booleans, dates as "2006-01-02", times as RFC 3339 in
// UTC, several choices as a list of strings, people and looked-up rows as
// ids (a list of ids for several people).
package cols

import (
	"encoding/json"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"hearth/internal/fault"
)

// Kinds are every kind of column, as SharePoint's lists have them.
var Kinds = []string{"text", "note", "number", "currency", "boolean", "date", "datetime", "choice", "multichoice",
	"person", "lookup", "url", "email", "phone", "rating", "calculated"}

// ColumnSettings is what a kind needs; the rest stays empty.
type ColumnSettings struct {
	// choice, multichoice
	Choices []string `json:"choices,omitempty" maxItems:"200"`
	// choice, multichoice: a choice's colour, one of ChoiceColours; a
	// choice without one is drawn in the palette's colour for its place.
	Colors map[string]string `json:"colors,omitempty"`
	// number, currency: places after the point; min and max.
	Decimals *int     `json:"decimals,omitempty" minimum:"0" maximum:"6"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	// currency: an ISO 4217 code (EUR, USD, NGN).
	Currency string `json:"currency,omitempty" pattern:"^([A-Z]{3})?$"`
	// text, note: the longest value (default 255 and 10000).
	MaxLength int `json:"maxLength,omitempty" minimum:"0" maximum:"10000"`
	// person: several people.
	Multiple bool `json:"multiple,omitempty"`
	// lookup: a row of another table (a list of the same space, or one of
	// the same owner's tables), and the column of it shown.
	LookupListID int64  `json:"lookupListId,omitempty"`
	LookupColumn string `json:"lookupColumn,omitempty" maxLength:"41"`
	// calculated: the formula and the kind of its result.
	Formula    string `json:"formula,omitempty" maxLength:"1000"`
	ResultKind string `json:"resultKind,omitempty" enum:"number,text,boolean,date,"`
}

// ChoiceColours are the colours a choice may be drawn in (the web's
// tables.css draws each from Fluent's shared colours, light and dark);
// held equal to web/src/screens/tables/tapi.ts choiceColours.
var ChoiceColours = []string{"blue", "teal", "green", "yellow", "orange", "red", "pink", "purple", "gray"}

// Column is one column of a table or a library.
type Column struct {
	ID       int64          `json:"id"`
	Key      string         `json:"key"`
	Title    string         `json:"title"`
	Kind     string         `json:"kind" enum:"text,note,number,currency,boolean,date,datetime,choice,multichoice,person,lookup,url,email,phone,rating,calculated"`
	Required bool           `json:"required"`
	Settings ColumnSettings `json:"settings"`
	Position int            `json:"position"`
	// formula is the parsed formula of a calculated column.
	formula node
}

// New is a column as stored (its settings as JSON), with a calculated
// column's formula parsed once, here, rather than per row.
func New(id int64, key, title, kind string, required bool, settings []byte, position int32) Column {
	c := Column{ID: id, Key: key, Title: title, Kind: kind, Required: required, Position: int(position)}
	_ = json.Unmarshal(settings, &c.Settings)
	if c.Kind == "calculated" {
		c.formula, _, _ = parseFormula(c.Settings.Formula)
	}
	return c
}

// Reserved are keys never given to a made column: the values every row
// or file has without one (id, created and modified, who made and changed
// it, a file's name and size), and title, which every table makes itself.
var Reserved = map[string]bool{"id": true, "created": true, "modified": true, "created_by": true, "modified_by": true,
	"name": true, "size": true, "title": true}

// RowBuiltIns are the kinds of the values every row has without a
// column; LibraryBuiltIns a library file's.
var (
	RowBuiltIns     = map[string]string{"id": "number", "created": "datetime", "modified": "datetime", "created_by": "person", "modified_by": "person"}
	LibraryBuiltIns = map[string]string{"name": "text", "size": "number", "modified": "datetime"}
)

var keyChars = regexp.MustCompile(`[^a-z0-9]+`)

// KeyOf makes a column's key from its title: "Due date" -> "due_date",
// "Équipe" -> "equipe", "2nd try" -> "c_2nd_try"; "column" for a title
// with no letters or digits.
func KeyOf(title string) string {
	t := norm.NFD.String(strings.ToLower(title))
	t = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, t)
	k := strings.Trim(keyChars.ReplaceAllString(t, "_"), "_")
	if k == "" {
		return "column"
	}
	if k[0] < 'a' || k[0] > 'z' {
		k = "c_" + k
	}
	if len(k) > 36 {
		k = strings.TrimRight(k[:36], "_")
	}
	return k
}

// Title checks a column's, table's or view's name: 1 to 100 characters
// once trimmed. field names the error for the screen.
func Title(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > 100 {
		return "", fault.Invalid(field, "Use 1 to 100 characters")
	}
	return s, nil
}

// LookupCheck answers whether a lookup column may show this column of
// this table: the caller knows which tables are near enough (a space's
// lists for a space's, the owner's tables for a person's).
type LookupCheck func(table int64, column string) error

// CheckSettings keeps what a kind needs and checks it: choices for
// choices, a reachable table for a lookup, a formula over the other (not
// calculated) columns. self is the column being changed (0 for a new one).
func CheckSettings(kind string, in ColumnSettings, cols []Column, self int64, lookup LookupCheck) (ColumnSettings, error) {
	out := ColumnSettings{}
	switch kind {
	case "text", "note":
		out.MaxLength = in.MaxLength
	case "number", "currency":
		out.Decimals, out.Min, out.Max = in.Decimals, in.Min, in.Max
		if out.Min != nil && out.Max != nil && *out.Min > *out.Max {
			return out, fault.Invalid("column_range", "The minimum is above the maximum")
		}
		if kind == "currency" {
			out.Currency = in.Currency
			if out.Currency == "" {
				return out, fault.Invalid("column_currency", "Pick a currency")
			}
		}
	case "choice", "multichoice":
		seen := map[string]bool{}
		for _, ch := range in.Choices {
			ch = strings.TrimSpace(ch)
			if ch == "" || len([]rune(ch)) > 255 || seen[strings.ToLower(ch)] {
				return out, fault.Invalid("column_choices", "Choices must be different and 1 to 255 characters")
			}
			seen[strings.ToLower(ch)] = true
			out.Choices = append(out.Choices, ch)
		}
		if len(out.Choices) == 0 {
			return out, fault.Invalid("column_choices", "Give at least one choice")
		}
		for ch, c := range in.Colors {
			if slices.Contains(out.Choices, ch) && slices.Contains(ChoiceColours, c) {
				if out.Colors == nil {
					out.Colors = map[string]string{}
				}
				out.Colors[ch] = c
			}
		}
	case "person":
		out.Multiple = in.Multiple
	case "lookup":
		out.LookupListID, out.LookupColumn = in.LookupListID, in.LookupColumn
		if out.LookupColumn == "" {
			out.LookupColumn = "title"
		}
		if err := lookup(out.LookupListID, out.LookupColumn); err != nil {
			return out, err
		}
	case "calculated":
		_, refs, err := parseFormula(in.Formula)
		if err != nil {
			return out, fault.Invalid("column_formula", "The formula: "+err.Error())
		}
		for _, r := range refs {
			ok := Reserved[strings.ToLower(r)]
			for _, c := range cols {
				if c.ID != self && c.Kind != "calculated" && (strings.EqualFold(c.Title, r) || strings.EqualFold(c.Key, r)) {
					ok = true
				}
			}
			if !ok {
				return out, fault.Invalid("column_formula", "The formula names a column that is not here: "+r)
			}
		}
		out.Formula, out.ResultKind = strings.TrimSpace(in.Formula), in.ResultKind
		if out.ResultKind == "" {
			out.ResultKind = "text"
		}
	}
	return out, nil
}

// ----------------------------------------------------------------- values --

// Uniq is ids sorted, each once.
func Uniq(ids []int64) []int64 {
	s := slices.Clone(ids)
	slices.Sort(s)
	return slices.Compact(s)
}

// IDsOf is the ids in a value CheckValue gave back for a person or lookup
// column (one id, or a list of them).
func IDsOf(v any) []int64 {
	switch x := v.(type) {
	case int64:
		return []int64{x}
	case []int64:
		return x
	}
	return nil
}

// JSONIDs is the ids in a stored value read back from JSON (a number, or
// a list of numbers).
func JSONIDs(v any) []int64 {
	switch x := v.(type) {
	case float64:
		return []int64{int64(x)}
	case []any:
		out := make([]int64, 0, len(x))
		for _, e := range x {
			if f, ok := e.(float64); ok {
				out = append(out, int64(f))
			}
		}
		return out
	}
	return nil
}

var phoneChars = regexp.MustCompile(`^[0-9+()./ -]{3,40}$`)

// webAddress: an absolute http or https address (a link column never
// holds a relative one, or javascript: and the like).
func webAddress(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// maxNote is the longest note, and the longest text a formula gives.
const maxNote = 10000

// CheckValue checks and normalises one value for its column; nil for an
// empty value. People and looked-up rows come back as ids (int64 or
// []int64); whether they exist is the caller's to check (one query for a
// whole row).
func CheckValue(col Column, v any) (any, error) {
	bad := func(msg string) error { return fault.Invalid("item_value", col.Title+": "+msg) }
	if v == nil {
		return nil, nil
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) == "" && col.Kind != "boolean" {
		return nil, nil
	}
	if a, ok := v.([]any); ok && len(a) == 0 {
		return nil, nil
	}
	str := func() (string, bool) {
		s, ok := v.(string)
		return strings.TrimSpace(s), ok
	}
	switch col.Kind {
	case "text", "note", "url", "email", "phone", "choice":
		s, ok := str()
		if !ok {
			return nil, bad("expected text")
		}
		max := col.Settings.MaxLength
		if max == 0 {
			max = 255
			if col.Kind == "note" {
				max = maxNote
			}
		}
		if col.Kind == "url" {
			max = 2000
		}
		if len([]rune(s)) > max {
			return nil, bad("too long")
		}
		switch col.Kind {
		case "url":
			if !webAddress(s) {
				return nil, bad("not an http(s) address")
			}
		case "email":
			if a, err := mail.ParseAddress(s); err != nil || a.Address != s {
				return nil, bad("not an email address")
			}
		case "phone":
			if !phoneChars.MatchString(s) {
				return nil, bad("not a phone number")
			}
		case "choice":
			if !slices.Contains(col.Settings.Choices, s) {
				return nil, bad("not one of the choices")
			}
		}
		return s, nil
	case "number", "currency", "rating":
		f, ok := v.(float64)
		if !ok {
			s, isStr := str()
			var err error
			if f, err = strconv.ParseFloat(s, 64); !isStr || err != nil {
				return nil, bad("expected a number")
			}
		}
		if col.Kind == "rating" {
			if f != math.Trunc(f) || f < 1 || f > 5 {
				return nil, bad("a rating is 1 to 5")
			}
			return f, nil
		}
		if d := col.Settings.Decimals; d != nil {
			p := math.Pow(10, float64(*d))
			f = math.Round(f*p) / p
		} else if col.Kind == "currency" {
			f = math.Round(f*100) / 100
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, bad("expected a number")
		}
		if col.Settings.Min != nil && f < *col.Settings.Min || col.Settings.Max != nil && f > *col.Settings.Max {
			return nil, bad("out of range")
		}
		return f, nil
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, bad("expected yes or no")
		}
		return b, nil
	case "date":
		s, ok := str()
		if _, err := time.Parse("2006-01-02", s); !ok || err != nil {
			return nil, bad("expected a date (YYYY-MM-DD)")
		}
		return s, nil
	case "datetime":
		s, ok := str()
		t, err := time.Parse(time.RFC3339, s)
		if !ok || err != nil {
			return nil, bad("expected a date and time")
		}
		return t.UTC().Format(time.RFC3339), nil
	case "multichoice":
		list, ok := v.([]any)
		if !ok {
			return nil, bad("expected a list of choices")
		}
		out := []string{}
		for _, x := range list {
			s, ok := x.(string)
			if !ok || !slices.Contains(col.Settings.Choices, s) {
				return nil, bad("not one of the choices")
			}
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out, nil
	case "person", "lookup":
		ids := []int64{}
		one := func(x any) bool {
			f, ok := x.(float64)
			if !ok || f <= 0 || f != math.Trunc(f) {
				return false
			}
			ids = append(ids, int64(f))
			return true
		}
		if list, ok := v.([]any); ok && col.Kind == "person" && col.Settings.Multiple {
			for _, x := range list {
				if !one(x) {
					return nil, bad("expected people")
				}
			}
			return Uniq(ids), nil
		}
		if !one(v) {
			return nil, bad("expected one")
		}
		return ids[0], nil
	}
	return nil, bad("cannot be set")
}

// Calculate fills in a row's calculated columns from its other values and
// its built-in ones (id, created, modified).
func Calculate(cols []Column, data map[string]any, builtins map[string]any) {
	env := func(name string) value {
		for _, c := range cols {
			if strings.EqualFold(c.Title, name) || strings.EqualFold(c.Key, name) {
				return jsonValue(data[c.Key])
			}
		}
		return jsonValue(builtins[name])
	}
	for _, c := range cols {
		if c.Kind != "calculated" || c.formula == nil {
			continue
		}
		v := c.formula.eval(env)
		switch c.Settings.ResultKind {
		case "number":
			if v.kind == 0 {
				delete(data, c.Key)
			} else {
				data[c.Key] = v.number()
			}
		case "boolean":
			data[c.Key] = v.truth()
		default:
			if s := v.str(); s != "" {
				data[c.Key] = s
			} else {
				delete(data, c.Key)
			}
		}
	}
}

// ------------------------------------------------------------------ views --

// Filter is one condition of a view: a column, an operator and a value
// ("[Me]" is the person reading, "[Today]" today's date).
type Filter struct {
	Column string `json:"column" maxLength:"41"`
	Op     string `json:"op" enum:"eq,ne,lt,gt,le,ge,contains,empty,notempty"`
	Value  string `json:"value,omitempty" maxLength:"500"`
}

// Sort orders a view by a column.
type Sort struct {
	Column string `json:"column" maxLength:"41"`
	Desc   bool   `json:"desc,omitempty"`
}

// Kinds of the keys a view may name: the built-ins given and the columns.
func KindsOf(builtins map[string]string, cols []Column) map[string]string {
	kinds := make(map[string]string, len(builtins)+len(cols))
	for k, v := range builtins {
		kinds[k] = v
	}
	for _, c := range cols {
		kinds[c.Key] = c.Kind
	}
	return kinds
}

// Queryable: a key the database can filter, sort and group on (calculated
// columns are worked out after the query, so they cannot be).
func Queryable(kinds map[string]string, key string) bool {
	kind, ok := kinds[key]
	return ok && kind != "calculated"
}

// Shown keeps the keys that exist, each once, in their order.
func Shown(kinds map[string]string, keys []string) []string {
	out := []string{}
	for _, k := range keys {
		if _, ok := kinds[k]; ok && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// CheckQuery refuses filters, sorts and a grouping on what cannot be
// queried.
func CheckQuery(kinds map[string]string, filters []Filter, sorts []Sort, group string) error {
	for _, f := range filters {
		if !Queryable(kinds, f.Column) {
			return fault.Invalid("view_filter", "Cannot filter on "+f.Column)
		}
	}
	for _, s := range sorts {
		if !Queryable(kinds, s.Column) {
			return fault.Invalid("view_sort", "Cannot sort on "+s.Column)
		}
	}
	if group != "" && !Queryable(kinds, group) {
		return fault.Invalid("view_group", "Cannot group on "+group)
	}
	return nil
}
