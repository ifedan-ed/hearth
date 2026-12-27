package interviews

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/sheets"
)

// The score list of a season (docs/interviews-plan.md, "A season"): each
// applicant with the average of the sheets on them, in the order the organiser
// puts them in. The days of a season may be scored by different criteria, so
// the list has the averages alone.
//
// While the names are hidden on one of its days they are on the whole list:
// everybody has a number given at random, and nothing else that is theirs is
// answered (no id, no day). The order made then is kept apart from the one made
// with names, as a place somebody was given by name would say who they are.
// Neither is ever in what a link reaches: only Ranking reads them.

// Ranking is a season's score list, in the organiser's order.
type Ranking struct {
	Blind bool        `json:"blind" doc:"The names are hidden on one of the season's days"`
	Rows  []RankedRow `json:"rows"`
}

// RankedRow is an applicant in it.
type RankedRow struct {
	Key     int64    `json:"key" doc:"Names them to the server: their number while the names are hidden"`
	Name    string   `json:"name" doc:"Applicant 1, 2, 3 while the names are hidden"`
	Average *float64 `json:"average,omitempty" doc:"The mean of the sheets' averages"`
	Sheets  int      `json:"sheets" doc:"How many sheets are sent"`
	Wanted  int      `json:"wanted" doc:"How many there will be"`
	Placed  bool     `json:"placed" doc:"The organiser has set their place; the others follow by their average"`
}

// blind says whether the names are hidden on one of the season's days.
func (h *held) blind() bool {
	return slices.ContainsFunc(h.days, func(d store.InterviewSeasonDaysRow) bool { return d.InterviewDay.Blind })
}

// numbers brings the list's numbers after a change: hidden again, everybody
// gets a new one and the order made without names begins anew; shown, that
// order is the one with names.
func (h *held) numbers(ctx context.Context, q *store.Queries) error {
	blind := h.blind()
	if blind == h.wasBlind && !blind {
		return nil
	}
	if blind && !h.wasBlind {
		if err := q.InterviewRankForget(ctx, h.row.ID); err != nil {
			return err
		}
	}
	if !blind {
		return q.InterviewRankShown(ctx, h.row.ID)
	}
	return q.InterviewRankNumbers(ctx, h.row.ID)
}

// ranking is the list as it is shown, and as it is exported: the one place
// where names are left out.
func (h *held) ranking(ctx context.Context, q *store.Queries) (Ranking, error) {
	pairs, err := q.InterviewSeasonSheets(ctx, h.row.ID)
	if err != nil {
		return Ranking{}, err
	}
	type line struct {
		RankedRow
		place *int32
	}
	blind := h.blind()
	of := map[int64][]store.InterviewSeasonSheetsRow{}
	for _, p := range pairs {
		of[p.Applicant] = append(of[p.Applicant], p)
	}
	var lines []line
	for _, l := range h.listed {
		a := l.InterviewApplicant
		x := line{RankedRow: RankedRow{Key: a.ID, Name: a.Name}, place: a.Place}
		var averages []float64
		for _, p := range of[a.ID] {
			x.Wanted++
			if !p.Done {
				continue
			}
			x.Sheets++
			if v := marksOf(store.InterviewSheet{Marks: p.Marks}).average(); v != nil {
				averages = append(averages, *v)
			}
		}
		if a.Declined && x.Sheets == 0 {
			continue
		}
		x.Average = mean(averages)
		if blind {
			n := int64(0)
			if a.BlindNo != nil {
				n = int64(*a.BlindNo)
			}
			x.Key, x.Name, x.place = n, "Applicant "+strconv.FormatInt(n, 10), a.BlindPlace
		}
		x.Placed = x.place != nil
		lines = append(lines, x)
	}
	slices.SortFunc(lines, func(a, b line) int {
		if a.Placed && b.Placed {
			return cmp.Compare(*a.place, *b.place)
		}
		if a.Placed != b.Placed {
			return first(a.Placed)
		}
		if a.Average != nil && b.Average != nil && *a.Average != *b.Average {
			return cmp.Compare(*b.Average, *a.Average)
		}
		if (a.Average == nil) != (b.Average == nil) {
			return first(a.Average != nil)
		}
		if blind {
			return cmp.Compare(a.Key, b.Key)
		}
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Key, b.Key))
	})
	out := Ranking{Blind: blind, Rows: make([]RankedRow, len(lines))}
	for i, x := range lines {
		out.Rows[i] = x.RankedRow
	}
	return out, nil
}

