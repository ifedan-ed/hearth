package notes

// A diary's days (tree.go KindDiary). A day's page is the file named by
// its date, "2026-12-23.md": the same name in every language, in order of
// time in any file manager, and what other apps with daily notes write.
// Words after the date ("2026-12-23 Lagos.md") are still that day.
//
// Years and months are only a way of showing the one folder: the files
// stay side by side, so nothing moves when a month ends, links by name
// keep working and a sync client has one folder to follow. Days answers
// from the files' names alone, and reads the index only for the months
// asked for, so ten years of days list as quickly as one.
//
// Diaries of before 2026-12-23 have titles written out ("Monday, December
// 21, 2026", in the browser's language). Those files are left as they
// are; writtenDay finds their day.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/order"
)

// NoteDays is a diary as its screen shows it.
type NoteDays struct {
	Months []NoteMonth `json:"months" doc:"Every month with a page, newest first"`
	// Pages are those of the months asked for, newest day first, a day's
	// subpages after it.
	Pages []NotePageInfo `json:"pages" doc:"The pages of the months asked for, newest day first"`
	// Others are the pages that are no day's, in reading order.
	Others []NotePageInfo `json:"others" doc:"Pages that belong to no day"`
}

// NoteMonth is a month of a diary and its days that have a page.
type NoteMonth struct {
	Month string `json:"month" doc:"As 2026-12"`
	Days  []int  `json:"days" doc:"The days of the month with a page, newest first"`
}

// NoteDay is the page of a day.
type NoteDay struct {
	ID string `json:"id"`
	// Made: there was none, and this request made it.
	Made bool `json:"made"`
}

// dayLayout is a day as files, the API and the screen write it.
const dayLayout = "2006-01-02"

// dayOfName is the day a page's name starts with ("" for none). whole:
// the name is the date and nothing more.
func dayOfName(name string) (day string, whole bool) {
	if len(name) < len(dayLayout) {
		return "", false
	}
	day, rest := name[:len(dayLayout)], name[len(dayLayout):]
	if _, err := time.Parse(dayLayout, day); err != nil {
		return "", false
	}
	if r, _ := utf8.DecodeRuneInString(rest); unicode.IsLetter(r) || unicode.IsDigit(r) {
		return "", false // "2026-12-231", "2026-12-23T10"
	}
	return day, rest == ""
}

// dayFile is a page file of a day.
type dayFile struct {
	listed
	day string
	// rank orders the pages of one day: the page named by the date alone,
	// one with words after it, one titled as before 2026-12-23, and the
	// subpages of any.
	rank int
}

const (
	rankDate = iota
	rankNamed
	rankWritten
	rankSubpage
)

// dayOfRel is the day of a page by its path under the section: its own
// name's, or that of the page it is a subpage of. Folders someone made
// for years or months are only groups.
func dayOfRel(rel string) (day string, rank int) {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		d, whole := dayOfName(p)
		switch {
		case d == "":
		case i < len(parts)-1:
			return d, rankSubpage
		case whole:
			return d, rankDate
		default:
			return d, rankNamed
		}
	}
	return "", 0
}

// zeros are the digits nought of the scripts browsers write dates in.
var zeros = []rune{'0', '٠', '۰', '०', '০', '๐', '０'}

// writtenDay is the day of a page whose title is its date written out,
// in any language: a title with the year, the day of the month (and the
// month, where it is a number) and no other number, of the day the page
// was made or one beside it (the zone it was made in is not known). A
// day's number is told apart from its neighbours', so the match is one
// day or none.
func writtenDay(title string, created time.Time) string {
	var nums []int
	in, words := false, false
	for _, r := range title {
		v := -1
		for _, z := range zeros {
			if r >= z && r <= z+9 {
				v = int(r - z)
			}
		}
		if v < 0 {
			in = false
			words = words || unicode.IsLetter(r)
			continue
		}
		if !in {
			nums = append(nums, 0)
		}
		in = true
		if n := &nums[len(nums)-1]; *n < 10000 {
			*n = *n*10 + v
		}
	}
	if !words || len(nums) < 2 || len(nums) > 3 {
		return ""
	}
	slices.Sort(nums)
	for _, off := range []int{0, -1, 1} {
		t := created.UTC().AddDate(0, 0, off)
		y, m, d := t.Date()
		want := []int{d, y}
		if len(nums) == 3 {
			want = append(want, int(m))
			slices.Sort(want)
		}
		if slices.Equal(nums, want) {
			return t.Format(dayLayout)
		}
	}
	return ""
}

