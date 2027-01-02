package forms

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/mail"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notifications"
	"hearth/internal/publink"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// Taking an answer: who may answer (the audience), whether the form takes
// answers now, the answers checked against the questions that are asked,
// uploads into the owner's Files, then one row of the table, written by
// the engine (tables.AddRows) through an Open of Forms' own. That Open
// locks the form's row inside the engine's transaction and decides there
// whether one more answer is taken (the limit, one each), so two answers
// at once cannot both be the last; the form_answers row is written by the
// engine's hook in the same transaction, so a row is never an answer
// without its record or the other way round.

// Visitor is who opened a form's page: nobody (ID 0), or a signed-in
// person with their session's CSRF token (a signed-in answer must carry
// it back).
type Visitor struct {
	ID    int64
	Name  string
	Guest bool
	CSRF  string
}

// Upload is a file sent for a file question, waiting in the scratch
// folder (os.TempDir) until the answer is taken.
type Upload struct {
	Name string
	Path string
	Size int64
}

// entry is a form as a visitor reaches it.
type entry struct {
	f     store.Form
	owner int64
	body  Body
	// manager: the visitor may edit the form (a preview of a draft).
	manager bool
	// as is who the answer is made by: nobody on a form anyone answers,
	// else the visitor.
	as tables.Actor
	// link is the form's public link, on a form anyone answers.
	link publink.Link
}

// Refusals a visitor reads on the fill page.
var (
	errNoForm     = fault.New(404, "form_not_found", "This form does not exist.")
	errNotOpen    = fault.New(403, "form_not_open", "This form is not taking answers.")
	errFull       = fault.New(403, "form_full", "This form has all the answers it takes.")
	errAnswered   = fault.New(409, "form_answered", "You have already answered this form.")
	errSignIn     = fault.New(401, "form_sign_in", "Sign in to answer this form.")
	errNotForYou  = fault.New(403, "form_not_for_you", "This form is for other people.")
	errFormMoved  = fault.Conflict("form_changed", "The form changed while you were answering it. Check your answers and send them again.")
	errLimited    = fault.New(429, "form_busy", "This form is taking many answers at once. Try again in a few minutes.")
	errBadAnswers = fault.Invalid("form_answers", "Check the answers marked below.")
)

// reach finds the form a token names and whether the visitor may answer
// it: anyone with the link (while its public link works), every member,
// or the people chosen; a manager may always open it, to preview it.
func (s *Service) reach(ctx context.Context, token string, v Visitor) (entry, error) {
	q := store.New(s.d.Pool)
	r, err := q.FormByToken(ctx, token)
	if db.NotFound(err) || err == nil && r.OwnerID == 0 {
		return entry{}, errNoForm
	}
	if err != nil {
		return entry{}, err
	}
	e := entry{f: r.Form, owner: r.OwnerID}
	if err := jsonBody(r.Form.Body, &e.body); err != nil {
		return entry{}, err
	}
	if v.ID != 0 {
		_, a, err := s.d.Tables.Open(tables.Actor{ID: v.ID, Name: v.Name, Guest: v.Guest}, r.Form.TableID)(ctx, q)
		if err != nil && !errors.Is(err, fault.NotFound) {
			return entry{}, err
		}
		e.manager = err == nil && a.Level >= acl.Edit
	}
	switch r.Form.Audience {
	case AudienceAnyone:
		l, err := s.d.Links.Open(ctx, token, publink.KindForm, "")
		if err != nil && !e.manager {
			// The link no longer works under its maker's policy (or is
			// gone): a stranger learns no more than "not found".
			return entry{}, errNoForm
		}
		e.link = l
		return e, nil
	case AudienceSignedIn:
		if v.ID == 0 {
			return e, errSignIn
		}
		if v.Guest && !e.manager {
			return e, errNotForYou
		}
	case AudiencePeople:
		if v.ID == 0 {
			return e, errSignIn
		}
		if !e.manager {
			ok := false
			if r.Form.AnswerScopeID != nil {
				lv, err := acl.Levels(ctx, q, acl.Subject{ID: v.ID, Guest: v.Guest}, []int64{*r.Form.AnswerScopeID})
				if err != nil {
					return entry{}, err
				}
				ok = lv[*r.Form.AnswerScopeID] >= acl.Read
			}
			if !ok {
				return e, errNotForYou
			}
		}
	}
	e.as = tables.Actor{ID: v.ID, Name: v.Name, Guest: v.Guest}
	return e, nil
}

