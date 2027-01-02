package reader

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Bookmarks, the highlights hub across every file, exporting highlights,
// and the Library's shelves. All of it is one person's own, as marks are.

// Bookmark is a place in a file to come back to.
type Bookmark struct {
	ID int64 `json:"id"`
	// Position is the reader's own place, as Progress.Position.
	Position json.RawMessage `json:"position"`
	Percent  float64         `json:"percent"`
	Label    string          `json:"label"`
	Created  time.Time       `json:"created"`
}

// NewBookmark is a bookmark being made.
type NewBookmark struct {
	Position json.RawMessage `json:"position"`
	Percent  float64         `json:"percent" minimum:"0" maximum:"100"`
	Label    string          `json:"label" maxLength:"200"`
}

var (
	errNoBookmark = fault.New(404, "not_found", "No such bookmark")
	errNoShelf    = fault.New(404, "not_found", "No such shelf")
	errShelfName  = fault.New(409, "shelf_exists", "You already have a shelf of that name")
)

func bookmarkOf(r store.ReaderBookmark) Bookmark {
	return Bookmark{ID: r.ID, Position: json.RawMessage(r.Position), Percent: math.Round(float64(r.Percent)*10) / 10, Label: r.Label, Created: r.CreatedAt}
}

func (s *Service) bookmarks(ctx context.Context, userID, fileID int64) ([]Bookmark, error) {
	rows, err := s.q.ListReaderBookmarks(ctx, store.ListReaderBookmarksParams{UserID: userID, FileID: fileID})
	if err != nil {
		return nil, err
	}
	out := make([]Bookmark, len(rows))
	for i, r := range rows {
		out[i] = bookmarkOf(r)
	}
	return out, nil
}

// AddBookmark keeps a place in a file the person can read.
func (s *Service) AddBookmark(ctx context.Context, u files.User, id int64, b NewBookmark) (Bookmark, error) {
	n, kind, err := s.file(ctx, u, id)
	if err != nil {
		return Bookmark{}, err
	}
	if err := validPosition(kind, b.Position); err != nil {
		return Bookmark{}, err
	}
	row, err := s.q.AddReaderBookmark(ctx, store.AddReaderBookmarkParams{UserID: u.ID, FileID: n.ID, Position: b.Position, Percent: float32(b.Percent), Label: strings.TrimSpace(b.Label)})
	return bookmarkOf(row), err
}