// diaryFiles are a section's page files: those of a day, and the index's
// rows of the rest (already read, to find days written out in titles).
func (s *Service) diaryFiles(ctx context.Context, u files.User, dir string) (days []dayFile, rest []store.NotePagesByFilesRow, restFiles map[int64]listed, err error) {
	var found, named []listed
	if err := s.sectionFiles(ctx, u, dir, "", 0, &found); err != nil {
		return nil, nil, nil, err
	}
	for _, f := range found {
		if day, rank := dayOfRel(f.rel); day != "" {
			days = append(days, dayFile{f, day, rank})
		} else {
			named = append(named, f)
		}
	}
	if len(named) == 0 {
		return days, nil, nil, nil
	}
	rows, byID, err := s.rowsOf(ctx, u, named)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, r := range rows {
		if day := writtenDay(r.Title, r.CreatedAt); day != "" {
			days = append(days, dayFile{byID[r.FileID], day, rankWritten})
		} else {
			rest = append(rest, r)
		}
	}
	return days, rest, byID, nil
}

// Days lists a diary's section by day: every month with its days, the
// pages of the months asked for ("2026-12"), and the pages of no day.
func (s *Service) Days(ctx context.Context, u files.User, sectionID int64, months []string) (NoteDays, error) {
	out := NoteDays{Months: []NoteMonth{}, Pages: []NotePageInfo{}, Others: []NotePageInfo{}}
	want := map[string]bool{}
	for _, m := range months {
		if _, err := time.Parse("2006-01", m); err != nil {
			return out, fault.Invalid("month", "Write the month as 2026-12")
		}
		want[m] = true
	}
	sec, secEntry, err := s.visibleDir(ctx, u, sectionID, "section")
	if err != nil {
		return out, err
	}
	days, rest, restFiles, err := s.diaryFiles(ctx, u, sec.Path)
	if err != nil {
		return out, err
	}
	sort.SliceStable(days, func(i, j int) bool {
		a, b := days[i], days[j]
		switch {
		case a.day != b.day:
			return a.day > b.day
		case a.rank != b.rank:
			return a.rank < b.rank
		}
		return strings.ToLower(a.rel) < strings.ToLower(b.rel)
	})
	var open []listed
	for _, d := range days {
		month := d.day[:7]
		if want[month] {
			open = append(open, d.listed)
		}
		if n := len(out.Months); n == 0 || out.Months[n-1].Month != month {
			out.Months = append(out.Months, NoteMonth{Month: month, Days: []int{}})
		}
		m := &out.Months[len(out.Months)-1]
		num := int(d.day[8]-'0')*10 + int(d.day[9]-'0')
		if n := len(m.Days); n == 0 || m.Days[n-1] != num {
			m.Days = append(m.Days, num)
		}
	}
	if len(open) > 0 {
		rows, _, err := s.rowsOf(ctx, u, open)
		if err != nil {
			return out, err
		}
		byFile := map[int64]store.NotePagesByFilesRow{}
		for _, r := range rows {
			byFile[r.FileID] = r
		}
		for _, d := range days {
			r, ok := byFile[d.node.ID]
			if !ok {
				continue
			}
			p := NotePageInfo{ID: r.ID, Title: r.Title, Snippet: r.Snippet, Created: r.CreatedAt, Updated: r.UpdatedAt, Order: r.OrderKey, Day: d.day}
			if d.rank == rankSubpage {
				p.Level = 1
			}
			out.Pages = append(out.Pages, p)
		}
	}
	if len(rest) > 0 {
		out.Others = s.inTreeOrder(rest, restFiles)
	}
	own := make(map[int64]listed, len(days))
	for _, d := range days {
		own[d.node.ID] = d.listed
	}
	for id, f := range restFiles {
		own[id] = f
	}
	placed, err := s.placedIn(ctx, u, secEntry, sectionID, own)
	if err != nil {
		return out, err
	}
	out.Others = append(out.Others, placed...)
	return out, nil
}

