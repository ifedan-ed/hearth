package interviews

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/sheets"
)

// Scores (docs/interviews-plan.md, "Scores"): each interviewer's sheet on
// each applicant they meet, and the organiser's table of them.
//
// Every rule is held here, on what is answered: an applicant's link reaches
// nothing of it, an interviewer reads the others' sheets on an applicant
// only once their own is sent, and while the names are hidden (blind) what
// the organiser's table and its file are made from (Scores) has no name, no
// note, and nothing that leads to one: no person's id, and no order but that
// of the applicants' random numbers and, for the sheets, of secret.

// AuditNamesShown is the audit log's action for the names shown after they
// were hidden in the scores.
const AuditNamesShown = "interviews.names_shown"

// Bounds of a sheet. A mark is 1 to maxMark.
const (
	maxCriteria = 12
	maxNotes    = 10_000
	maxMark     = 5
)

// Refusals.
var (
	ErrCriteria     = fault.Invalid("interview_criteria", "Name each criterion once, at most 12")
	ErrMark         = fault.Invalid("interview_mark", "Marks are 1 to 5")
	ErrNotes        = fault.Invalid("interview_notes", "Notes are at most 10,000 characters")
	ErrNoMarks      = fault.Conflict("interview_no_marks", "Choose a mark first")
	ErrScoresClosed = fault.Conflict("interview_scores_closed", "Scoring is closed")
	ErrNoSheet      = fault.New(404, "interview_not_yours", "Not found")
)

// Criterion is one thing the interviewers mark.
type Criterion struct {
	ID   int64  `json:"id" doc:"0 for a new one"`
	Name string `json:"name" minLength:"1" maxLength:"80"`
}

// Scoring is how a day is scored.
type Scoring struct {
	Criteria []Criterion `json:"criteria"`
	// Blind: the scores are shown without names.
	Blind bool `json:"blind"`
	// FilesHidden: interviewers do not get the applications, except those
	// in FilesFor.
	FilesHidden bool    `json:"filesHidden"`
	FilesFor    []int64 `json:"filesFor"`
	Closed      bool    `json:"closed" doc:"Sheets can no longer be changed"`
}

// ScoringChange is what the organiser changes of it; what is absent stays.
type ScoringChange struct {
	Criteria    []Criterion `json:"criteria,omitempty" maxItems:"12"`
	Blind       *bool       `json:"blind,omitempty"`
	FilesHidden *bool       `json:"filesHidden,omitempty"`
	FilesFor    *[]int64    `json:"filesFor,omitempty" maxItems:"240"`
	Closed      *bool       `json:"closed,omitempty"`
}

// Marks are a sheet's, by the criterion's id.
type Marks map[string]int

// Average is the mean of the marks given; nil for none.
func (m Marks) average() *float64 {
	all := make([]float64, 0, len(m))
	for _, v := range m {
		all = append(all, float64(v))
	}
	return mean(all)
}

func mean(of []float64) *float64 {
	if len(of) == 0 {
		return nil
	}
	sum := 0.0
	for _, v := range of {
		sum += v
	}
	v := math.Round(sum/float64(len(of))*100) / 100
	return &v
}

// Given is a sheet that was sent, as others read it. Name and Notes are
// empty while the names are hidden.
type Given struct {
	Name    string   `json:"name"`
	Marks   Marks    `json:"marks"`
	Average *float64 `json:"average,omitempty"`
	Notes   string   `json:"notes"`
}

// Row is an applicant in the organiser's table.
type Row struct {
	Name    string   `json:"name" doc:"Applicant 1, 2, 3 while the names are hidden"`
	Average *float64 `json:"average,omitempty" doc:"The mean of the sheets' averages"`
	// Each is every criterion's average, by its id.
	Each   map[string]float64 `json:"each"`
	Sheets []Given            `json:"sheets"`
	Wanted int                `json:"wanted" doc:"How many sheets there will be"`
	// Missing are the interviewers whose sheet is not sent; none while the
	// names are hidden.
	Missing []string `json:"missing"`
}

// Scores is the organiser's table.
type Scores struct {
	Scoring Scoring `json:"scoring"`
	Rows    []Row   `json:"rows"`
}