// DeleteBookmark removes one of the person's bookmarks (no access to the
// file needed: one may tidy one's own).
func (s *Service) DeleteBookmark(ctx context.Context, u files.User, id, bookmark int64) error {
	n, err := s.q.DeleteReaderBookmark(ctx, store.DeleteReaderBookmarkParams{ID: bookmark, UserID: u.ID, FileID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return errNoBookmark
	}
	return nil
}

// HubMark is a highlight in the hub: the mark and the file it is in.
type HubMark struct {
	Mark
	FileID int64  `json:"fileId"`
	Title  string `json:"title"`
	Kind   string `json:"kind"`
	// Where is the chapter's title or "Page n".
	Where string `json:"where"`
}

// HubQuery narrows the hub.
type HubQuery struct {
	Words string
	Color string
	// Before is the last mark shown (its created time and id), for the
	// next page; zero for the first.
	BeforeAt time.Time
	BeforeID int64
	Limit    int
}

// Hub lists a person's highlights in every file they can still read,
// newest first. More says there are more after the last.
func (s *Service) Hub(ctx context.Context, u files.User, q HubQuery) ([]HubMark, bool, error) {
	limit := min(max(q.Limit, 1), 500)
	before, beforeID := q.BeforeAt, q.BeforeID
	if before.IsZero() {
		before, beforeID = time.Now().Add(time.Hour), math.MaxInt64
	}
	out := []HubMark{}
	// A page is filled from rows of files the person can still read: a
	// file gone or no longer shared leaves its marks out, so a page may
	// need a further read.
	for len(out) < limit {
		rows, err := s.q.ListAllReaderMarks(ctx, store.ListAllReaderMarksParams{UserID: u.ID, Color: q.Color, Words: likeEscape(strings.TrimSpace(q.Words)),
			BeforeAt: before, BeforeID: beforeID, Lim: int32(limit + 1)})
		if err != nil {
			return nil, false, err
		}
		if len(rows) == 0 {
			return out, false, nil
		}
		shown, err := s.readable(ctx, u, rows)
		if err != nil {
			return nil, false, err
		}
		for i, r := range rows {
			if len(out) == limit {
				return out, true, nil
			}
			if i == limit {
				break // the page is not full: read on from the last one looked at
			}
			before, beforeID = r.CreatedAt, r.ID
			n, ok := shown[r.FileID]
			if !ok {
				continue
			}
			// Taken out of the Library, a file has only its own name.
			if r.Title == "" {
				r.Title = n.Name
			}
			if r.Kind == "" {
				r.Kind = kindOfFile(n)
			}
			m := markOf(store.ReaderMark{ID: r.ID, UserID: r.UserID, FileID: r.FileID, Anchor: r.Anchor, Quote: r.Quote, Note: r.Note, Color: r.Color, Style: r.Style, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
			out = append(out, HubMark{Mark: m, FileID: r.FileID, Title: r.Title, Kind: r.Kind, Where: s.where(ctx, u, r.FileID, r.Kind, r.Anchor)})
		}
		if len(rows) <= limit {
			return out, false, nil
		}
	}
	return out, true, nil
}

// readable is those of the rows' files the person can still read.
func (s *Service) readable(ctx context.Context, u files.User, rows []store.ListAllReaderMarksRow) (map[int64]files.Node, error) {
	ids := []int64{}
	for _, r := range rows {
		if !slices.Contains(ids, r.FileID) {
			ids = append(ids, r.FileID)
		}
	}
	nodes, err := s.files.ByIDs(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	ok := map[int64]files.Node{}
	for _, n := range nodes {
		if !n.IsDir && n.Perm.Has(files.PermRead) {
			ok[n.ID] = n
		}
	}
	return ok, nil
}

// where names a mark's place: "Page 12", or a book's chapter by the
// title the reader gave the mark (anchor's label), else by the cached
// book's contents (a book is never opened just for this).
func (s *Service) where(_ context.Context, _ files.User, fileID int64, kind string, anchor []byte) string {
	var a struct {
		Page    int    `json:"page"`
		Chapter int    `json:"chapter"`
		Label   string `json:"label"`
	}
	_ = json.Unmarshal(anchor, &a)
	if kind == KindPDF || a.Page > 0 {
		return "Page " + strconv.Itoa(a.Page)
	}
	if a.Label != "" {
		return mdLine(a.Label)
	}
	if b := s.books.byFile(fileID); b != nil && a.Chapter < len(b.Chapters) && b.Chapters[a.Chapter].Title != "" {
		return b.Chapters[a.Chapter].Title
	}
	return "Part " + strconv.Itoa(a.Chapter+1)
}

// likeEscape makes words safe inside an ILIKE pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// Export formats.
const (
	ExportMarkdown = "md"
	ExportCSV      = "csv"
	ExportJSON     = "json"
)

// Export is a person's highlights as a file: of one file (id), or of
// every file (id 0), in Markdown, CSV or JSON. It returns the bytes, the
// media type and a file name.
func (s *Service) Export(ctx context.Context, u files.User, id int64, format string) ([]byte, string, string, error) {
	marks, title, err := s.exported(ctx, u, id)
	if err != nil {
		return nil, "", "", err
	}
	name := "Highlights"
	if id != 0 {
		name = "Highlights - " + safeName(title)
	}
	switch format {
	case ExportMarkdown:
		return []byte(Markdown(marks, id != 0)), "text/markdown; charset=utf-8", name + ".md", nil
	case ExportCSV:
		var b bytes.Buffer
		w := csv.NewWriter(&b)
		_ = w.Write([]string{"title", "where", "quote", "note", "colour", "style", "created"})
		for _, m := range marks {
			_ = w.Write([]string{m.Title, m.Where, m.Quote, m.Note, m.Color, m.Style, m.Created.UTC().Format(time.RFC3339)})
		}
		w.Flush()
		return b.Bytes(), "text/csv; charset=utf-8", name + ".csv", w.Error()
	case ExportJSON:
		data, err := json.MarshalIndent(marks, "", "  ")
		return data, "application/json", name + ".json", err
	}
	return nil, "", "", fault.Invalid("bad_format", "Export as md, csv or json")
}

// exported are the marks to export, in reading order within each file,
// files by title; and the one file's title.
func (s *Service) exported(ctx context.Context, u files.User, id int64) ([]HubMark, string, error) {
	var marks []HubMark
	title := ""
	if id != 0 {
		n, kind, err := s.file(ctx, u, id)
		if err != nil {
			return nil, "", err
		}
		ms, err := s.marks(ctx, u.ID, n.ID)
		if err != nil {
			return nil, "", err
		}
		row, err := s.q.TouchReaderProgress(ctx, store.TouchReaderProgressParams{UserID: u.ID, FileID: n.ID, Kind: kind})
		if err != nil {
			return nil, "", err
		}
		title = cmpOr(row.Title, n.Name)
		for _, m := range ms {
			marks = append(marks, HubMark{Mark: m, FileID: n.ID, Title: title, Kind: kind, Where: s.where(ctx, u, n.ID, kind, m.Anchor)})
		}
	} else {
		var at time.Time
		var aid int64
		for {
			page, more, err := s.Hub(ctx, u, HubQuery{BeforeAt: at, BeforeID: aid, Limit: 500})
			if err != nil {
				return nil, "", err
			}
			marks = append(marks, page...)
			if !more || len(page) == 0 {
				break
			}
			at, aid = page[len(page)-1].Created, page[len(page)-1].ID
		}
	}
	slices.SortStableFunc(marks, func(a, b HubMark) int {
		if c := strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)); c != 0 || a.FileID != b.FileID {
			if c == 0 {
				return int(a.FileID - b.FileID)
			}
			return c
		}
		return placeCompare(a.Mark, b.Mark)
	})
	return marks, title, nil
}

// placeCompare orders two marks of one file by where they are.
func placeCompare(a, b Mark) int {
	var x, y struct {
		Chapter, Page, Start int
		Rects                [][4]float64
	}
	_ = json.Unmarshal(a.Anchor, &x)
	_ = json.Unmarshal(b.Anchor, &y)
	top := func(r [][4]float64) float64 {
		if len(r) == 0 {
			return 0
		}
		return r[0][1]
	}
	switch {
	case x.Page != y.Page:
		return x.Page - y.Page
	case x.Chapter != y.Chapter:
		return x.Chapter - y.Chapter
	case x.Start != y.Start:
		return x.Start - y.Start
	}
	if d := top(x.Rects) - top(y.Rects); d != 0 {
		return int(math.Copysign(1, d))
	}
	return 0
}

// Markdown is highlights as a Markdown page: a heading per file (unless
// one), each highlight a quote with its place, and its note under it.
func Markdown(marks []HubMark, one bool) string {
	var b strings.Builder
	last := int64(-1)
	if one && len(marks) > 0 {
		fmt.Fprintf(&b, "# %s\n\n", mdLine(marks[0].Title))
	} else if !one {
		b.WriteString("# Highlights\n\n")
	}
	for _, m := range marks {
		if !one && m.FileID != last {
			fmt.Fprintf(&b, "## %s\n\n", mdLine(m.Title))
			last = m.FileID
		}
		for _, line := range strings.Split(strings.TrimSpace(m.Quote), "\n") {
			fmt.Fprintf(&b, "> %s\n", line)
		}
		fmt.Fprintf(&b, "\n%s", mdLine(m.Where))
		if m.Color != "yellow" || m.Style != "highlight" {
			fmt.Fprintf(&b, " · %s", m.Color)
			if m.Style != "highlight" {
				fmt.Fprintf(&b, ", %s", m.Style)
			}
		}
		b.WriteString("\n\n")
		if note := strings.TrimSpace(m.Note); note != "" {
			b.WriteString(note + "\n\n")
		}
	}
	return b.String()
}

// mdLine keeps text on one line of Markdown.
func mdLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// safeName makes a title fit a file name.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
			return '-'
		}
		return r
	}, mdLine(s))
	if len([]rune(s)) > 100 {
		s = string([]rune(s)[:100])
	}
	return cmpOr(s, "file")
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Shelf is one of a person's shelves in the Library.
type Shelf struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Files int64  `json:"files"`
}