// mine is the visitor's latest answer to a signed-in form (0: none).
func (s *Service) mine(ctx context.Context, e entry) (store.FormAnswerOfRow, error) {
	if e.as.ID == 0 {
		return store.FormAnswerOfRow{}, nil
	}
	r, err := store.New(s.d.Pool).FormAnswerOf(ctx, store.FormAnswerOfParams{FormID: e.f.ID, RespondentID: &e.as.ID})
	if db.NotFound(err) {
		return store.FormAnswerOfRow{}, nil
	}
	return r, err
}

// gate decides, under the form's lock, whether an answer is taken: a new
// one (edit 0) while the form takes answers, below its limit and, on a
// form of one answer each, the person's first; a change of one's own
// answer while the form takes answers and allows it.
func gate(ctx context.Context, q *store.Queries, f store.Form, as tables.Actor, edit int64, now time.Time) error {
	if !taking(f.State, f.OpensAt, f.ClosesAt, now) {
		return errNotOpen
	}
	if edit != 0 {
		a, err := q.FormAnswer(ctx, edit)
		if db.NotFound(err) || err == nil && (!f.AllowEdit || a.FormID != f.ID || as.ID == 0 || a.RespondentID == nil || *a.RespondentID != as.ID) {
			return errNotForYou
		}
		return err
	}
	if f.MaxAnswers != nil {
		n, err := q.CountFormAnswers(ctx, f.ID)
		if err != nil {
			return err
		}
		if n >= int64(*f.MaxAnswers) {
			return errFull
		}
	}
	if f.OneEach && as.ID != 0 {
		_, err := q.FormAnswerOf(ctx, store.FormAnswerOfParams{FormID: f.ID, RespondentID: &as.ID})
		if err == nil {
			return errAnswered
		}
		if !db.NotFound(err) {
			return err
		}
	}
	return nil
}

// answering is the engine's Open for one answer: the form locked, its
// version still the one the answers were checked against, and the gate
// passed; the answer is made by e.as with edit rights, the hook records
// it, and its row's values are made by values from the table's columns
// as they are under the engine's lock (tables.Access.Values). A column
// deleted, made again or given other choices in Tables while the answer
// waited is so taken as it is now: the answer is neither refused nor
// written under a key no column has (before, such an answer was refused
// as "The form changed" once three tries had each met a newer change).
// A form saved meanwhile is errFormMoved, which serveSend answers by
// checking the answer again against the form as it is now.
func (s *Service) answering(e entry, edit int64, values func([]cols.Column) map[string]any, hook *answerHook) tables.Open {
	return func(ctx context.Context, q *store.Queries) (store.TblTable, tables.Access, error) {
		f, err := q.LockForm(ctx, e.f.ID)
		if db.NotFound(err) {
			return store.TblTable{}, tables.Access{}, errNoForm
		}
		if err != nil {
			return store.TblTable{}, tables.Access{}, err
		}
		if f.Version != e.f.Version {
			return store.TblTable{}, tables.Access{}, errFormMoved
		}
		if err := gate(ctx, q, f, e.as, edit, time.Now()); err != nil {
			return store.TblTable{}, tables.Access{}, err
		}
		t, err := q.GetTable(ctx, f.TableID)
		if err != nil {
			return t, tables.Access{}, err
		}
		return t, tables.Access{Actor: e.as, Level: acl.Edit, Hooks: hook, Unrequired: true, Values: values}, nil
	}
}