func criteriaOf(d store.InterviewDay) []Criterion {
	out := []Criterion{}
	_ = json.Unmarshal(d.Criteria, &out)
	return out
}

func marksOf(s store.InterviewSheet) Marks {
	out := Marks{}
	_ = json.Unmarshal(s.Marks, &out)
	return out
}

func (c Criterion) key() string { return strconv.FormatInt(c.ID, 10) }

func (w whole) scoring() Scoring {
	out := Scoring{Criteria: criteriaOf(w.day), Blind: w.day.Blind, FilesHidden: w.day.FilesHidden, FilesFor: []int64{}, Closed: w.day.ScoringClosed}
	for _, p := range w.people {
		if p.RoomID != nil && p.SeesFile {
			out.FilesFor = append(out.FilesFor, p.ID)
		}
	}
	return out
}

// meets says whether the timetable brings these two together.
func (w whole) meets(interviewer store.InterviewPerson, applicant int64) bool {
	return interviewer.RoomID != nil && slices.ContainsFunc(w.places, func(x store.InterviewPlace) bool {
		return x.RoomID == *interviewer.RoomID && x.ApplicantID != nil && *x.ApplicantID == applicant
	})
}

// given are the sheets sent on an applicant. Without names they are in an
// order that says nothing of who wrote them, and that stays.
func (s *Service) given(w whole, all []store.InterviewSheet, applicant int64, names bool) []Given {
	type one struct {
		Given
		order string
	}
	var list []one
	for _, x := range all {
		if x.ApplicantID != applicant || !x.Done {
			continue
		}
		m := marksOf(x)
		g := one{Given: Given{Marks: m, Average: m.average()}}
		if names {
			p, _ := find(w.people, func(p store.InterviewPerson) bool { return p.ID == x.InterviewerID })
			g.Name, g.Notes, g.order = p.Name, x.Notes, p.Name
		} else {
			g.order = s.secret("sheet", strconv.FormatInt(applicant, 10), strconv.FormatInt(x.InterviewerID, 10))
		}
		list = append(list, g)
	}
	slices.SortStableFunc(list, func(a, b one) int { return cmp.Compare(a.order, b.order) })
	out := make([]Given, len(list))
	for i, g := range list {
		out[i] = g.Given
	}
	return out
}

// Scores is the table of one of owner's days.
func (s *Service) Scores(ctx context.Context, owner, id int64) (Scores, error) {
	d, err := s.q.InterviewDay(ctx, store.InterviewDayParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return Scores{}, ErrNotFound
	}
	if err != nil {
		return Scores{}, err
	}
	w, err := readWhole(ctx, s.q, d)
	if err != nil {
		return Scores{}, err
	}
	all, err := s.q.InterviewSheets(ctx, id)
	if err != nil {
		return Scores{}, err
	}
	return s.table(w, all), nil
}