// Shelves lists a person's shelves by name.
func (s *Service) Shelves(ctx context.Context, u files.User) ([]Shelf, error) {
	rows, err := s.q.ListReaderShelves(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Shelf, len(rows))
	for i, r := range rows {
		out[i] = Shelf{ID: r.ID, Name: r.Name, Files: r.Files}
	}
	return out, nil
}

// AddShelf makes a shelf.
func (s *Service) AddShelf(ctx context.Context, u files.User, name string) (Shelf, error) {
	row, err := s.q.AddReaderShelf(ctx, store.AddReaderShelfParams{UserID: u.ID, Name: mdLine(name)})
	if isUnique(err) {
		return Shelf{}, errShelfName
	}
	return Shelf{ID: row.ID, Name: row.Name}, err
}

// RenameShelf renames one of the person's shelves.
func (s *Service) RenameShelf(ctx context.Context, u files.User, shelf int64, name string) error {
	n, err := s.q.RenameReaderShelf(ctx, store.RenameReaderShelfParams{ID: shelf, UserID: u.ID, Name: mdLine(name)})
	if isUnique(err) {
		return errShelfName
	}
	if err == nil && n == 0 {
		return errNoShelf
	}
	return err
}

// DeleteShelf removes a shelf (the files stay in the Library).
func (s *Service) DeleteShelf(ctx context.Context, u files.User, shelf int64) error {
	n, err := s.q.DeleteReaderShelf(ctx, store.DeleteReaderShelfParams{ID: shelf, UserID: u.ID})
	if err == nil && n == 0 {
		return errNoShelf
	}
	return err
}

