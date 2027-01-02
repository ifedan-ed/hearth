package fieldrules

// Package fieldrules is what a PDF form's text field takes
// (docs/plans/pdf-forms-rules.md): Prepare form's rules on a form's own
// fields (internal/pdfops) and a signing request's rules on the fields it
// places for its signers (internal/signing) are the same rules, written,
// read back and checked here once.
//
// Field rules: what a form's text field
// takes, set in Prepare form and kept in the PDF itself so every reader
// enforces it, not only Hearth.
//
// A rule is written the way the PDF's readers already understand:
// numbers and dates as Acrobat's own AF calls (AFNumber_*, AFDate_*,
// AFRange_Validate, which Acrobat writes from its Format and Validate
// tabs), a character limit as MaxLen, Required as the field flag. What
// those cannot say (an email address, a pattern, a word limit, a range
// of dates) is one validate script that Hearth generates from the rules
// and heads with them as JSON, so the rules are read back from the file
// and nothing is kept beside it. A script that is not exactly what its
// heading generates (someone's own JavaScript) is kept untouched and the
// field reads as Custom.
//
// The same rules are checked here (FillForm, and through the shared
// cases the browser's filler, web/src/screens/pdf/rules.ts), with the
// same messages the script shows.

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/fault"
	"hearth/internal/pdfengine"
)

// FieldRules is what a text field takes. Kind is the content: text
// (any), number, date, email or pattern; the other settings belong to
// the kinds named beside them, and are refused on the others.
type FieldRules struct {
	Kind string `json:"kind" enum:"text,number,date,email,pattern"`
	// Decimals (number) is the most decimal places a number may have.
	Decimals int `json:"decimals,omitempty" minimum:"0" maximum:"6"`
	// Min and Max (number) bound it, both included.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
	// DateFormat (date) is how the date is typed and shown.
	DateFormat string `json:"dateFormat,omitempty" enum:"dd/mm/yyyy,mm/dd/yyyy,yyyy-mm-dd,dd.mm.yyyy,dd-mm-yyyy,"`
	// Earliest and Latest (date) bound it, both included, as yyyy-mm-dd.
	Earliest string `json:"earliest,omitempty" maxLength:"10"`
	Latest   string `json:"latest,omitempty" maxLength:"10"`
	// Pattern (pattern) is a regular expression the whole value must
	// match, in the syntax JavaScript and Go share; Hint is the message
	// shown when it does not.
	Pattern string `json:"pattern,omitempty" maxLength:"300"`
	Hint    string `json:"hint,omitempty" maxLength:"200"`
	// MaxChars is the field's MaxLen (0: no limit), for text, email and
	// pattern.
	MaxChars int `json:"maxChars,omitempty" minimum:"0" maximum:"10000"`
	// MaxWords (text, pattern) is the most words (0: no limit).
	MaxWords int  `json:"maxWords,omitempty" minimum:"0" maximum:"10000"`
	Required bool `json:"required" required:"false"`
	// Custom (read back only): the field has a format or script Hearth
	// did not write. A field_rules edit with Custom keeps them and sets
	// only Required and MaxChars.
	Custom bool `json:"custom,omitempty"`
}

// The date formats a rule offers: numeric ones, which every reader's
// date keystroke reads the same way.
var dateFormats = map[string]bool{"dd/mm/yyyy": true, "mm/dd/yyyy": true, "yyyy-mm-dd": true, "dd.mm.yyyy": true, "dd-mm-yyyy": true}

// Limits of a rule's own size.
const (
	maxPatternLen = 300
	maxHintLen    = 200
	maxRuleCount  = 10000
)

// ruleBad refuses a rule with its reason.
func ruleBad(msg string) error { return fault.Invalid("bad_rules", msg) }