// table builds what the organiser reads and exports: the one place where
// names are left out.
func (s *Service) table(w whole, all []store.InterviewSheet) Scores {
	out := Scores{Scoring: w.scoring(), Rows: []Row{}}
	blind := w.day.Blind
	people := slices.DeleteFunc(slices.Clone(w.people), func(p store.InterviewPerson) bool { return p.RoomID != nil })
	number := func(p store.InterviewPerson) int32 {
		if p.BlindNo == nil {
			return 0
		}
		return *p.BlindNo
	}
	slices.SortStableFunc(people, func(a, b store.InterviewPerson) int {
		if blind {
			return cmp.Compare(number(a), number(b))
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	for _, a := range people {
		row := Row{Name: a.Name, Each: map[string]float64{}, Missing: []string{}, Sheets: s.given(w, all, a.ID, !blind)}
		row.Wanted = len(row.Sheets)
		for _, p := range w.people {
			sent := slices.ContainsFunc(all, func(x store.InterviewSheet) bool {
				return x.ApplicantID == a.ID && x.InterviewerID == p.ID && x.Done
			})
			// One begun before the applicant was moved is waited for too.
			begun := slices.ContainsFunc(all, func(x store.InterviewSheet) bool {
				return x.ApplicantID == a.ID && x.InterviewerID == p.ID
			})
			if !sent && !a.Out && (begun || w.meets(p, a.ID)) {
				row.Wanted++
				if !blind {
					row.Missing = append(row.Missing, p.Name)
				}
			}
		}
		if a.Out && len(row.Sheets) == 0 {
			continue
		}
		if blind {
			row.Name = "Applicant " + strconv.Itoa(int(number(a)))
		}
		var averages []float64
		each := map[string][]float64{}
		for _, g := range row.Sheets {
			if v := g.Marks.average(); v != nil {
				averages = append(averages, *v)
			}
			for k, v := range g.Marks {
				each[k] = append(each[k], float64(v))
			}
		}
		row.Average = mean(averages)
		for k, v := range each {
			row.Each[k] = *mean(v)
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

// SaveScoring changes how a day is scored. Names shown after they were
// hidden are in the audit log; hidden again, everybody gets a new number.
func (s *Service) SaveScoring(ctx context.Context, owner int64, name string, id int64, in ScoringChange) (Scores, error) {
	_, err := s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		d := w.day
		if in.Criteria != nil {
			next, gone, err := criteriaNext(criteriaOf(d), in.Criteria, s.d.Now())
			if err != nil {
				return err
			}
			if d.Criteria, err = json.Marshal(next); err != nil {
				return err
			}
			if len(gone) > 0 {
				if err := q.InterviewMarksForget(ctx, store.InterviewMarksForgetParams{DayID: id, Gone: gone}); err != nil {
					return err
				}
			}
		}
		d.FilesHidden, d.ScoringClosed = or(in.FilesHidden, d.FilesHidden), or(in.Closed, d.ScoringClosed)
		if blind := or(in.Blind, d.Blind); blind != d.Blind {
			d.Blind = blind
			var err error
			if blind {
				// The numbers themselves are given by change.
				err = q.InterviewNumbersForget(ctx, id)
			} else {
				err = audit.Record(ctx, q, audit.Actor{ID: owner, Name: name}, AuditNamesShown, audit.Target{Type: "interview_day", ID: id}, nil)
			}
			if err != nil {
				return err
			}
		}
		if in.FilesFor != nil {
			if err := q.InterviewFileFor(ctx, store.InterviewFileForParams{DayID: id, People: *in.FilesFor}); err != nil {
				return err
			}
		}
		return q.InterviewScoring(ctx, store.InterviewScoringParams{ID: id, Criteria: d.Criteria, Blind: d.Blind, FilesHidden: d.FilesHidden, ScoringClosed: d.ScoringClosed})
	})
	if err != nil {
		return Scores{}, err
	}
	return s.Scores(ctx, owner, id)
}

func or[T any](p *T, was T) T {
	if p != nil {
		return *p
	}
	return was
}

// criteriaNext is the list the organiser saves, a new one with an id of its
// own, and the ids that are gone. An id is never given twice: a sheet may be
// open with a mark for a criterion deleted since. New ones are counted on from
// the time.
func criteriaNext(was, in []Criterion, now time.Time) (next []Criterion, gone []string, err error) {
	if len(in) == 0 || len(in) > maxCriteria {
		return nil, nil, ErrCriteria
	}
	last := now.UnixMilli()
	for _, c := range was {
		last = max(last, c.ID)
	}
	names, ids := map[string]bool{}, map[int64]bool{}
	for _, c := range in {
		if c.Name, err = cleanName(c.Name, 80); err != nil {
			return nil, nil, ErrCriteria
		}
		if !slices.ContainsFunc(was, func(o Criterion) bool { return o.ID == c.ID }) {
			last++
			c.ID = last
		}
		if names[strings.ToLower(c.Name)] || ids[c.ID] {
			return nil, nil, ErrCriteria
		}
		names[strings.ToLower(c.Name)], ids[c.ID] = true, true
		next = append(next, c)
	}
	for _, c := range was {
		if !ids[c.ID] {
			gone = append(gone, c.key())
		}
	}
	return next, gone, nil
}

// ScoreFile writes the table as a workbook: for each applicant a line with
// the averages, then one for each sheet. It is made from Scores, so it has
// names and notes only when the table has. Every text is a cell of text,
// which a spreadsheet never reads as a formula.
func (s *Service) ScoreFile(ctx context.Context, owner, id int64) (func(io.Writer) error, error) {
	t, err := s.Scores(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	return func(out io.Writer) error {
		head, widths := []string{"Applicant", "Interviewer"}, []int{28, 28}
		for _, c := range t.Scoring.Criteria {
			head, widths = append(head, c.Name), append(widths, 16)
		}
		head, widths = append(head, "Average"), append(widths, 12)
		if !t.Scoring.Blind {
			head, widths = append(head, "Notes"), append(widths, 60)
		}
		x, err := sheets.NewXLSX(out, "Scores", widths)
		if err != nil {
			return err
		}
		if err := x.Header(head); err != nil {
			return err
		}
		number := func(v *float64) sheets.Cell {
			if v == nil {
				return sheets.Cell{}
			}
			return sheets.Cell{Kind: sheets.Number, Num: *v}
		}
		line := func(applicant, interviewer string, of func(key string) *float64, average *float64, notes string) error {
			cells := []sheets.Cell{{Text: applicant}, {Text: interviewer}}
			for _, c := range t.Scoring.Criteria {
				cells = append(cells, number(of(c.key())))
			}
			return x.Row(append(cells, number(average), sheets.Cell{Text: notes}))
		}
		for _, r := range t.Rows {
			if err := line(r.Name, "Average of "+strconv.Itoa(len(r.Sheets)), func(k string) *float64 {
				if v, ok := r.Each[k]; ok {
					return &v
				}
				return nil
			}, r.Average, ""); err != nil {
				return err
			}
			for _, g := range r.Sheets {
				if err := line(r.Name, cmp.Or(g.Name, "Interviewer"), func(k string) *float64 {
					if v, ok := g.Marks[k]; ok {
						f := float64(v)
						return &f
					}
					return nil
				}, g.Average, g.Notes); err != nil {
					return err
				}
			}
		}
		return x.Close()
	}, nil
}

// Sheet is an interviewer's own sheet on one applicant.
type Sheet struct {
	Applicant string      `json:"applicant"`
	Criteria  []Criterion `json:"criteria"`
	Marks     Marks       `json:"marks"`
	Notes     string      `json:"notes"`
	Done      bool        `json:"done" doc:"Sent"`
	Closed    bool        `json:"closed" doc:"It can no longer be changed"`
	File      bool        `json:"file" doc:"There is an application to read"`
	// Others are the other interviewers' sheets, once this one is sent.
	Others []Given `json:"others"`
}

// SheetChange is a sheet as it is saved. Done sends it; one that was sent
// stays so as long as it has a mark.
type SheetChange struct {
	Marks Marks  `json:"marks"`
	Notes string `json:"notes" maxLength:"10000"`
	Done  bool   `json:"done"`
}

// scorer is whoever holds this link as an interviewer of this applicant: one
// the timetable brings together with them, or who has begun a sheet on them,
// which stays theirs when the applicant is moved to another room. Everybody
// else, an applicant first of all, finds nothing.
func scorer(w whole, all []store.InterviewSheet, link store.InterviewPerson, applicant int64) (me, a store.InterviewPerson, err error) {
	me, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == link.ID && p.LinkNo == link.LinkNo })
	if !ok || me.RoomID == nil || !w.meets(me, applicant) && !slices.ContainsFunc(all, func(x store.InterviewSheet) bool {
		return x.InterviewerID == me.ID && x.ApplicantID == applicant
	}) {
		return me, a, ErrNoSheet
	}
	a, ok = find(w.people, func(p store.InterviewPerson) bool { return p.ID == applicant })
	if !ok {
		return me, a, ErrNoSheet
	}
	return me, a, nil
}

// getsFile says whether an interviewer may read an applicant's application.
func (w whole) getsFile(me, applicant store.InterviewPerson) bool {
	return applicant.FileID != nil && (!w.day.FilesHidden || me.SeesFile)
}

// Sheet is the holder of a link reading their sheet on an applicant.
func (s *Service) Sheet(ctx context.Context, token string, applicant int64) (Sheet, error) {
	r, err := s.byLink(ctx, token)
	if err != nil {
		return Sheet{}, err
	}
	w, err := readWhole(ctx, s.q, r.InterviewDay)
	if err != nil {
		return Sheet{}, err
	}
	all, err := s.q.InterviewSheets(ctx, w.day.ID)
	if err != nil {
		return Sheet{}, err
	}
	me, a, err := scorer(w, all, r.InterviewPerson, applicant)
	if err != nil {
		return Sheet{}, err
	}
	return s.sheetOf(w, all, me, a), nil
}

func (s *Service) sheetOf(w whole, all []store.InterviewSheet, me, a store.InterviewPerson) Sheet {
	out := Sheet{Applicant: a.Name, Criteria: criteriaOf(w.day), Marks: Marks{}, Closed: w.day.ScoringClosed, File: w.getsFile(me, a), Others: []Given{}}
	mine := func(x store.InterviewSheet) bool { return x.ApplicantID == a.ID && x.InterviewerID == me.ID }
	if own, ok := find(all, mine); ok {
		out.Marks, out.Notes, out.Done = marksOf(own), own.Notes, own.Done
	}
	if out.Done {
		out.Others = s.given(w, slices.DeleteFunc(slices.Clone(all), mine), a.ID, !w.day.Blind)
	}
	return out
}

// SaveSheet saves the sheet of the holder of a link.
func (s *Service) SaveSheet(ctx context.Context, token string, applicant int64, in SheetChange) (Sheet, error) {
	if len([]rune(in.Notes)) > maxNotes {
		return Sheet{}, ErrNotes
	}
	for _, v := range in.Marks {
		if v < 1 || v > maxMark {
			return Sheet{}, ErrMark
		}
	}
	r, err := s.byLink(ctx, token)
	if err != nil {
		return Sheet{}, err
	}
	var out Sheet
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		// With the day held: closed is closed, and one save follows another.
		d, err := q.InterviewDayLockAny(ctx, r.InterviewDay.ID)
		if db.NotFound(err) {
			return ErrNoSheet
		}
		if err != nil {
			return err
		}
		w, err := readWhole(ctx, q, d)
		if err != nil {
			return err
		}
		all, err := q.InterviewSheets(ctx, d.ID)
		if err != nil {
			return err
		}
		me, a, err := scorer(w, all, r.InterviewPerson, applicant)
		if err != nil {
			return err
		}
		if d.ScoringClosed {
			return ErrScoresClosed
		}
		was := s.sheetOf(w, all, me, a)
		// A criterion taken away while the sheet was open is left out.
		marks := Marks{}
		for _, c := range was.Criteria {
			if v, ok := in.Marks[c.key()]; ok {
				marks[c.key()] = v
			}
		}
		if in.Done && len(marks) == 0 {
			return ErrNoMarks
		}
		raw, err := json.Marshal(marks)
		if err != nil {
			return err
		}
		// Postgres keeps no NUL in a text.
		if err := q.InterviewSheetSave(ctx, store.InterviewSheetSaveParams{ApplicantID: a.ID, InterviewerID: me.ID, Marks: raw,
			Notes: strings.ReplaceAll(in.Notes, "\x00", ""), Done: in.Done || was.Done && len(marks) > 0}); err != nil {
			return err
		}
		if all, err = q.InterviewSheets(ctx, d.ID); err != nil {
			return err
		}
		out = s.sheetOf(w, all, me, a)
		return nil
	})
	return out, err
}

// markSent says on an interviewer's page which of their sheets are sent, and
// names the applicants they began one on who are no longer in their timetable.
func (s *Service) markSent(ctx context.Context, page *Page, w whole, me store.InterviewPerson) error {
	all, err := s.q.InterviewSheets(ctx, me.DayID)
	if err != nil {
		return err
	}
	for _, x := range all {
		if x.InterviewerID != me.ID || w.meets(me, x.ApplicantID) {
			continue
		}
		if a, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == x.ApplicantID }); ok {
			page.Sheets = append(page.Sheets, PageSheet{Applicant: a.ID, Name: a.Name, Sent: x.Done})
		}
	}
	for i := range page.Items {
		it := &page.Items[i]
		it.Sent = it.Applicant != 0 && slices.ContainsFunc(all, func(x store.InterviewSheet) bool {
			return x.InterviewerID == me.ID && x.ApplicantID == it.Applicant && x.Done
		})
	}
	return nil
}