func first(yes bool) int {
	if yes {
		return -1
	}
	return 1
}

// Ranking is the score list of one of owner's seasons.
func (s *Service) Ranking(ctx context.Context, owner, id int64) (Ranking, error) {
	row, err := s.q.InterviewSeason(ctx, store.InterviewSeasonParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return Ranking{}, ErrNoSeason
	}
	if err != nil {
		return Ranking{}, err
	}
	h := &held{s: s, row: row}
	if err := h.read(ctx, s.q); err != nil {
		return Ranking{}, err
	}
	// A list hidden before it had numbers.
	if h.blind() && slices.ContainsFunc(h.listed, func(l store.InterviewListedRow) bool { return l.InterviewApplicant.BlindNo == nil }) {
		return s.ranked(ctx, owner, id, func(*store.Queries, *held) error { return nil })
	}
	return h.ranking(ctx, s.q)
}

// ranked changes something of the list and answers with it.
func (s *Service) ranked(ctx context.Context, owner, id int64, fn func(q *store.Queries, h *held) error) (Ranking, error) {
	if _, err := s.inSeason(ctx, owner, id, fn); err != nil {
		return Ranking{}, err
	}
	return s.Ranking(ctx, owner, id)
}

// Rank puts an applicant at a place, 1 being the first. blind is how the list
// was when the organiser moved them: a key means somebody else otherwise.
// Everybody down to there has a place set from now on, and those after go on
// following their averages.
func (s *Service) Rank(ctx context.Context, owner, id, key int64, to int, blind bool) (Ranking, error) {
	return s.ranked(ctx, owner, id, func(q *store.Queries, h *held) error {
		if h.blind() != blind {
			return ErrChanged
		}
		list, err := h.ranking(ctx, q)
		if err != nil {
			return err
		}
		from := slices.IndexFunc(list.Rows, func(r RankedRow) bool { return r.Key == key })
		if from < 0 {
			return ErrNotFound
		}
		to := max(1, min(to, len(list.Rows))) - 1
		row, set := list.Rows[from], 0
		for set < len(list.Rows) && list.Rows[set].Placed {
			set++
		}
		if !row.Placed && to < set {
			set++
		}
		set = max(set, to+1)
		rows := slices.Insert(slices.Delete(list.Rows, from, from+1), to, row)
		keys := make([]int64, 0, set)
		for _, r := range rows[:set] {
			keys = append(keys, r.Key)
		}
		if blind {
			return q.InterviewRankBlind(ctx, store.InterviewRankBlindParams{SeasonID: id, Numbers: keys})
		}
		return q.InterviewRank(ctx, store.InterviewRankParams{SeasonID: id, Applicants: keys})
	})
}

// ShowNames shows the names on the list and on every day of the season.
func (s *Service) ShowNames(ctx context.Context, owner int64, name string, id int64) (Ranking, error) {
	return s.ranked(ctx, owner, id, func(q *store.Queries, h *held) error {
		days, err := q.InterviewSeasonShown(ctx, &id)
		if err != nil {
			return err
		}
		for _, day := range days {
			if err := audit.Record(ctx, q, audit.Actor{ID: owner, Name: name}, AuditNamesShown, audit.Target{Type: "interview_day", ID: day}, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// RankingFile writes the list as a workbook. It is made from Ranking, so it
// has names only when the list has.
func (s *Service) RankingFile(ctx context.Context, owner, id int64) (func(io.Writer) error, error) {
	list, err := s.Ranking(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	return func(out io.Writer) error {
		x, err := sheets.NewXLSX(out, "Scores", []int{8, 32, 12, 12, 12})
		if err != nil {
			return err
		}
		if err := x.Header([]string{"Place", "Applicant", "Average", "Sheets", "Of"}); err != nil {
			return err
		}
		number := func(v float64) sheets.Cell { return sheets.Cell{Kind: sheets.Number, Num: v} }
		for i, r := range list.Rows {
			average := sheets.Cell{}
			if r.Average != nil {
				average = number(*r.Average)
			}
			if err := x.Row([]sheets.Cell{number(float64(i + 1)), {Text: r.Name}, average, number(float64(r.Sheets)), number(float64(r.Wanted))}); err != nil {
				return err
			}
		}
		return x.Close()
	}, nil
}