// answerHook records an answer with its row, in the engine's
// transaction, and tells the owner of a new one once it has committed.
type answerHook struct {
	s *Service
	e entry
	// receipt is a new quiz answer's receipt (nil: none).
	receipt *string
}

// RowWritten is tables.Hooks.
func (h *answerHook) RowWritten(ctx context.Context, q *store.Queries, t store.TblTable, a tables.Access, w tables.Write) (func(), error) {
	switch w.Kind {
	case "add":
		// Who answered, and their name as it is now: the name stays with
		// the answer when the account is deleted (respondent_id goes
		// NULL). A form for anyone with the link records neither (reach
		// leaves e.as empty for it).
		var who *int64
		var name *string
		if h.e.as.ID != 0 {
			who = &h.e.as.ID
			if h.e.as.Name != "" {
				name = &h.e.as.Name
			}
		}
		if err := q.AddFormAnswer(ctx, store.AddFormAnswerParams{RowID: w.Row.ID, FormID: h.e.f.ID, RespondentID: who, RespondentName: name, Receipt: h.receipt}); err != nil {
			return nil, err
		}
		subject := "New answer to “" + h.e.f.Title + "”"
		link := "/forms/" + strconv.FormatInt(h.e.f.ID, 10) + "/answers"
		tell, err := h.s.d.Notes.Notify(ctx, q, h.e.owner, notifications.KindForms, subject, link)
		if err != nil {
			return nil, err
		}
		mail := h.e.f.NotifyMail
		return func() {
			tell()
			if mail {
				h.s.d.Notes.MailTo(ctx, h.e.owner, subject, link, "You can stop these mails in the form's settings.")
			}
		}, nil
	case "change":
		return nil, q.TouchFormAnswer(ctx, w.Row.ID)
	}
	return nil, nil
}

// Problems are what is wrong with answers, by question id.
type Problems map[string]string

var (
	timeShape  = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	phoneShape = regexp.MustCompile(`^[0-9+()./ -]{3,40}$`)
)

// Messages a visitor reads under a question.
const (
	msgRequired = "This question needs an answer."
	msgEveryRow = "Answer every row."
	msgNumber   = "Enter a number."
	msgWhole    = "Choose a whole number from the scale."
	msgEmail    = "Enter an email address, such as name@example.com."
	msgPhone    = "Enter a phone number."
	msgDate     = "Enter a date."
	msgTime     = "Enter a time."
	msgChoice   = "Choose one of the choices."
	msgShape    = "Enter an answer in the form this question asks for."
	msgFileType = "This kind of file is not taken here."
	msgFileSize = "The file is too large."
	msgOther    = "Say what your other answer is."
	msgRank     = "Put every item in order."
)

// maxOther is the most characters of the words beside Other.
const maxOther = 500

// fmtNum writes a bound as people read it: 5, 2.5.
func fmtNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// CheckAnswers checks answers against the questions asked (the rules decide
// which), and gives back what is wrong, by question. Answers to questions
// not asked are not checked: they are dropped (row).
func (b *Body) CheckAnswers(ans Answers, ups map[string]Upload, keptFiles map[string]bool) (map[string]bool, Problems) {
	// A choice sent twice is one choice (it counts once towards "at
	// least", and is kept once).
	for id, v := range ans {
		if len(v.List) > 1 {
			seen := map[string]bool{}
			v.List = slices.DeleteFunc(slices.Clone(v.List), func(x string) bool { dup := seen[x]; seen[x] = true; return dup })
			ans[id] = v
		}
	}
	shown := b.Shown(withFiles(ans, keptFiles))
	probs := Problems{}
	for _, q := range b.Questions() {
		if !shown[q.ID] {
			continue
		}
		v := ans[q.ID]
		if q.Kind == KindFile {
			up, has := ups[q.ID]
			if !has {
				if q.Required && !keptFiles[q.ID] {
					probs[q.ID] = msgRequired
				}
				continue
			}
			if msg := checkFile(q, up); msg != "" {
				probs[q.ID] = msg
			}
			continue
		}
		if v.Empty() {
			if q.Required {
				probs[q.ID] = msgRequired
			}
			continue
		}
		if msg := checkValue(q, v); msg != "" {
			probs[q.ID] = msg
		}
	}
	return shown, probs
}

