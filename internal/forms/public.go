package forms

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/plaintext"
	"hearth/internal/scratch"
	"hearth/internal/tables"
)

// The fill page, /p/f/<token>: the server's own HTML with its stylesheet
// and its one small script inlined, so a phone paints the form from the
// first response, signed in or not; no web app is loaded for it. The
// page's policy is its own: nothing loads from anywhere, only the inlined
// style and script (by hash) run.
//
// A form that needs people signed in sends a visitor who is not to the
// web app's /forms/answer/<token>, which signs them in and comes back. A
// sent form answers with a redirect (303) to the page that thanks, so a
// reload never sends it twice.

//go:embed fill.html
var fillHTML string

//go:embed fill.css
var fillCSS string

//go:embed fill.js
var fillJS string

var fillTmpl = template.Must(template.New("f").Parse(fillHTML))

// fillCSP allows the inlined stylesheet and script by their hashes and
// nothing else; the form posts to its own address only.
func fillCSP(css template.CSS) string {
	h := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return "default-src 'none'; style-src " + h(string(css)) + "; script-src " + h(fillJS) +
		"; img-src 'self' data:; form-action 'self'; base-uri 'none'; require-trusted-types-for 'script'; frame-ancestors "
}

// The page's frames: none, but a space's page on Hearth's own address
// (?embed=1, the Spaces block that shows a form) may frame it.
const (
	framedByNone = "'none'"
	framedBySelf = "'self'"
)

// view is what the fill page and its messages show.
type view struct {
	Title string
	// CSS is the instance's colours (theming.PageLook) and the page's own;
	// Site its name, at the foot.
	CSS     template.CSS
	JS      template.JS
	Site    string
	Heading string
	Message string
	// Opens and OpensText: when a form not open yet opens, as the page's
	// script reads it (it shows the visitor's own time) and in UTC.
	Opens, OpensText string
	Again            string
	AgainLabel       string
	// The form.
	Description string
	As          string
	Preview     bool
	Editing     bool
	Edit        int64
	HasRequired bool
	Error       string
	CSRF        string
	Sections    []sectionView
	Rules       rulesModel
	// The thank-you.
	Thanks   string
	EditLink string
	// A quiz's score on the thank-you (Score "" for none), each keyed
	// question right or not; or, while the owner reviews, ScoreLater.
	Score      string
	Results    []resultView
	ScoreLater bool
	// Header is the header picture's address ("" for none).
	Header string
	// Embedded: drawn inside a space's page (?embed=1): no outer margins,
	// and the page tells the page around it its height.
	Embedded bool
}

// resultView is one keyed question on a quiz's thank-you page.
type resultView struct {
	Title string
	Right bool
}

type sectionView struct {
	ID, Title, Description string
	Number                 int
	Questions              []questionView
}

type choiceView struct {
	Value, Label string
	Checked      bool
}

type gridRowView struct {
	ID, Label, Name, Input string
	Choices                []choiceView
}

// rankView is one item of a ranking: its place (a select, so the page
// works without its script; the script moves the items and sets these).
type rankView struct {
	Label, Name, ID string
	Place           int
	Places          []int
}

type questionView struct {
	ID, Kind, Title, Help, Name, Input, Mode, Auto string
	Required, Group, Kept                          bool
	// Other: the choice Other with its line; OtherText what is on it.
	Other, OtherChecked bool
	OtherText           string
	// As is what a grid's rows or a ranking's items were as drawn (drawnAs).
	As                         string
	Items                      []rankView
	Text                       string
	Choices                    []choiceView
	Rows                       []gridRowView
	Min, Max, Pattern, Message string
	LowLabel, HighLabel        string
	Accept, Types, FileNote    string
	MaxMB                      int
	Problem                    string
}

// Described names what describes the question's field: its help and its
// problem.
func (q questionView) Described() string {
	out := q.ID + "-e"
	if q.Help != "" {
		out = q.ID + "-h " + out
	}
	return out
}

