package forms

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/tables"
)

// Quizzes: a form whose questions carry an answer key (Question.Correct
// and Points) and whose settings say it is a quiz. Every answer is scored
// when it is read, never stored: an answer key corrected afterwards
// scores every answer again, and a row added or changed in Tables is
// scored as any other. Who answered is held as forms always hold it (a
// stranger's answer names no one); the person who sent one sees its
// score through the receipt in their thank-you page's address
// (form_answers.receipt), and only when the owner's choice allows:
// right away, once the owner releases the scores, or never.

// The moments a quiz's score is shown to the person who answered.
const (
	ShowNow    = "now"
	ShowReview = "review"
	ShowNever  = "never"
)

// scorable are the kinds an answer key fits: those with one answer that
// is right or not.
func scorable(kind string) bool {
	switch kind {
	case KindSingle, KindDropdown, KindMultiple, KindShort, KindNumber:
		return true
	}
	return false
}

// checkKey keeps the answer key a question's kind can use (kept is the
// question as checked so far): right choices among its own (never
// Other), at most 20 accepted texts, one number; a keyed question is
// worth 1 point unless it says otherwise. A key on another kind is
// dropped, as any setting a kind does not use.
func (kept *Question) checkKey(correct []string, points int, name string) error {
	if len(correct) == 0 || !scorable(kept.Kind) {
		return nil
	}
	var out []string
	for _, c := range correct {
		c = strings.TrimSpace(c)
		if c == "" || slices.Contains(out, c) {
			continue
		}
		switch kept.Kind {
		case KindSingle, KindDropdown, KindMultiple:
			if !slices.Contains(kept.Choices, c) {
				return bad("form_key", name+": a right answer must be one of its choices")
			}
		case KindShort:
			if utf8.RuneCountInString(c) > 1000 {
				return bad("form_key", name+": a right answer is at most 1,000 characters")
			}
		case KindNumber:
			if _, err := strconv.ParseFloat(c, 64); err != nil || len(out) > 0 {
				return bad("form_key", name+": the right answer is one number")
			}
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil
	}
	if points < 0 || points > maxPoints {
		return bad("form_points", name+": points are 0 to 1,000")
	}
	if points == 0 {
		points = 1
	}
	kept.Correct, kept.Points = out, points
	return nil
}

// keyed says the question has an answer key.
func (q *Question) keyed() bool { return len(q.Correct) > 0 && scorable(q.Kind) }

// right says whether v is the right answer to a keyed question.
func (q *Question) right(v Value) bool {
	text := strings.TrimSpace(v.Text)
	switch q.Kind {
	case KindSingle, KindDropdown:
		return text != "" && slices.Contains(q.Correct, text)
	case KindMultiple:
		if len(v.List) != len(q.Correct) {
			return false
		}
		for _, c := range v.List {
			if !slices.Contains(q.Correct, c) {
				return false
			}
		}
		return true
	case KindShort:
		given := strings.Join(strings.Fields(text), " ")
		for _, c := range q.Correct {
			if given != "" && strings.EqualFold(given, strings.Join(strings.Fields(c), " ")) {
				return true
			}
		}
	case KindNumber:
		want, err := strconv.ParseFloat(q.Correct[0], 64)
		return err == nil && v.Num != nil && *v.Num == want
	}
	return false
}

// Score is one answer's score: points got of the points it could get
// (the keyed questions it was asked), and which of them were right.
type Score struct {
	Got   int             `json:"got"`
	Of    int             `json:"of"`
	Right map[string]bool `json:"right"`
}

// Score scores answers by the body's answer key, over the keyed
// questions the rules asked (a question skipped by a rule neither gains
// nor loses).
func (b *Body) Score(ans Answers) Score {
	shown := b.Shown(ans)
	out := Score{Right: map[string]bool{}}
	for _, q := range b.Questions() {
		if !q.keyed() || !shown[q.ID] {
			continue
		}
		out.Of += q.Points
		ok := q.right(ans[q.ID])
		out.Right[q.ID] = ok
		if ok {
			out.Got += q.Points
		}
	}
	return out
}

// HasKey says whether any question carries an answer key.
func (b *Body) HasKey() bool {
	for _, q := range b.Questions() {
		if q.keyed() {
			return true
		}
	}
	return false
}

// QuizSum is a quiz's scores for its owner: the spread of the scores,
// how many answers got each, and (in each QuestionSum) how many were
// right.
type QuizSum struct {
	// Scored is how many answers were scored (every row of the table).
	Scored int64 `json:"scored"`
	// Points is the most a person asked every keyed question can get.
	Points int     `json:"points"`
	Mean   float64 `json:"mean"`
	Least  int     `json:"least"`
	Most   int     `json:"most"`
	// Counts are how many answers got each score, lowest first.
	Counts []Count `json:"counts"`
}

// fromRow reads a stored row back as the form's answers: each question's
// value from its column (a grid's from each row's, Other's words from
// its second), and the file questions that hold a file.
func (b *Body) fromRow(data map[string]any, keys map[int64]string) (Answers, map[string]bool) {
	ans, kept := Answers{}, map[string]bool{}
	for _, q := range b.Questions() {
		if len(q.Columns) == 0 {
			continue
		}
		if q.Kind == KindGrid {
			v := Value{Rows: map[string][]string{}}
			for i, rw := range q.Rows {
				if i < len(q.Columns) {
					v.Rows[rw] = strs(data[keys[q.Columns[i]]])
				}
			}
			ans[q.ID] = v
			continue
		}
		var v Value
		switch x := data[keys[q.Columns[0]]].(type) {
		case string:
			if q.Kind == KindFile {
				kept[q.ID] = true
				continue
			}
			v = Value{Text: x}
		case float64:
			v = Value{Text: fmtNum(x), Num: &x}
		case []any:
			v = Value{List: strs(x)}
		default:
			continue
		}
		if q.Other && len(q.Columns) > 1 {
			v.Other, _ = data[keys[q.Columns[1]]].(string)
		}
		ans[q.ID] = v
	}
	return ans, kept
}

// scoreKeys are the column keys scoring reads: the keyed questions' and
// those any rule tests (a question's rule decides whether it counts).
// Of a row nothing else is read.
func (b *Body) scoreKeys(keys map[int64]string) []string {
	ruled := map[string]bool{}
	note := func(r *Rule) {
		if r != nil {
			for _, c := range r.Conditions {
				ruled[c.Question] = true
			}
		}
	}
	for _, sec := range b.Sections {
		note(sec.ShowIf)
		for _, q := range sec.Questions {
			note(q.ShowIf)
		}
	}
	var out []string
	for _, q := range b.Questions() {
		if !q.keyed() && !ruled[q.ID] {
			continue
		}
		for _, c := range q.Columns {
			if k, ok := keys[c]; ok {
				out = append(out, k)
			}
		}
	}
	return out
}

// quizSummary scores every row of the form's table, reading of each only
// the keys scoring needs (FormQuizRows, scoreKeys): the spread of the
// scores, and how many got each keyed question right, by question id.
func quizSummary(ctx context.Context, q *store.Queries, table int64, body Body, keys map[int64]string) (*QuizSum, map[string]int64, error) {
	rows, err := q.FormQuizRows(ctx, store.FormQuizRowsParams{TableID: table, Keys: body.scoreKeys(keys)})
	if err != nil {
		return nil, nil, err
	}
	out := &QuizSum{Counts: []Count{}}
	right := map[string]int64{}
	for _, qq := range body.Questions() {
		if qq.keyed() {
			out.Points += qq.Points
			right[qq.ID] = 0
		}
	}
	got := map[int]int64{}
	total := 0
	for _, r := range rows {
		data := map[string]any{}
		if err := json.Unmarshal(r.Data, &data); err != nil {
			continue
		}
		ans, _ := body.fromRow(data, keys)
		sc := body.Score(ans)
		for id, ok := range sc.Right {
			if ok {
				right[id]++
			}
		}
		got[sc.Got]++
		total += sc.Got
		if out.Scored == 0 || sc.Got < out.Least {
			out.Least = sc.Got
		}
		if sc.Got > out.Most {
			out.Most = sc.Got
		}
		out.Scored++
	}
	if out.Scored > 0 {
		out.Mean = float64(total) / float64(out.Scored)
	}
	scores := make([]int, 0, len(got))
	for n := range got {
		scores = append(scores, n)
	}
	slices.Sort(scores)
	for _, n := range scores {
		out.Counts = append(out.Counts, Count{Value: strconv.Itoa(n), N: got[n]})
	}
	return out, right, nil
}

// ReleaseScores shows a quiz's scores to those who answered it (or hides
// them again), when the form shows them after review (Can edit: those
// who read the answers review them).
func (s *Service) ReleaseScores(ctx context.Context, actor Actor, id int64, released bool) (Form, error) {
	var out Form
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		f, lv, err := s.manage(ctx, q, actor, id, acl.Edit)
		if err != nil {
			return err
		}
		if err := q.SetFormScoresReleased(ctx, store.SetFormScoresReleasedParams{ID: id, ScoresReleased: released}); err != nil {
			return err
		}
		f.Form.ScoresReleased = released
		out, err = s.out(f.Form, f.RowCount, lv)
		return err
	})
	return out, err
}

// scoreOf is the score of the answer a receipt names, for its thank-you
// page: nil when the form shows no score now (not a quiz, never, or
// waiting for review), or the receipt names no answer of this form.
// waiting says the score will be shown after review.
func (s *Service) scoreOf(ctx context.Context, e entry, receipt string) (sc *Score, waiting bool, err error) {
	if !e.f.Quiz || receipt == "" || e.f.ShowScore == ShowNever {
		return nil, false, nil
	}
	q := store.New(s.d.Pool)
	row, err := q.FormAnswerByReceipt(ctx, store.FormAnswerByReceiptParams{FormID: e.f.ID, Receipt: receipt})
	if db.NotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if e.f.ShowScore == ShowReview && !e.f.ScoresReleased {
		return nil, true, nil
	}
	data, err := s.rowOf(ctx, e, row)
	if err != nil {
		return nil, false, err
	}
	have, err := tables.Columns(ctx, q, e.f.TableID)
	if err != nil {
		return nil, false, err
	}
	ans, _ := e.body.fromRow(data, keysOf(have))
	score := e.body.Score(ans)
	return &score, false, nil
}