// withFiles is the answers with each file already sent as one: a file is
// an answer for the rules, as on the page (fill.js reads it as given).
func withFiles(ans Answers, kept map[string]bool) Answers {
	if len(kept) == 0 {
		return ans
	}
	out := make(Answers, len(ans)+len(kept))
	for id, v := range ans {
		out[id] = v
	}
	for id, has := range kept {
		if has && out[id].Empty() {
			out[id] = Value{Text: "kept"}
		}
	}
	return out
}

// checkValue is what is wrong with an answer given to q ("" for nothing).
func checkValue(q *Question, v Value) string {
	text := strings.TrimSpace(v.Text)
	length := utf8.RuneCountInString(text)
	switch q.Kind {
	case KindShort, KindLong:
		most := 1000
		if q.Kind == KindLong {
			most = 10000
		}
		if q.Max != nil && int(*q.Max) < most {
			most = int(*q.Max)
		}
		if length > most {
			return "Use at most " + strconv.Itoa(most) + " characters."
		}
		if q.Min != nil && length < int(*q.Min) {
			return "Use at least " + fmtNum(*q.Min) + " characters."
		}
		if q.Pattern != "" {
			if re, err := regexp.Compile(`^(?:` + q.Pattern + `)$`); err == nil && !re.MatchString(text) {
				if q.Message != "" {
					return q.Message
				}
				return msgShape
			}
		}
	case KindNumber:
		if v.Num == nil || math.IsNaN(*v.Num) || math.IsInf(*v.Num, 0) {
			return msgNumber
		}
		if q.Min != nil && *v.Num < *q.Min {
			return "Enter " + fmtNum(*q.Min) + " or more."
		}
		if q.Max != nil && *v.Num > *q.Max {
			return "Enter " + fmtNum(*q.Max) + " or less."
		}
	case KindScale, KindRating:
		lo, hi := 1.0, 5.0
		if q.Kind == KindScale {
			lo, hi = *q.Min, *q.Max
		}
		if v.Num == nil || *v.Num != math.Trunc(*v.Num) || *v.Num < lo || *v.Num > hi {
			return msgWhole
		}
	case KindEmail:
		if a, err := mail.ParseAddress(text); err != nil || a.Address != text || length > 254 {
			return msgEmail
		}
	case KindPhone:
		if !phoneShape.MatchString(text) {
			return msgPhone
		}
	case KindDate:
		if _, err := time.Parse("2006-01-02", text); err != nil {
			return msgDate
		}
	case KindTime:
		if !timeShape.MatchString(text) {
			return msgTime
		}
	case KindSingle, KindDropdown:
		if !slices.Contains(q.choiceList(), text) {
			return msgChoice
		}
		if q.Other && text == OtherChoice {
			return checkOther(v.Other)
		}
	case KindMultiple:
		for _, c := range v.List {
			if !slices.Contains(q.choiceList(), c) {
				return msgChoice
			}
		}
		if q.Other && slices.Contains(v.List, OtherChoice) {
			if msg := checkOther(v.Other); msg != "" {
				return msg
			}
		}
		n := len(v.List)
		if q.Min != nil && n < int(*q.Min) {
			return "Choose at least " + fmtNum(*q.Min) + "."
		}
		if q.Max != nil && n > int(*q.Max) {
			return "Choose at most " + fmtNum(*q.Max) + "."
		}
	case KindRanking:
		// Every item once, in an order: a ranking half made is no answer
		// (duplicates were dropped above, so they show as missing items).
		if len(v.List) != len(q.Choices) {
			return msgRank
		}
		for _, c := range v.List {
			if !slices.Contains(q.Choices, c) {
				return msgRank
			}
		}
	case KindGrid:
		for _, r := range q.Rows {
			got := v.Rows[r]
			if len(got) == 0 {
				if q.Required {
					return msgEveryRow
				}
				continue
			}
			if !q.Multiple && len(got) > 1 {
				return msgChoice
			}
			for _, c := range got {
				if !slices.Contains(q.Choices, c) {
					return msgChoice
				}
			}
		}
	}
	return ""
}

