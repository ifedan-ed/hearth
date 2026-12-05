package forms

import (
	"context"
	"slices"

	"golang.org/x/sync/errgroup"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/tables"
)

// The summary of a form's answers, per question, as the Answers tab draws
// it with small charts: how often each choice was given, the spread of
// numbers, the latest texts. It reads every row of the form's table (an
// answer added in Tables counts too: the answers are the rows) in three
// statements, one per kind of figure, whatever the number of questions.

// Summary is a form's answers in figures.
type Summary struct {
	// Answers is how many rows the table holds.
	Answers   int64         `json:"answers"`
	Questions []QuestionSum `json:"questions"`
}

// QuestionSum is one question's figures. Counts are by choice (or by
// value of a scale or rating) in the question's order; a grid has one
// list per row (Rows); numbers have their mean, least and most; texts
// their latest few.
type QuestionSum struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Kind     string   `json:"kind"`
	Answered int64    `json:"answered"`
	Counts   []Count  `json:"counts,omitempty"`
	Rows     []RowSum `json:"rows,omitempty"`
	Mean     *float64 `json:"mean,omitempty"`
	Least    *float64 `json:"least,omitempty"`
	Most     *float64 `json:"most,omitempty"`
	Latest   []string `json:"latest,omitempty"`
}

// Count is how often one value was given.
type Count struct {
	Value string `json:"value"`
	N     int64  `json:"n"`
}

// RowSum is a grid row's counts.
type RowSum struct {
	Row    string  `json:"row"`
	Counts []Count `json:"counts"`
}

// errOwnRows refuses the summary to someone who may not read everyone's
// rows in Tables.
var errOwnRows = fault.New(403, "form_own_rows", "Only the table's managers see the summary: its rows are read by their makers only")

// latestTexts is how many of the latest texts a question shows.
const latestTexts = 10

// Summary is a form's answers in figures (Can edit).
func (s *Service) Summary(ctx context.Context, actor Actor, id int64) (Summary, error) {
	q := store.New(s.d.Pool)
	f, lv, err := s.manage(ctx, q, actor, id, acl.Edit)
	if err != nil {
		return Summary{}, err
	}
	// The summary adds up every row of the table, so it is for those who
	// may read every row by Tables' rules (tables.Readable): on a table
	// whose rows are read by their makers only, its managers alone. (Form
	// tables are a person's: no row has a scope of its own, and an editor
	// reads rows waiting for approval.)
	t, err := q.GetTable(ctx, f.Form.TableID)
	if err != nil {
		return Summary{}, err
	}
	if t.ItemRead == "own" && lv < acl.Full {
		return Summary{}, errOwnRows
	}
	var body Body
	if err := jsonBody(f.Form.Body, &body); err != nil {
		return Summary{}, err
	}
	have, err := tables.Columns(ctx, q, f.Form.TableID)
	if err != nil {
		return Summary{}, err
	}
	keys := keysOf(have)
	// Which keys need which figure.
	var tally, figures, texts []string
	keyOf := func(q *Question, i int) string {
		if i < len(q.Columns) {
			return keys[q.Columns[i]]
		}
		return ""
	}
	for _, qq := range body.Questions() {
		for i := range max(1, len(qq.Rows)) {
			k := keyOf(qq, i)
			if k == "" {
				continue
			}
			figures = append(figures, k)
			switch qq.Kind {
			case KindSingle, KindDropdown, KindMultiple, KindScale, KindRating, KindGrid:
				tally = append(tally, k)
			case KindShort, KindLong, KindEmail, KindPhone, KindDate, KindTime:
				texts = append(texts, k)
			}
		}
	}
	var tallies []store.FormTalliesRow
	var figs []store.FormFiguresRow
	var latest []store.FormLatestTextsRow
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		tallies, err = q.FormTallies(gctx, store.FormTalliesParams{TableID: f.Form.TableID, Keys: tally})
		return err
	})
	g.Go(func() (err error) {
		figs, err = q.FormFigures(gctx, store.FormFiguresParams{TableID: f.Form.TableID, Keys: figures})
		return err
	})
	g.Go(func() (err error) {
		latest, err = q.FormLatestTexts(gctx, store.FormLatestTextsParams{TableID: f.Form.TableID, Keys: texts, Each: latestTexts})
		return err
	})
	if err := g.Wait(); err != nil {
		return Summary{}, err
	}
	byKey := map[string]map[string]int64{}
	for _, t := range tallies {
		if byKey[t.Key] == nil {
			byKey[t.Key] = map[string]int64{}
		}
		byKey[t.Key][t.Value] = t.N
	}
	figOf := map[string]store.FormFiguresRow{}
	for _, f := range figs {
		figOf[f.Key] = f
	}
	textsOf := map[string][]string{}
	for _, t := range latest {
		textsOf[t.Key] = append(textsOf[t.Key], t.Value)
	}
	out := Summary{Answers: f.RowCount, Questions: []QuestionSum{}}
	for _, qq := range body.Questions() {
		qs := QuestionSum{ID: qq.ID, Title: qq.Title, Kind: qq.Kind}
		k := keyOf(qq, 0)
		switch qq.Kind {
		case KindGrid:
			for i, r := range qq.Rows {
				rk := keyOf(qq, i)
				qs.Rows = append(qs.Rows, RowSum{Row: r, Counts: counted(qq.Choices, byKey[rk])})
				qs.Answered = max(qs.Answered, figOf[rk].Answered)
			}
		case KindSingle, KindDropdown, KindMultiple:
			qs.Counts = counted(qq.Choices, byKey[k])
		case KindScale, KindRating:
			lo, hi := 1, 5
			if qq.Kind == KindScale {
				lo, hi = int(*qq.Min), int(*qq.Max)
			}
			var steps []string
			for n := lo; n <= hi; n++ {
				steps = append(steps, fmtNum(float64(n)))
			}
			qs.Counts = counted(steps, byKey[k])
		}
		if qq.Kind != KindGrid {
			fig := figOf[k]
			qs.Answered = fig.Answered
			if fig.Numbers > 0 && (qq.Kind == KindNumber || qq.Kind == KindScale || qq.Kind == KindRating) {
				qs.Mean, qs.Least, qs.Most = &fig.Mean, &fig.Least, &fig.Most
			}
			qs.Latest = textsOf[k]
		}
		out.Questions = append(out.Questions, qs)
	}
	return out, nil
}

// counted are the counts of each of values in order (0 for one never
// given), then any other value given (a choice since taken out of the
// question) after them.
func counted(values []string, got map[string]int64) []Count {
	out := make([]Count, 0, len(values))
	for _, v := range values {
		out = append(out, Count{Value: v, N: got[v]})
	}
	var other []string
	for v := range got {
		if !slices.Contains(values, v) {
			other = append(other, v)
		}
	}
	slices.Sort(other)
	for _, v := range other {
		out = append(out, Count{Value: v, N: got[v]})
	}
	return out
}