// normal is r with its kind spelled out and the settings of other kinds
// cleared, so equal rules compare and serialise equal. It refuses rules
// that cannot be written: a setting of another kind, a range the wrong
// way round, a pattern Go cannot compile or that JavaScript reads
// otherwise, a date that is not one.
func (r FieldRules) Normal() (FieldRules, error) {
	if r.Kind == "" {
		r.Kind = "text"
	}
	r.Custom = false
	out := FieldRules{Kind: r.Kind, Required: r.Required, MaxChars: r.MaxChars}
	if r.MaxChars < 0 || r.MaxChars > maxRuleCount || r.MaxWords < 0 || r.MaxWords > maxRuleCount {
		return out, ruleBad("A limit must be between 0 and 10,000")
	}
	switch r.Kind {
	case "text":
		out.MaxWords = r.MaxWords
	case "number":
		if r.Decimals < 0 || r.Decimals > 6 {
			return out, ruleBad("Decimal places must be between 0 and 6")
		}
		if r.Min != nil && r.Max != nil && *r.Min > *r.Max {
			return out, ruleBad("The minimum is more than the maximum")
		}
		for _, b := range []*float64{r.Min, r.Max} {
			if b != nil && (math.IsNaN(*b) || math.IsInf(*b, 0) || math.Abs(*b) > 1e15) {
				return out, ruleBad("A limit is not a number")
			}
		}
		out.Decimals, out.Min, out.Max, out.MaxChars = r.Decimals, r.Min, r.Max, 0
	case "date":
		if r.DateFormat == "" {
			r.DateFormat = "dd/mm/yyyy"
		}
		if !dateFormats[r.DateFormat] {
			return out, ruleBad("Unknown date format")
		}
		for _, d := range []string{r.Earliest, r.Latest} {
			if _, err := time.Parse(time.DateOnly, d); d != "" && err != nil {
				return out, ruleBad("A date limit is not a date")
			}
		}
		if r.Earliest != "" && r.Latest != "" && r.Earliest > r.Latest {
			return out, ruleBad("The earliest date is after the latest")
		}
		out.DateFormat, out.Earliest, out.Latest, out.MaxChars = r.DateFormat, r.Earliest, r.Latest, 0
	case "email":
	case "pattern":
		if err := checkPattern(r.Pattern); err != nil {
			return out, err
		}
		if utf8.RuneCountInString(r.Hint) > maxHintLen {
			return out, ruleBad("The hint is too long")
		}
		out.Pattern, out.Hint, out.MaxWords = r.Pattern, strings.TrimSpace(r.Hint), r.MaxWords
	default:
		return out, ruleBad("Unknown content kind")
	}
	return out, nil
}

// patternFlavour finds what Go's syntax and JavaScript's read
// differently, or only one of them reads: inline flags and named groups
// other than (?:, Unicode classes, \A \z \Q, POSIX classes. Both refuse
// look-around and back references themselves (Go does not compile them).
var patternFlavour = regexp.MustCompile(`\(\?[^:]|\\[pPAzQ]|\[:`)

// escapedPair is a character taken as itself, or an escape both read
// alike: `\(?` is a bracket that may be missing, not the start of a flag.
var escapedPair = regexp.MustCompile(`\\[^pPAzQ]`)

// checkPattern refuses a pattern that is empty, too long, does not
// compile in Go, or would be read otherwise by JavaScript.
// CheckPattern refuses a pattern that is empty, too long, written in
// syntax only one of JavaScript and Go reads, or that Go cannot compile:
// for a form's short answers too (internal/forms), whose pattern is
// checked in the browser and on the server alike.
func CheckPattern(p string) error { return checkPattern(p) }

func checkPattern(p string) error {
	if strings.TrimSpace(p) == "" {
		return ruleBad("The pattern is empty")
	}
	if utf8.RuneCountInString(p) > maxPatternLen {
		return ruleBad("The pattern is too long")
	}
	if patternFlavour.MatchString(escapedPair.ReplaceAllString(p, "x")) {
		return ruleBad("The pattern uses syntax not every reader understands (flags, named groups, \\p, \\A, \\z or [:class:])")
	}
	if _, err := regexp.Compile(`^(?:` + p + `)$`); err != nil {
		return ruleBad("The pattern is not a regular expression this form can use")
	}
	return nil
}