// checkOther is what is wrong with the words beside Other ("" for
// nothing): something must be said, and not a page of it.
func checkOther(s string) string {
	n := utf8.RuneCountInString(strings.TrimSpace(s))
	if n == 0 {
		return msgOther
	}
	if n > maxOther {
		return "Use at most " + strconv.Itoa(maxOther) + " characters."
	}
	return ""
}

// checkFile is what is wrong with a file sent for q ("" for nothing).
func checkFile(q *Question, up Upload) string {
	if len(q.Types) > 0 {
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(up.Name), "."))
		if !slices.Contains(q.Types, ext) {
			return msgFileType
		}
	}
	if up.Size > int64(q.MaxMB)<<20 {
		return msgFileSize
	}
	return ""
}

// row is the answers as the table's row: each asked question's value
// under its column's key, nil for one not asked or not answered (an
// answer changed clears what it no longer says). A file question with no
// new file keeps its value (it is left out). The Respondent column holds
// who answered, on a signed-in form. A question whose column is gone
// (deleted in Tables since the form was saved) is left out: the rest of
// the answer is kept, and the owner is told on the form (attention).
func (b *Body) row(ans Answers, shown map[string]bool, keys map[int64]string, fileURLs map[string]string, who string) map[string]any {
	out := map[string]any{}
	if who != "" {
		out["title"] = who
	}
	for _, q := range b.Questions() {
		key := func(i int) (string, bool) {
			if i >= len(q.Columns) {
				return "", false
			}
			k, ok := keys[q.Columns[i]]
			return k, ok
		}
		v := ans[q.ID]
		asked := shown[q.ID]
		if q.Kind == KindGrid {
			for i, r := range q.Rows {
				k, ok := key(i)
				if !ok {
					continue
				}
				got := v.Rows[r]
				switch {
				case !asked || len(got) == 0:
					out[k] = nil
				case q.Multiple:
					out[k] = toAny(got)
				default:
					out[k] = got[0]
				}
			}
			continue
		}
		if q.Other {
			// The words beside Other, kept only while Other is chosen.
			if k, ok := key(1); ok {
				chosen := v.Text == OtherChoice || slices.Contains(v.List, OtherChoice)
				if asked && chosen {
					out[k] = strings.TrimSpace(v.Other)
				} else {
					out[k] = nil
				}
			}
		}
		k, ok := key(0)
		if !ok {
			continue
		}
		switch {
		case q.Kind == KindFile:
			if u, ok := fileURLs[q.ID]; ok && asked {
				out[k] = u
			} else if !asked {
				out[k] = nil
			}
		case !asked || v.Empty():
			out[k] = nil
		case q.Kind == KindMultiple || q.Kind == KindRanking:
			out[k] = toAny(v.List)
		case v.Num != nil:
			out[k] = *v.Num
		default:
			out[k] = strings.TrimSpace(v.Text)
		}
	}
	return out
}

// fit leaves out of a row what its table's columns no longer take: a
// value its column (changed in Tables: a choice taken away) refuses, and
// a key with no column. The form checked the answer by its own
// questions; the table must not refuse the person for the owner's edit.
func fit(data map[string]any, have []cols.Column) map[string]any {
	byKey := make(map[string]cols.Column, len(have))
	for _, c := range have {
		byKey[c.Key] = c
	}
	for k, v := range data {
		c, ok := byKey[k]
		if !ok || c.Kind == "calculated" {
			delete(data, k)
			continue
		}
		if v == nil {
			continue
		}
		if _, err := cols.CheckValue(c, v); err != nil {
			delete(data, k)
		}
	}
	return data
}

func toAny(s []string) []any {
	out := make([]any, len(s))
	for i, x := range s {
		out[i] = x
	}
	return out
}