// rulesModel is what the page's script reads: the sections, their
// questions' kinds and rows, and the rules (fill.js).
type rulesModel struct {
	Sections []ruleSection `json:"sections"`
}

type ruleSection struct {
	ID        string         `json:"id"`
	ShowIf    *Rule          `json:"showIf,omitempty"`
	Questions []ruleQuestion `json:"questions"`
}

type ruleQuestion struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Rows   []string `json:"rows,omitempty"`
	ShowIf *Rule    `json:"showIf,omitempty"`
}

// Mount puts the fill page on mux. who finds the visitor of a request
// (the signed-in person and their session's CSRF token, or nobody):
// internal/httpapi, which keeps sessions.
func (s *Service) Mount(mux *http.ServeMux, who func(*http.Request) Visitor) {
	mux.HandleFunc("GET /p/f/{token}", func(w http.ResponseWriter, r *http.Request) { s.serveFill(w, r, who(r)) })
	mux.HandleFunc("POST /p/f/{token}", func(w http.ResponseWriter, r *http.Request) { s.serveSend(w, r, who(r)) })
	mux.HandleFunc("GET /p/f/{token}/header", func(w http.ResponseWriter, r *http.Request) { s.serveHeader(w, r, who(r)) })
}

func (s *Service) render(ctx context.Context, w http.ResponseWriter, status int, name string, d view) {
	look := s.d.Look.Of(ctx)
	d.CSS, d.JS, d.Site = template.CSS(look.CSS+fillCSS), template.JS(fillJS), look.Name
	if d.Title == "" {
		d.Title = d.Heading
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	framed := framedByNone
	if d.Embedded {
		framed = framedBySelf
	}
	h.Set("Content-Security-Policy", fillCSP(d.CSS)+framed)
	if d.Embedded {
		// The policy's frame-ancestors decides; the server's DENY would
		// refuse the space's page too.
		h.Set("X-Frame-Options", "SAMEORIGIN")
	}
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	if err := fillTmpl.ExecuteTemplate(w, name, d); err != nil {
		s.d.Log.Warn("forms page", "page", name, "err", err)
	}
}

// refuse answers a page that cannot be shown or taken: a visitor who
// must sign in goes to sign in; the rest read why.
func (s *Service) refuse(w http.ResponseWriter, r *http.Request, err error, title string) {
	if errors.Is(err, errSignIn) {
		http.Redirect(w, r, "/forms/answer/"+r.PathValue("token"), http.StatusSeeOther)
		return
	}
	if f, ok := fault.As(err); ok {
		heading := title
		if heading == "" || f.Status == http.StatusNotFound {
			heading = "Form"
		}
		s.render(r.Context(), w, f.Status, "message", view{Heading: heading, Message: f.Message, Embedded: embedded(r)})
		return
	}
	s.d.Log.ErrorContext(r.Context(), "forms: page failed", "err", err)
	s.render(r.Context(), w, http.StatusInternalServerError, "message", view{Heading: "Form", Message: "Something went wrong. Try again in a moment.", Embedded: embedded(r)})
}

// embedded says the page is drawn inside a space's page (?embed=1; a
// sent form posts back to the same address, so it carries it too).
func embedded(r *http.Request) bool { return r.URL.Query().Get("embed") == "1" }

// closedView is what a form that takes no answers says.
func closedView(f store.Form, now time.Time, embedded bool) view {
	d := view{Heading: f.Title, Message: errNotOpen.Message, Embedded: embedded}
	if f.State == StateOpen && f.OpensAt != nil && now.Before(*f.OpensAt) {
		at := f.OpensAt.UTC()
		d.Message, d.Opens, d.OpensText = "This form opens on", at.Format(time.RFC3339), at.Format("2 January 2006 at 15:04")+" UTC"
	}
	return d
}

// serveFill draws the form: to fill in, to change one's answer (a form
// that allows it, for someone who answered), to preview (a manager, a
// form not taking answers), or the thank-you after sending.
func (s *Service) serveFill(w http.ResponseWriter, r *http.Request, v Visitor) {
	ctx := r.Context()
	token := r.PathValue("token")
	e, err := s.reach(ctx, token, v)
	if err != nil {
		s.refuse(w, r, err, e.f.Title)
		return
	}
	base := "/p/f/" + token
	now := time.Now()
	mine, err := s.mine(ctx, e)
	if err != nil {
		s.refuse(w, r, err, e.f.Title)
		return
	}
	if r.URL.Query().Get("done") == "1" {
		d := view{Heading: e.f.Title, Thanks: e.f.Thanks}
		if mine.RowID != 0 && e.f.AllowEdit && taking(e.f.State, e.f.OpensAt, e.f.ClosesAt, now) {
			d.EditLink = base + "?edit=1"
		}
		if !e.f.OneEach && taking(e.f.State, e.f.OpensAt, e.f.ClosesAt, now) {
			d.Again, d.AgainLabel = base, "Send another answer"
		}
		sc, later, err := s.scoreOf(ctx, e, r.URL.Query().Get("r"))
		if err != nil {
			s.refuse(w, r, err, e.f.Title)
			return
		}
		d.ScoreLater = later
		if sc != nil {
			d.Score = strconv.Itoa(sc.Got) + " of " + strconv.Itoa(sc.Of) + " points"
			for _, q := range e.body.Questions() {
				if ok, keyed := sc.Right[q.ID]; keyed {
					d.Results = append(d.Results, resultView{Title: q.Title, Right: ok})
				}
			}
		}
		if d.Embedded = embedded(r); d.Embedded {
			// The links stay inside the space's page.
			if d.EditLink != "" {
				d.EditLink += "&embed=1"
			}
			if d.Again != "" {
				d.Again += "?embed=1"
			}
		}
		s.render(r.Context(), w, http.StatusOK, "done", d)
		return
	}
	preview := false
	if !taking(e.f.State, e.f.OpensAt, e.f.ClosesAt, now) {
		if !e.manager {
			s.render(r.Context(), w, http.StatusForbidden, "message", closedView(e.f, now, embedded(r)))
			return
		}
		preview = true
	}
	d := view{Heading: e.f.Title, Description: e.f.Description, Preview: preview, CSRF: v.CSRF, Header: s.headerOf(e, token),
		Embedded: embedded(r)}
	if e.as.ID != 0 {
		d.As = "Answering as " + e.as.Name
	}
	// Someone who answered: their answer to change where the form allows
	// it (at once on a form of one answer each, else from the thank-you's
	// link, ?edit=1); on a form of one answer each that does not, told it
	// is done.
	var ans Answers
	var kept map[string]bool
	if mine.RowID != 0 && !preview {
		switch {
		case e.f.AllowEdit && (e.f.OneEach || r.URL.Query().Get("edit") == "1"):
			if ans, kept, err = s.answersOf(ctx, e, mine.RowID); err != nil {
				s.refuse(w, r, err, e.f.Title)
				return
			}
			d.Editing, d.Edit = true, mine.RowID
		case e.f.OneEach:
			s.render(r.Context(), w, http.StatusOK, "message", view{Heading: e.f.Title, Message: errAnswered.Message, Embedded: embedded(r)})
			return
		}
	}
	if !preview && !d.Editing && e.f.MaxAnswers != nil {
		if n, err := store.New(s.d.Pool).CountFormAnswers(ctx, e.f.ID); err == nil && n >= int64(*e.f.MaxAnswers) {
			s.render(r.Context(), w, http.StatusForbidden, "message", view{Heading: e.f.Title, Message: errFull.Message, Embedded: embedded(r)})
			return
		}
	}
	s.fillView(&d, e.body, ans, kept, nil)
	s.render(r.Context(), w, http.StatusOK, "fill", d)
}

// answersOf is an answer's row read back as the form's answers, and the
// file questions that have a file.
func (s *Service) answersOf(ctx context.Context, e entry, row int64) (Answers, map[string]bool, error) {
	data, err := s.rowOf(ctx, e, row)
	if err != nil {
		return nil, nil, err
	}
	have, err := tables.Columns(ctx, store.New(s.d.Pool), e.f.TableID)
	if err != nil {
		return nil, nil, err
	}
	ans, kept := e.body.fromRow(data, keysOf(have))
	return ans, kept, nil
}

// rowOf is an answer's row values, read as the form's own (its
// respondent's, checked by the caller).
func (s *Service) rowOf(ctx context.Context, e entry, row int64) (map[string]any, error) {
	r, err := store.New(s.d.Pool).GetRow(ctx, store.GetRowParams{ID: row, TableID: e.f.TableID})
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	err = json.Unmarshal(r.Data, &out)
	return out, err
}

// strs is a stored list of choices (or one choice) as strings.
func strs(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// fillView fills d with the body's sections and questions, the answers
// given so far and what is wrong with them.
func (s *Service) fillView(d *view, b Body, ans Answers, kept map[string]bool, probs Problems) {
	d.Rules = rulesModel{}
	n := 0
	for si, sec := range b.Sections {
		sv := sectionView{ID: sec.ID, Title: sec.Title, Description: sec.Description, Number: si + 1}
		rs := ruleSection{ID: sec.ID, ShowIf: sec.ShowIf, Questions: []ruleQuestion{}}
		for qi := range sec.Questions {
			q := &sec.Questions[qi]
			n++
			d.HasRequired = d.HasRequired || q.Required
			sv.Questions = append(sv.Questions, questionOf(q, ans[q.ID], kept[q.ID], probs[q.ID]))
			rs.Questions = append(rs.Questions, ruleQuestion{ID: q.ID, Kind: q.Kind, Rows: q.Rows, ShowIf: q.ShowIf})
		}
		d.Sections = append(d.Sections, sv)
		d.Rules.Sections = append(d.Rules.Sections, rs)
	}
}

// questionOf is one question as the page draws it, with its answer.
func questionOf(q *Question, v Value, kept bool, problem string) questionView {
	qv := questionView{ID: q.ID, Kind: q.Kind, Title: q.Title, Help: q.Help, Required: q.Required, Name: "q." + q.ID,
		Text: v.Text, Problem: problem, Pattern: q.Pattern, Message: q.Message, LowLabel: q.LowLabel, HighLabel: q.HighLabel, Kept: kept}
	if q.Min != nil {
		qv.Min = fmtNum(*q.Min)
	}
	if q.Max != nil {
		qv.Max = fmtNum(*q.Max)
	}
	choices := func(values []string, picked func(string) bool) []choiceView {
		out := make([]choiceView, len(values))
		for i, c := range values {
			out[i] = choiceView{Value: c, Label: c, Checked: picked(c)}
		}
		return out
	}
	isText := func(c string) bool { return v.Text == c }
	switch q.Kind {
	case KindShort:
		qv.Input = "text"
	case KindNumber:
		qv.Input, qv.Mode = "text", "decimal"
		if q.Min != nil && *q.Min < 0 {
			// A phone's number keypad has no minus.
			qv.Mode = ""
		}
	case KindEmail:
		qv.Input, qv.Mode, qv.Auto = "email", "email", "email"
	case KindPhone:
		qv.Input, qv.Auto = "tel", "tel"
	case KindDate:
		qv.Input = "date"
	case KindTime:
		qv.Input = "time"
	case KindDropdown:
		qv.Choices = choices(q.Choices, isText)
	case KindSingle:
		qv.Group, qv.Input, qv.Choices = true, "radio", choices(q.Choices, isText)
		qv.Other, qv.OtherText, qv.OtherChecked = q.Other, v.Other, v.Text == OtherChoice
	case KindMultiple:
		qv.Group, qv.Input = true, "checkbox"
		qv.Choices = choices(q.Choices, func(c string) bool { return slices.Contains(v.List, c) })
		qv.Other, qv.OtherText, qv.OtherChecked = q.Other, v.Other, slices.Contains(v.List, OtherChoice)
	case KindRanking:
		qv.Group, qv.As = true, drawnAs(q)
		qv.Items = rankItems(q, v.List)
	case KindScale, KindRating:
		lo, hi := 1, 5
		if q.Kind == KindScale {
			lo, hi = int(*q.Min), int(*q.Max)
		}
		var steps []string
		for i := lo; i <= hi; i++ {
			steps = append(steps, strconv.Itoa(i))
		}
		qv.Group, qv.Choices = true, choices(steps, isText)
		if q.Kind == KindRating {
			for i := range qv.Choices {
				qv.Choices[i].Label = strings.Repeat("★", i+1)
			}
		}
	case KindGrid:
		qv.Group, qv.As, qv.Choices = true, drawnAs(q), choices(q.Choices, func(string) bool { return false })
		input := "radio"
		if q.Multiple {
			input = "checkbox"
		}
		for i, r := range q.Rows {
			got := v.Rows[r]
			qv.Rows = append(qv.Rows, gridRowView{ID: q.ID + "-r" + strconv.Itoa(i), Label: r, Name: "q." + q.ID + "." + strconv.Itoa(i), Input: input,
				Choices: choices(q.Choices, func(c string) bool {
					for _, x := range got {
						if x == c {
							return true
						}
					}
					return false
				})})
		}
	case KindFile:
		qv.MaxMB = q.MaxMB
		qv.Types = strings.Join(q.Types, ",")
		if len(q.Types) > 0 {
			qv.Accept = "." + strings.Join(q.Types, ",.")
		}
		note := "Up to " + strconv.Itoa(q.MaxMB) + " MB"
		if len(q.Types) > 0 {
			note = strings.ToUpper(strings.Join(q.Types, ", ")) + ", up to " + strconv.Itoa(q.MaxMB) + " MB"
		}
		if kept {
			note += ". A file was sent; choose another to replace it"
		}
		qv.FileNote = note
	}
	return qv
}

// parts are what a grid's rows (their columns, which stay with a row that
// is renamed) or a ranking's items are known by.
func parts(q *Question) []string {
	if q.Kind != KindGrid {
		return q.Choices
	}
	if len(q.Columns) != len(q.Rows) {
		return q.Rows // not published yet
	}
	out := make([]string, len(q.Columns))
	for i, c := range q.Columns {
		out[i] = strconv.FormatInt(c, 10)
	}
	return out
}

// drawnAs goes with the page: its inputs are named by place, and the form
// may be changed while somebody fills it in.
func drawnAs(q *Question) string {
	b, _ := json.Marshal(parts(q)) // strings: cannot fail
	return string(b)
}

// partOf is where the part sent by its place on the page stands now, -1
// when it is there no more. drawn is what the page had, nil if it did not
// say.
func partOf(q *Question, drawn []string, place string) int {
	now := parts(q)
	i, err := strconv.Atoi(place)
	if err != nil || i < 0 || drawn == nil && i >= len(now) || drawn != nil && i >= len(drawn) {
		return -1
	}
	if drawn == nil {
		return i
	}
	return slices.Index(now, drawn[i])
}

// rankItems are a ranking's items as the page draws them: in the order
// given (a sent or kept answer; items new since then come last, those gone
// are left out), else in the question's order with no place chosen yet (the
// script then takes the order shown).
func rankItems(q *Question, given []string) []rankView {
	places := make([]int, len(q.Choices))
	for i := range places {
		places[i] = i + 1
	}
	var order []string
	for _, item := range given {
		if slices.Contains(q.Choices, item) {
			order = append(order, item)
		}
	}
	ranked := len(order) > 0
	for _, item := range q.Choices {
		if !slices.Contains(order, item) {
			order = append(order, item)
		}
	}
	out := make([]rankView, 0, len(order))
	for i, item := range order {
		at := slices.Index(q.Choices, item)
		rv := rankView{Label: item, Name: "q." + q.ID + "." + strconv.Itoa(at), ID: q.ID + "-k" + strconv.Itoa(at), Places: places}
		if ranked {
			rv.Place = i + 1
		}
		out = append(out, rv)
	}
	return out
}

// serveSend takes a sent form: its answers read (files into the scratch
// folder), checked, kept; the page again with what is wrong, or the
// thank-you.
func (s *Service) serveSend(w http.ResponseWriter, r *http.Request, v Visitor) {
	ctx := r.Context()
	token := r.PathValue("token")
	e, err := s.reach(ctx, token, v)
	if err != nil {
		s.refuse(w, r, err, e.f.Title)
		return
	}
	// A cross-site post is never an answer: the page posts to itself.
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		s.render(r.Context(), w, http.StatusForbidden, "message", view{Heading: e.f.Title, Message: "Open the form and send it from there.", Embedded: embedded(r)})
		return
	}
	// Whether an answer can be taken at all is decided before anything
	// sent is read: a closed, full or answered form, or a public link at
	// its limit, refuses without spooling a byte of an upload.
	if err := s.preflight(ctx, e); err != nil {
		s.refuse(w, r, err, e.f.Title)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody(e.body))
	ans, ups, form, err := readSent(r, e.body)
	defer dropUploads(ups)
	if err != nil {
		s.render(r.Context(), w, http.StatusRequestEntityTooLarge, "message", view{Heading: e.f.Title, Message: "What was sent is too large.", Embedded: embedded(r)})
		return
	}
	// A signed-in answer carries the page's token from the person's own
	// session, so another site cannot answer in their name.
	if e.as.ID != 0 && subtle.ConstantTimeCompare([]byte(form["csrf"]), []byte(v.CSRF)) != 1 {
		s.render(r.Context(), w, http.StatusForbidden, "message", view{Heading: e.f.Title, Message: "Reload the form and send it again.", Embedded: embedded(r)})
		return
	}
	edit, _ := strconv.ParseInt(form["edit"], 10, 64)
	var prev map[string]any
	if edit != 0 {
		// Only one's own answer is read back (for its files), and anyone
		// else's is refused before it is: nothing of it reaches the page.
		if !s.ownAnswer(ctx, e, edit) {
			s.refuse(w, r, errNotForYou, e.f.Title)
			return
		}
		if prev, err = s.rowOf(ctx, e, edit); err != nil {
			s.refuse(w, r, err, e.f.Title)
			return
		}
	}
	taken, probs, err := s.take(ctx, e, ans, ups, edit, prev)
	for tries := 1; errors.Is(err, errFormMoved) && tries < 3; tries++ {
		// The form was saved between reading it and taking the answer
		// (a change of its table's columns in Tables is taken under the
		// lock, answering): the answer is taken again against the form as
		// it is now. Only what is wrong with the
		// answers themselves goes back to the person (before, every
		// answer sent while the owner's editor saved came back with "The
		// form changed", to be sent again).
		again, rerr := s.reach(ctx, token, v)
		if rerr != nil {
			err = rerr
			break
		}
		e = again
		taken, probs, err = s.take(ctx, e, ans, ups, edit, prev)
	}
	if err != nil {
		f, ok := fault.As(err)
		if !ok {
			s.refuse(w, r, err, e.f.Title)
			return
		}
		d := view{Heading: e.f.Title, Description: e.f.Description, CSRF: v.CSRF, Error: f.Message, Editing: edit != 0, Edit: edit,
			Header: s.headerOf(e, token), Embedded: embedded(r) || form["embed"] == "1"}
		if e.as.ID != 0 {
			d.As = "Answering as " + e.as.Name
		}
		kept := map[string]bool{}
		if edit != 0 {
			_, kept, _ = s.answersOf(ctx, e, edit)
		}
		s.fillView(&d, e.body, ans, kept, probs)
		s.render(r.Context(), w, f.Status, "fill", d)
		return
	}
	done := "/p/f/" + token + "?done=1"
	if taken.Receipt != "" {
		done += "&r=" + taken.Receipt
	}
	if form["embed"] == "1" {
		done += "&embed=1"
	}
	http.Redirect(w, r, done, http.StatusSeeOther)
}

// preflight decides, before a sent form is read, whether it can be an
// answer: the form takes answers now and, unless the person may be
// changing their own answer, is not full and not already answered by
// them (the gate, which runs again under the form's lock); a public
// link's submission is counted against its limit here, once.
func (s *Service) preflight(ctx context.Context, e entry) error {
	if !taking(e.f.State, e.f.OpensAt, e.f.ClosesAt, time.Now()) {
		return errNotOpen
	}
	mine, err := s.mine(ctx, e)
	if err != nil {
		return err
	}
	if !(mine.RowID != 0 && e.f.AllowEdit) {
		if err := gate(ctx, store.New(s.d.Pool), e.f, e.as, 0, time.Now()); err != nil {
			return err
		}
	}
	if e.link.ID != 0 && !s.d.Links.Allow(ctx, e.link) {
		return errLimited
	}
	return nil
}

// ownAnswer says whether a row is the visitor's own answer to this form.
func (s *Service) ownAnswer(ctx context.Context, e entry, row int64) bool {
	a, err := store.New(s.d.Pool).FormAnswer(ctx, row)
	return err == nil && a.FormID == e.f.ID && e.as.ID != 0 && a.RespondentID != nil && *a.RespondentID == e.as.ID
}

// maxBody is the most a sent form may hold: its files at their largest
// and a megabyte of answers.
func maxBody(b Body) int64 {
	n := int64(1 << 20)
	for _, q := range b.Questions() {
		if q.Kind == KindFile {
			n += int64(q.MaxMB)<<20 + 64<<10
		}
	}
	return n
}

// readSent reads a sent form: the answers by question (fields named
// q.<id>, a grid's rows q.<id>.<row>, and q.<id>.as: what the rows were), each file into the scratch folder
// (cut at its question's limit plus one byte, so a larger one is seen as
// such), and the page's own fields (csrf, edit). Fields of no question
// are ignored.
func readSent(r *http.Request, b Body) (Answers, map[string]Upload, map[string]string, error) {
	ans, ups, form := Answers{}, map[string]Upload{}, map[string]string{}
	byID := map[string]*Question{}
	for _, q := range b.Questions() {
		byID[q.ID] = q
	}
	// places: a ranking's items by their index, each with the place sent
	// (q.<id>.<item>), made into the ordered list at the end.
	places := map[string]map[int]string{}
	drawn := map[string][]string{}
	add := func(name, val string) {
		if name == "csrf" || name == "edit" || name == "embed" {
			form[name] = val
			return
		}
		val = plaintext.Typed(val)
		rest, ok := strings.CutPrefix(name, "q.")
		if !ok {
			return
		}
		id, row, isRow := strings.Cut(rest, ".")
		q := byID[id]
		if q == nil || q.Kind == KindFile {
			return
		}
		v := ans[id]
		switch {
		case q.Other && isRow && row == "other":
			v.Other = val
		case isRow && row == "as" && (q.Kind == KindRanking || q.Kind == KindGrid):
			var as []string
			if json.Unmarshal([]byte(val), &as) == nil {
				drawn[id] = as
			}
			return
		case q.Kind == KindRanking && isRow:
			i := partOf(q, drawn[id], row)
			if i < 0 {
				return
			}
			if places[id] == nil {
				places[id] = map[int]string{}
			}
			places[id][i] = strings.TrimSpace(val)
			return
		case q.Kind == KindGrid && isRow:
			i := partOf(q, drawn[id], row)
			if i < 0 {
				return
			}
			if v.Rows == nil {
				v.Rows = map[string][]string{}
			}
			v.Rows[q.Rows[i]] = append(v.Rows[q.Rows[i]], val)
		case q.Kind == KindMultiple:
			v.List = append(v.List, val)
		case isRow:
			return
		default:
			v.Text = val
			if numeric(q.Kind) && strings.TrimSpace(val) != "" {
				if f, err := readNum(val); err == nil {
					v.Num = &f
				}
			}
		}
		ans[id] = v
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseForm(); err != nil {
			return ans, ups, form, err
		}
		// What the rows were comes before the answers, as on the page.
		for _, as := range []bool{true, false} {
			for k, vs := range r.PostForm {
				if strings.HasSuffix(k, ".as") == as {
					for _, x := range vs {
						add(k, x)
					}
				}
			}
		}
		ranked(ans, places, byID)
		return ans, ups, form, nil
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return ans, ups, form, err
	}
	text := int64(0)
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			ranked(ans, places, byID)
			return ans, ups, form, nil
		}
		if err != nil {
			return ans, ups, form, err
		}
		name := p.FormName()
		if p.FileName() == "" {
			b, err := io.ReadAll(io.LimitReader(p, 64<<10))
			if err != nil {
				return ans, ups, form, err
			}
			if text += int64(len(b)); text > 1<<20 {
				return ans, ups, form, errors.New("forms: too much text")
			}
			add(name, string(b))
			continue
		}
		id, _ := strings.CutPrefix(name, "q.")
		q := byID[id]
		if q == nil || q.Kind != KindFile {
			continue
		}
		up, err := spool(p, int64(q.MaxMB)<<20)
		if err != nil {
			return ans, ups, form, err
		}
		if up.Size == 0 {
			// An empty file field: no file chosen.
			os.Remove(up.Path)
			continue
		}
		if old, ok := ups[id]; ok {
			os.Remove(old.Path)
		}
		ups[id] = up
		v := ans[id]
		v.Text = up.Name
		ans[id] = v
	}
}