// Messages, the same as the script's and rules.ts's.
const (
	msgNumber = "Enter a number."
	msgWhole  = "Enter a whole number."
	msgEmail  = "Enter an email address, such as name@example.com."
	msgShape  = "Enter a value in the form this field asks for."
)

// numberSyntax is what a number field takes: AFNumber_Keystroke's
// characters for its plain style (no thousands separator, a point).
var numberSyntax = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\.\d+)$`)

// emailSyntax is an address: something, @, a domain with a dot.
var emailSyntax = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// Check is the message for value against r, or "" when it is allowed.
// An empty value is always allowed here; Required is checked when the
// form is finished (Missing), as readers do.
func (r FieldRules) Check(value string) string {
	v := strings.TrimSpace(value)
	if v == "" || r.Custom {
		return ""
	}
	if r.MaxChars > 0 && utf8.RuneCountInString(value) > r.MaxChars {
		return fmt.Sprintf("Use at most %s.", plural(r.MaxChars, "character"))
	}
	switch r.Kind {
	case "number":
		if !numberSyntax.MatchString(v) {
			return msgNumber
		}
		if _, frac, ok := strings.Cut(v, "."); ok && len(frac) > r.Decimals {
			if r.Decimals == 0 {
				return msgWhole
			}
			return fmt.Sprintf("Use at most %s.", plural(r.Decimals, "decimal place"))
		}
		n, _ := strconv.ParseFloat(v, 64)
		if (r.Min != nil && n < *r.Min) || (r.Max != nil && n > *r.Max) {
			return r.numberRange()
		}
	case "date":
		d, ok := parseRuleDate(v, r.DateFormat)
		if !ok {
			return "Enter a date as " + r.DateFormat + "."
		}
		if (r.Earliest != "" && d < r.Earliest) || (r.Latest != "" && d > r.Latest) {
			return r.dateRange()
		}
	case "email":
		if !emailSyntax.MatchString(v) {
			return msgEmail
		}
	case "pattern":
		if re, err := regexp.Compile(`^(?:` + r.Pattern + `)$`); err == nil && !re.MatchString(value) {
			return r.patternMessage()
		}
	}
	if r.MaxWords > 0 && len(strings.Fields(v)) > r.MaxWords {
		return fmt.Sprintf("Use at most %s.", plural(r.MaxWords, "word"))
	}
	return ""
}

// Words are the rules in a few words for a reader of the form (the
// Copilot's read_pdf_form): "a number from 18 to 99", "an email
// address, at most 80 characters". "" for plain text without limits and
// for nil.
func (r *FieldRules) Words() string {
	if r == nil || r.Custom {
		return ""
	}
	var parts []string
	switch r.Kind {
	case "number":
		w := "a number"
		if r.Decimals == 0 {
			w = "a whole number"
		}
		if r.Min != nil || r.Max != nil {
			w = strings.TrimSuffix(strings.Replace(r.numberRange(), "Enter a number", w, 1), ".")
		}
		parts = append(parts, w)
	case "date":
		w := "a date as " + r.DateFormat
		if r.Earliest != "" || r.Latest != "" {
			w += strings.TrimSuffix(strings.TrimPrefix(r.dateRange(), "Enter a date"), ".")
		}
		parts = append(parts, w)
	case "email":
		parts = append(parts, "an email address")
	case "pattern":
		w := "text matching " + strconv.Quote(r.Pattern)
		if r.Hint != "" {
			w += " (" + strings.TrimSuffix(r.Hint, ".") + ")"
		}
		parts = append(parts, w)
	}
	if r.MaxChars > 0 {
		parts = append(parts, "at most "+plural(r.MaxChars, "character"))
	}
	if r.MaxWords > 0 {
		parts = append(parts, "at most "+plural(r.MaxWords, "word"))
	}
	return strings.Join(parts, ", ")
}

// plural is n with its noun, "1 word" or "3 words".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// num writes a limit as JavaScript and people write it: 18, 2.5, -3.
func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// numberRange is the message for a number outside r's range.
func (r FieldRules) numberRange() string {
	switch {
	case r.Min != nil && r.Max != nil:
		return "Enter a number from " + num(*r.Min) + " to " + num(*r.Max) + "."
	case r.Min != nil:
		return "Enter a number of at least " + num(*r.Min) + "."
	default:
		return "Enter a number of at most " + num(*r.Max) + "."
	}
}

// dateRange is the message for a date outside r's range, the limits
// written in the field's own format.
func (r FieldRules) dateRange() string {
	e, l := showDate(r.Earliest, r.DateFormat), showDate(r.Latest, r.DateFormat)
	switch {
	case e != "" && l != "":
		return "Enter a date from " + e + " to " + l + "."
	case e != "":
		return "Enter a date on or after " + e + "."
	default:
		return "Enter a date on or before " + l + "."
	}
}

// patternMessage is the hint, or a general message without one.
func (r FieldRules) patternMessage() string {
	if r.Hint != "" {
		return r.Hint
	}
	return msgShape
}

// parseRuleDate reads v in format f (one of dateFormats) as yyyy-mm-dd:
// day and month of one or two digits, a four-digit year, f's separator,
// a day the month has.
func parseRuleDate(v, f string) (string, bool) {
	sep := f[2:3]
	if f == "yyyy-mm-dd" {
		sep = "-"
	}
	parts := strings.Split(v, sep)
	if len(parts) != 3 {
		return "", false
	}
	var d, m, y string
	switch f {
	case "mm/dd/yyyy":
		m, d, y = parts[0], parts[1], parts[2]
	case "yyyy-mm-dd":
		y, m, d = parts[0], parts[1], parts[2]
	default:
		d, m, y = parts[0], parts[1], parts[2]
	}
	if !digits(d, 1, 2) || !digits(m, 1, 2) || !digits(y, 4, 4) {
		return "", false
	}
	dd, _ := strconv.Atoi(d)
	mm, _ := strconv.Atoi(m)
	yy, _ := strconv.Atoi(y)
	t := time.Date(yy, time.Month(mm), dd, 0, 0, 0, 0, time.UTC)
	if mm < 1 || mm > 12 || t.Day() != dd || t.Month() != time.Month(mm) {
		return "", false
	}
	return t.Format(time.DateOnly), true
}

// digits says s is between lo and hi ASCII digits.
func digits(s string, lo, hi int) bool {
	if len(s) < lo || len(s) > hi {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// showDate writes iso (yyyy-mm-dd, or "") in format f.
func showDate(iso, f string) string {
	if iso == "" {
		return ""
	}
	y, m, d := iso[0:4], iso[5:7], iso[8:10]
	switch f {
	case "mm/dd/yyyy":
		return m + "/" + d + "/" + y
	case "yyyy-mm-dd":
		return iso
	default:
		return d + f[2:3] + m + f[2:3] + y
	}
}

// scriptHead starts every validate script Hearth writes; the rules
// follow as JSON, then " */".
const scriptHead = "/* Hearth field rules 1 "

// scriptRules is the part of the rules the script holds (the rest is in
// the AF calls, MaxLen and the flag).
type scriptRules struct {
	Kind       string `json:"kind"`
	DateFormat string `json:"dateFormat,omitempty"`
	Earliest   string `json:"earliest,omitempty"`
	Latest     string `json:"latest,omitempty"`
	Pattern    string `json:"pattern,omitempty"`
	Hint       string `json:"hint,omitempty"`
	MaxWords   int    `json:"maxWords,omitempty"`
}

// jsString is s as a JavaScript string literal (JSON's, which escapes
// U+2028 and U+2029 too, and "<" so a script never reads as markup).
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Script is the validate script for normal rules r, or "" when the AF
// calls, MaxLen and the flag say everything (no script). It runs in
// Acrobat's JavaScript (and pdf.js's, Foxit's, PDFium's): an empty value
// passes; otherwise the first rule broken is shown and the value refused
// (event.rc false), as Check says.
func (r FieldRules) Script() string {
	var checks []string
	switch r.Kind {
	case "date":
		if r.Earliest == "" && r.Latest == "" {
			break
		}
		// util.scand reads the value as the field's format does (the
		// date keystroke has already refused what is not a date).
		c := "var d = util.scand(" + jsString(r.DateFormat) + ", v); if (d) { var t = d.getFullYear() * 10000 + (d.getMonth() + 1) * 100 + d.getDate();"
		msg := jsString(r.dateRange())
		if r.Earliest != "" {
			c += " if (t < " + strings.ReplaceAll(r.Earliest, "-", "") + ") why = " + msg + ";"
		}
		if r.Latest != "" {
			c += " if (t > " + strings.ReplaceAll(r.Latest, "-", "") + ") why = " + msg + ";"
		}
		checks = append(checks, c+" }")
	case "email":
		checks = append(checks, `if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v)) why = `+jsString(msgEmail)+";")
	case "pattern":
		checks = append(checks, "if (!new RegExp("+jsString("^(?:"+r.Pattern+")$")+").test(event.value)) why = "+jsString(r.patternMessage())+";")
	}
	if r.MaxWords > 0 {
		checks = append(checks, fmt.Sprintf(`if (!why && v.split(/\s+/).length > %d) why = %s;`, r.MaxWords, jsString(fmt.Sprintf("Use at most %s.", plural(r.MaxWords, "word")))))
	}
	if len(checks) == 0 {
		return ""
	}
	head, _ := json.Marshal(scriptRules{Kind: r.Kind, DateFormat: r.DateFormat, Earliest: r.Earliest, Latest: r.Latest, Pattern: r.Pattern, Hint: r.Hint, MaxWords: r.MaxWords})
	// A "*/" in a string would end the comment: JSON reads "\/" as "/".
	js := scriptHead + strings.ReplaceAll(string(head), "*/", `*\/`) + " */\n" +
		"(function () {\n" +
		"  var v = event.value == null ? \"\" : String(event.value).replace(/^\\s+|\\s+$/g, \"\");\n" +
		"  if (v === \"\") return;\n" +
		"  var why = \"\";\n"
	for _, c := range checks {
		js += "  " + c + "\n"
	}
	return js + "  if (why) { app.alert(why); event.rc = false; }\n})();"
}

// Listed is what ruleOf reads of a field as the engine's
// form_fields lists it.
type Listed struct {
	Type     string `json:"type"`
	Required bool   `json:"required"`
	MaxLen   int    `json:"max_length"`
	Format   *struct {
		Type     string `json:"type"`
		Decimals int    `json:"decimals"`
		Currency string `json:"currency"`
		Pattern  string `json:"pattern"`
	} `json:"format"`
	Validate *struct {
		Min *float64 `json:"min"`
		Max *float64 `json:"max"`
	} `json:"validate"`
	Calculate json.RawMessage   `json:"calculate"`
	Scripts   map[string]string `json:"scripts"`
}

// ruleOf reads a text field's rules back from what the engine lists:
// the AF number or date format and range, MaxLen, the flag and Hearth's
// validate script. Nil for a field that is not a text field. A format
// Hearth does not offer (a currency, a time, a phone number, a mask), a
// calculation, or a script it did not write makes the rules Custom.
func Of(f Listed) *FieldRules {
	if f.Type != "text" {
		return nil
	}
	r := FieldRules{Kind: "text", Required: f.Required, MaxChars: f.MaxLen}
	custom := func() *FieldRules {
		return &FieldRules{Kind: "text", Required: f.Required, MaxChars: f.MaxLen, Custom: true}
	}
	if len(f.Calculate) > 0 || f.Scripts["keystroke"] != "" || f.Scripts["format"] != "" {
		return custom()
	}
	if f.Format != nil {
		switch {
		case f.Format.Type == "number" && f.Format.Currency == "":
			r.Kind, r.Decimals = "number", f.Format.Decimals
		case f.Format.Type == "date" && dateFormats[f.Format.Pattern]:
			r.Kind, r.DateFormat = "date", f.Format.Pattern
		default:
			return custom()
		}
	}
	if f.Validate != nil {
		if r.Kind != "number" {
			return custom()
		}
		r.Min, r.Max = f.Validate.Min, f.Validate.Max
	}
	if js := f.Scripts["validate"]; js != "" {
		s, ok := ownScript(js)
		if !ok || (r.Kind != "text" && r.Kind != s.Kind) || (s.Kind == "date" && s.DateFormat != r.DateFormat) {
			return custom()
		}
		r.Kind, r.Earliest, r.Latest, r.Pattern, r.Hint, r.MaxWords = s.Kind, s.Earliest, s.Latest, s.Pattern, s.Hint, s.MaxWords
		if s.Kind == "date" {
			r.DateFormat = s.DateFormat
		}
		// Hearth's only if the rules it heads generate exactly it.
		n, err := r.Normal()
		if err != nil || n.Script() != js {
			return custom()
		}
		n.MaxChars = f.MaxLen
		return &n
	}
	n, err := r.Normal()
	if err != nil {
		return custom()
	}
	// MaxLen is kept as the file has it, whatever the kind.
	n.MaxChars = f.MaxLen
	return &n
}

// ownScript reads the rules heading a script Hearth wrote.
func ownScript(js string) (scriptRules, bool) {
	rest, ok := strings.CutPrefix(js, scriptHead)
	if !ok {
		return scriptRules{}, false
	}
	head, _, ok := strings.Cut(rest, " */\n")
	if !ok {
		return scriptRules{}, false
	}
	var s scriptRules
	if json.Unmarshal([]byte(head), &s) != nil {
		return scriptRules{}, false
	}
	return s, true
}

// rulesSteps are the engine steps that write normal rules r to field:
// the validate script first (or its removal), then the format, the
// range, MaxLen and the flag. A field has one validate action, so the
// range of a number, set after the script, replaces it, and the script
// of any other kind replaces a range left from before. Custom rules
// keep the field's own format and scripts: only MaxLen and the flag.
func steps(field string, r FieldRules, custom bool) []map[string]any {
	props := map[string]any{"field": field, "required": r.Required, "max_length": r.MaxChars}
	if custom {
		return []map[string]any{props}
	}
	script := map[string]any{"field": field, "event": "validate"}
	if js := r.Script(); js != "" {
		script["script"] = js
	}
	switch r.Kind {
	case "number":
		props["format"] = map[string]any{"type": "number", "decimals": r.Decimals, "separator": 1}
		if r.Min != nil || r.Max != nil {
			props["validate"] = map[string]any{"min": r.Min, "max": r.Max}
		}
	case "date":
		props["format"] = map[string]any{"type": "date", "pattern": r.DateFormat}
	default:
		props["format"] = "none"
	}
	return []map[string]any{script, props}
}

// Steps are the engine steps (on document doc) that write rules in to
// field: in made normal (refused when they cannot be written), the
// validate script first and the properties after, as steps writes them.
// Custom rules keep the field's own format and scripts and set only
// MaxLen and the flag.
func Steps(field string, in FieldRules, doc int) ([]pdfengine.Step, error) {
	custom := in.Custom
	if custom {
		in = FieldRules{Kind: "text", Required: in.Required, MaxChars: in.MaxChars}
	}
	r, err := in.Normal()
	if err != nil {
		return nil, err
	}
	var out []pdfengine.Step
	for k, args := range steps(field, r, custom) {
		args["doc"] = doc
		tool := "form_set_props"
		if k == 0 && !custom {
			tool = "form_set_script"
		}
		out = append(out, pdfengine.Step{Tool: tool, Args: args})
	}
	return out, nil
}