// Taken is an answer taken: its row, whether it was a change, and a
// quiz answer's receipt (the thank-you page's way back to its score).
type Taken struct {
	Row     int64
	Changed bool
	Receipt string
}

// take checks and keeps an answer: a new one (edit 0) or a change of the
// visitor's own (edit: its row, prev its values as they are). Uploads go
// into the owner's Files first and are taken out again when the answer
// is refused after all.
func (s *Service) take(ctx context.Context, e entry, ans Answers, ups map[string]Upload, edit int64, prev map[string]any) (Taken, Problems, error) {
	q := store.New(s.d.Pool)
	if !taking(e.f.State, e.f.OpensAt, e.f.ClosesAt, time.Now()) {
		return Taken{}, nil, errNotOpen
	}
	have, err := tables.Columns(ctx, q, e.f.TableID)
	if err != nil {
		return Taken{}, nil, err
	}
	keys := keysOf(have)
	// A file already sent with the answer being changed counts as given.
	kept := map[string]bool{}
	for _, qq := range e.body.Questions() {
		if qq.Kind == KindFile && len(qq.Columns) > 0 && prev[keys[qq.Columns[0]]] != nil {
			kept[qq.ID] = true
		}
	}
	shown, probs := e.body.CheckAnswers(ans, ups, kept)
	if len(probs) > 0 {
		return Taken{}, probs, errBadAnswers
	}
	// Before any file is written: a closed, full or answered form refuses
	// now; the gate under the lock decides again.
	if err := gate(ctx, q, e.f, e.as, edit, time.Now()); err != nil {
		return Taken{}, nil, err
	}
	urls, written, err := s.store(ctx, e, ups, shown)
	if err != nil {
		return Taken{}, nil, err
	}
	who := ""
	if e.as.ID != 0 && edit == 0 {
		who = e.as.Name
	}
	out := Taken{Row: edit, Changed: edit != 0}
	// The row's values, from the columns as the engine finds them under
	// its lock (answering).
	values := func(have []cols.Column) map[string]any {
		return fit(e.body.row(ans, shown, keysOf(have), urls, who), have)
	}
	hook := &answerHook{s: s, e: e}
	if e.f.Quiz {
		if edit == 0 {
			// A new answer's receipt: random, so it names no one and
			// cannot be guessed; only its holder sees the score.
			out.Receipt = publink.NewToken()
			hook.receipt = &out.Receipt
		} else if a, err := q.FormAnswer(ctx, edit); err == nil && a.Receipt != nil {
			out.Receipt = *a.Receipt
		}
	}
	// The engine takes the values from values (tables.Access.Values),
	// not from the empty map handed over here.
	if edit != 0 {
		_, err = s.d.Tables.ChangeRow(ctx, s.answering(e, edit, values, hook), edit, 0, map[string]any{})
	} else {
		var r tables.Row
		r, err = s.d.Tables.AddRow(ctx, s.answering(e, 0, values, hook), map[string]any{})
		out.Row = r.ID
	}
	if err != nil {
		s.unstore(ctx, e, written)
		return Taken{}, nil, err
	}
	return out, nil, nil
}

// ownerFiles is the form's owner as Files knows them.
func (s *Service) ownerFiles(ctx context.Context, e entry) (files.User, error) {
	u, err := store.New(s.d.Pool).GetUser(ctx, e.owner)
	if err != nil {
		return files.User{}, err
	}
	return files.User{ID: u.ID, Username: u.Username, Guest: u.Kind == "guest"}, nil
}