// ranked makes each ranking's sent places into its answer, the items in
// order of their places. Places that are not each of 1 to n once (one
// left out, one twice, not a number) leave the list short, which the
// check says is not a whole ranking; no place at all is no answer.
func ranked(ans Answers, places map[string]map[int]string, byID map[string]*Question) {
	for id, got := range places {
		q := byID[id]
		slots := make([]string, len(q.Choices))
		given := false
		for i, p := range got {
			if p == "" {
				continue
			}
			given = true
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > len(slots) || slots[n-1] != "" {
				continue
			}
			slots[n-1] = q.Choices[i]
		}
		if !given {
			continue
		}
		v := ans[id]
		v.List = slices.DeleteFunc(slots, func(s string) bool { return s == "" })
		ans[id] = v
	}
}

// spool copies one sent file into the scratch folder, at most limit plus
// one byte.
func spool(p *multipart.Part, limit int64) (Upload, error) {
	f, err := os.CreateTemp("", scratch.Prefix+"form-*")
	if err != nil {
		return Upload{}, err
	}
	n, err := io.Copy(f, io.LimitReader(p, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return Upload{}, err
	}
	return Upload{Name: p.FileName(), Path: f.Name(), Size: n}, nil
}

// dropUploads removes the spooled files once the request is done.
func dropUploads(ups map[string]Upload) {
	for _, u := range ups {
		os.Remove(u.Path)
	}
}
