package forms

import (
	"cmp"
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
	// Quiz: the scores, on a quiz with an answer key (nil otherwise).
	Quiz *QuizSum `json:"quiz,omitempty"`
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
	// Other: the latest words given beside Other.
	Other []string `json:"other,omitempty"`
	// Ranks: a ranking's items by their average place, first first.
	Ranks []RankSum `json:"ranks,omitempty"`
	// Right: on a quiz, how many answers got this keyed question right.
	Right *int64 `json:"right,omitempty"`
}

// RankSum is one item of a ranking: its average place (1 is first) and
// how many answers placed it.
type RankSum struct {
	Value string  `json:"value"`
	Mean  float64 `json:"mean"`
	N     int64   `json:"n"`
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
	var tally, figures, texts, ranks []string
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
			case KindRanking:
				ranks = append(ranks, k)
			}
		}
		if qq.Other {
			if k := keyOf(qq, 1); k != "" {
				texts = append(texts, k)
			}
		}
	}
	var tallies []store.FormTalliesRow
	var figs []store.FormFiguresRow
	var latest []store.FormLatestTextsRow
	var placed []store.FormRanksRow
	var quiz *QuizSum
	var right map[string]int64
	g, gctx := errgroup.WithContext(ctx)
	if f.Form.Quiz && body.HasKey() {
		// One more read of the rows (only the keys scoring reads), scored
		// here beside the other statements: a right answer depends on the
		// rules and the key, which SQL cannot follow.
		g.Go(func() (err error) {
			quiz, right, err = quizSummary(gctx, q, f.Form.TableID, body, keys)
			return err
		})
	}
	if len(ranks) > 0 {
		g.Go(func() (err error) {
			placed, err = q.FormRanks(gctx, store.FormRanksParams{TableID: f.Form.TableID, Keys: ranks})
			return err
		})
	}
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
	ranksOf := map[string][]RankSum{}
	for _, r := range placed {
		ranksOf[r.Key] = append(ranksOf[r.Key], RankSum{Value: r.Value, Mean: r.Mean, N: r.N})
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
			qs.Counts = counted(qq.choiceList(), byKey[k])
			if qq.Other {
				qs.Other = textsOf[keyOf(qq, 1)]
			}
		case KindRanking:
			qs.Ranks = ranksOf[k]
			slices.SortFunc(qs.Ranks, func(a, b RankSum) int { return cmp.Compare(a.Mean, b.Mean) })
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
	out.Quiz = quiz
	for i := range out.Questions {
		if n, keyed := right[out.Questions[i].ID]; keyed {
			out.Questions[i].Right = &n
		}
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