// store puts the files sent for asked questions into the form's folder
// in the owner's Files (made at the first upload: Forms/<the form's
// title>), as the owner, so their quota, the virus scan and the index
// hold. It gives back each question's file address and the paths
// written.
func (s *Service) store(ctx context.Context, e entry, ups map[string]Upload, shown map[string]bool) (map[string]string, []string, error) {
	urls := map[string]string{}
	var written []string
	if len(ups) == 0 {
		return urls, nil, nil
	}
	u, err := s.ownerFiles(ctx, e)
	if err != nil {
		return nil, nil, err
	}
	dir, err := s.folder(ctx, u, e.f)
	if err != nil {
		return nil, nil, err
	}
	for _, q := range e.body.Questions() {
		up, ok := ups[q.ID]
		if !ok || !shown[q.ID] {
			continue
		}
		n, err := s.storeOne(ctx, u, dir, up)
		if errors.Is(err, files.ErrPrecondition) {
			// Someone else's file took the free name meanwhile.
			n, err = s.storeOne(ctx, u, dir, up)
		}
		if err != nil {
			s.unstore(ctx, e, written)
			return nil, nil, err
		}
		written = append(written, n.Path)
		urls[q.ID] = s.d.Origin + "/files/id/" + strconv.FormatInt(n.ID, 10)
	}
	return urls, written, nil
}

// storeOne writes one file sent into dir, under a name that is free there.
func (s *Service) storeOne(ctx context.Context, u files.User, dir string, up Upload) (files.Node, error) {
	free, err := s.d.Files.FreeName(ctx, u, dir, fileName(up.Name))
	if err != nil {
		return files.Node{}, err
	}
	fh, err := os.Open(up.Path)
	if err != nil {
		return files.Node{}, err
	}
	defer fh.Close()
	n, _, err := s.d.Files.Write(ctx, u, path.Join(dir, free), fh, up.Size, files.WriteOptions{IfNoneMatch: "*"})
	return n, err
}

// unstore takes back files written for an answer that was then refused.
func (s *Service) unstore(ctx context.Context, e entry, written []string) {
	if len(written) == 0 {
		return
	}
	// Also when whoever sent them has gone, which may be why.
	ctx = context.WithoutCancel(ctx)
	u, err := s.ownerFiles(ctx, e)
	if err != nil {
		return
	}
	for _, p := range written {
		if err := s.d.Files.Delete(ctx, u, p, nil); err != nil {
			s.d.Log.WarnContext(ctx, "forms: an upload of a refused answer left", "form", e.f.ID, "err", err)
		}
	}
}

// folder is the form's uploads folder in the owner's Files: the one
// recorded while it is still there (moved or renamed, it is followed),
// else a new Forms/<title>.
func (s *Service) folder(ctx context.Context, u files.User, f store.Form) (string, error) {
	if f.FolderID != nil {
		if p, _, err := s.d.Files.PathOfID(ctx, u, *f.FolderID); err == nil {
			return p, nil
		}
	}
	if _, err := s.d.Files.Mkdir(ctx, u, "/Forms"); err != nil && !errors.Is(err, files.ErrExists) {
		return "", err
	}
	free, err := s.d.Files.FreeName(ctx, u, "/Forms", fileName(f.Title))
	if err != nil {
		return "", err
	}
	n, err := s.d.Files.Mkdir(ctx, u, path.Join("/Forms", free))
	if err != nil {
		return "", err
	}
	if err := store.New(s.d.Pool).SetFormFolder(ctx, store.SetFormFolderParams{ID: f.ID, FolderID: &n.ID}); err != nil {
		return "", err
	}
	return n.Path, nil
}

// fileName is a name sent by a browser made safe for Files: its last
// part, without control characters or slashes, at most 200 characters.
func fileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' {
			return -1
		}
		return r
	}, name)
	if r := []rune(name); len(r) > 200 {
		name = string(r[:200])
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "Upload"
	}
	return name
}

// jsonBody reads a stored body.
func jsonBody(raw []byte, b *Body) error {
	if err := json.Unmarshal(raw, b); err != nil {
		return err
	}
	if len(b.Sections) == 0 {
		*b = starter()
	}
	return nil
}

// keysOf is the table's column keys by column id, for a form whose
// answers are drawn back into the page (an answer being changed).
func keysOf(have []cols.Column) map[int64]string {
	out := make(map[int64]string, len(have))
	for _, c := range have {
		out[c.ID] = c.Key
	}
	return out
}