// Shelve puts a file the person can read on one of their shelves, or
// takes it off.
func (s *Service) Shelve(ctx context.Context, u files.User, shelf, id int64, on bool) error {
	if on {
		n, _, err := s.file(ctx, u, id)
		if err != nil {
			return err
		}
		c, err := s.q.AddToReaderShelf(ctx, store.AddToReaderShelfParams{FileID: n.ID, ShelfID: shelf, UserID: u.ID})
		if err != nil {
			return err
		}
		// Nothing added: already on it, or not one's shelf.
		if c == 0 && !s.ownsShelf(ctx, u, shelf) {
			return errNoShelf
		}
		return nil
	}
	_, err := s.q.RemoveFromReaderShelf(ctx, store.RemoveFromReaderShelfParams{ShelfID: shelf, UserID: u.ID, FileID: id})
	return err
}

func (s *Service) ownsShelf(ctx context.Context, u files.User, shelf int64) bool {
	rows, err := s.q.ListReaderShelves(ctx, u.ID)
	return err == nil && slices.ContainsFunc(rows, func(r store.ListReaderShelvesRow) bool { return r.ID == shelf })
}

// isUnique says whether err is a unique constraint's refusal.
func isUnique(err error) bool {
	var pe interface{ SQLState() string }
	return err != nil && errors.As(err, &pe) && pe.SQLState() == "23505"
}