// OpenDay is the page of a day in a diary's section, made when there is
// none. Two devices asking at once get the same page: the file's name is
// the day, so only one of them can make it.
func (s *Service) OpenDay(ctx context.Context, u files.User, sectionID int64, day string) (NoteDay, error) {
	if _, err := time.Parse(dayLayout, day); err != nil {
		return NoteDay{}, fault.Invalid("day", "Write the day as 2026-12-23")
	}
	sec, _, err := s.visibleDir(ctx, u, sectionID, "section")
	if err != nil {
		return NoteDay{}, err
	}
	id, days, err := s.findDay(ctx, u, sec.Path, day)
	if err != nil || id != "" {
		return NoteDay{ID: id}, err
	}
	key, err := s.dayKey(ctx, days, day)
	if err != nil {
		return NoteDay{}, err
	}
	id, _, err = s.writePageAt(ctx, u, path.Join(sec.Path, day+".md"), doc.Meta{Order: key}, nil, time.Time{})
	if errors.Is(err, files.ErrPrecondition) || errors.Is(err, files.ErrExists) {
		// Another device made it first.
		if id, _, err = s.findDay(ctx, u, sec.Path, day); err == nil && id == "" {
			err = ErrNotFound
		}
		return NoteDay{ID: id}, err
	}
	if err != nil {
		return NoteDay{}, err
	}
	return NoteDay{ID: id, Made: true}, nil
}

// findDay is the id of a day's page; "" for none, with the section's day
// files.
func (s *Service) findDay(ctx context.Context, u files.User, dir, day string) (string, []dayFile, error) {
	// Nearly always the file named by the date: no need to list the rest.
	if n, err := s.files.Stat(ctx, u, path.Join(dir, day+".md")); err == nil && !n.IsDir {
		if rows, _, err := s.rowsOf(ctx, u, []listed{{node: n, rel: day}}); err == nil && len(rows) == 1 {
			return rows[0].ID, nil, nil
		}
	}
	days, _, _, err := s.diaryFiles(ctx, u, dir)
	if err != nil {
		return "", nil, err
	}
	best := -1
	for i, d := range days {
		if d.day == day && d.rank != rankSubpage && (best < 0 || d.rank < days[best].rank) {
			best = i
		}
	}
	if best < 0 {
		return "", days, nil
	}
	rows, _, err := s.rowsOf(ctx, u, []listed{days[best].listed})
	if err != nil {
		return "", nil, err
	}
	if len(rows) == 0 {
		return "", nil, fmt.Errorf("notes: the page of %s is not indexed", day)
	}
	return rows[0].ID, days, nil
}

// dayKey is the order key of a new day's page: before the newest day
// older than it, so the lists that go by order (the phones' and a public
// link's) have the newest day first too. Days without a key are passed
// over; no other file is written for it.
func (s *Service) dayKey(ctx context.Context, days []dayFile, day string) (string, error) {
	older, newer := "", ""
	var ids []int64
	for _, d := range days {
		if d.rank == rankSubpage {
			continue
		}
		if d.day < day && d.day > older {
			older = d.day
		}
		if d.day > day && (newer == "" || d.day < newer) {
			newer = d.day
		}
	}
	for _, d := range days {
		if d.rank != rankSubpage && (d.day == older || d.day == newer) {
			ids = append(ids, d.node.ID)
		}
	}
	if len(ids) == 0 {
		return order.Between("", ""), nil
	}
	rows, err := s.q().NotePagesByFiles(ctx, ids)
	if err != nil {
		return "", err
	}
	dayByID := map[int64]string{}
	for _, d := range days {
		dayByID[d.node.ID] = d.day
	}
	after, before := "", ""
	for _, r := range rows {
		k := r.OrderKey
		if k == "" {
			continue
		}
		if dayByID[r.FileID] == newer {
			after = max(after, k)
		} else if before == "" || k < before {
			before = k
		}
	}
	if after != "" && before != "" && after >= before {
		after = "" // Someone ordered them by hand: before the older day.
	}
	return order.Between(after, before), nil
}
