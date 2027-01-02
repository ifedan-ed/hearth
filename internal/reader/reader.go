// Package reader is Hearth's reading view for EPUB books and PDFs: where
// one is in each (the Library), personal highlights and notes, the books'
// chapters as safe HTML, and read aloud through LiteLLM's speech models.
// Audiobooks are in the Library too (audiobook.go): an .m4b file or a
// folder of audio files, with its tracks and chapters, played by the
// browser from the files themselves.
//
// Nothing here changes the files: progress, highlights and notes are one
// person's own, kept in Postgres (migration 00027) and never shown to
// anyone else. Every file is opened through internal/files as the person,
// so whoever cannot read a file cannot open it in the reader either.
//
// EPUBs are taken apart on the server (epub.go, sanitize.go) rather than
// in the browser: the page's Content-Security-Policy allows no frames of
// blob: pages and no book scripts, and a chapter cleaned here is plain
// HTML the browser draws in Hearth's own reading column. PDFs are drawn
// by pdf.js in the browser; the server only keeps their progress and
// marks.
package reader

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/index"
	"hearth/internal/lookback"
)

// Kinds of file the reader opens.
const (
	KindEPUB = "epub"
	KindPDF  = "pdf"
)

// Instance means "the admins' model and voice" in a person's choice.
const Instance = "instance"

// MaxSpeech is the most text read aloud in one request: a paragraph. The
// browser sends sentence by sentence.
const MaxSpeech = 2000

// SpeechTime is the longest one such request may keep its place among
// those spoken at once (a variable for the tests).
var SpeechTime = 5 * time.Minute

// Refusals.
var (
	ErrNotReadable = fault.Invalid("not_readable", "Only EPUB books, PDFs and audiobooks open in the reader")
	errNoChapter   = fault.New(404, "not_found", "No such chapter")
	errNoResource  = fault.New(404, "not_found", "Not in this book")
	errBadBook     = fault.Invalid("bad_book", "This EPUB cannot be read: it is damaged or not an EPUB")
	errBigBook     = fault.New(413, "too_large", "This book is too large to read here (at most 100 MB)")
	errNoMark      = fault.New(404, "not_found", "No such highlight")
	errSpeechOff   = fault.New(503, "speech_off", "Read aloud is not set up on this server")
	errModel       = fault.Invalid("bad_model", "That speech model is not offered")
	errModels      = fault.New(502, "models_unreachable", "The list of speech models could not be fetched")
	errBadAnchor   = fault.Invalid("bad_anchor", "That place in the file is not valid")
)

// Service is the readers on the server.
type Service struct {
	q     *store.Queries
	files *files.Service
	books *cache
	tts   *speech // nil: no model proxy, read aloud is off
	// content is the content index, which searches inside PDFs (nil:
	// not set up, and PDFs cannot be searched).
	content *index.Service
	log     *slog.Logger
	// slots bounds speech requests in flight across everyone.
	slots chan struct{}
}

// Deps is what the service needs.
type Deps struct {
	Pool  *pgxpool.Pool
	Files *files.Service
	// LiteLLMURL empty turns read aloud off; it is never reached another
	// way.
	LiteLLMURL, LiteLLMKey string
	// Content is the content index (searching inside PDFs).
	Content *index.Service
	Log     *slog.Logger
}

// New builds the service.
func New(d Deps) *Service {
	s := &Service{q: store.New(d.Pool), files: d.Files, books: newCache(192 << 20), content: d.Content, log: d.Log, slots: make(chan struct{}, 16)}
	if d.LiteLLMURL != "" {
		s.tts = newSpeech(d.LiteLLMURL, d.LiteLLMKey)
	}
	return s
}

// KindOf says how the reader opens a file, or "" when it does not.
func KindOf(name, mime string) string {
	switch {
	case mime == "application/epub+zip" || strings.EqualFold(path.Ext(name), ".epub"):
		return KindEPUB
	case mime == "application/pdf" || strings.EqualFold(path.Ext(name), ".pdf"):
		return KindPDF
	}
	return ""
}

// node finds a file or folder by id as the person sees it. Anything they
// cannot see or read is "not found", the same as one that does not exist.
func (s *Service) node(ctx context.Context, u files.User, id int64) (files.Node, error) {
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, err
	}
	if len(nodes) == 0 || !nodes[0].Perm.Has(files.PermRead) {
		return files.Node{}, files.ErrNotFound
	}
	return nodes[0], nil
}

// kindOfFile is how the reader opens a file: KindOf's kinds, or an
// audiobook for an .m4b.
func kindOfFile(n files.Node) string {
	if k := KindOf(n.Name, n.Mime); k != "" {
		return k
	}
	if isAudiobookFile(n.Name) {
		return KindAudiobook
	}
	return ""
}

// file finds what the reader has of id for the person: a file it opens,
// or a folder the person added to their Library as an audiobook. Any
// other folder is "not found": only Open adds one.
func (s *Service) file(ctx context.Context, u files.User, id int64) (files.Node, string, error) {
	n, err := s.node(ctx, u, id)
	if err != nil {
		return files.Node{}, "", err
	}
	if n.IsDir {
		row, err := s.q.GetReaderProgress(ctx, store.GetReaderProgressParams{UserID: u.ID, FileID: n.ID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Kind != KindAudiobook) {
			return files.Node{}, "", files.ErrNotFound
		}
		if err != nil {
			return files.Node{}, "", err
		}
		return n, KindAudiobook, nil
	}
	kind := kindOfFile(n)
	if kind == "" {
		return files.Node{}, "", ErrNotReadable
	}
	return n, kind, nil
}

// book opens (or finds in the cache) an EPUB the person can read.
func (s *Service) book(ctx context.Context, u files.User, n files.Node) (*Book, error) {
	// One who leaves does not end the reading for the others who asked.
	ctx = context.WithoutCancel(ctx)
	return s.books.open(bookKey{id: n.ID, etag: n.ETag}, func() (*Book, error) { return s.readBook(ctx, u, n) })
}

// readBook reads a book from its file.
func (s *Service) readBook(ctx context.Context, u files.User, n files.Node) (*Book, error) {
	if n.Size > MaxBook {
		return nil, errBigBook
	}
	// Reading through files.Read checks the person may read it (again),
	// and applies decryption at rest.
	r, _, err := s.files.Read(ctx, u, n.Path, 0, -1)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, MaxBook+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBook {
		return nil, errBigBook
	}
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	switch {
	case errors.Is(err, ErrTooLarge):
		return nil, errBigBook
	case err != nil:
		return nil, errBadBook
	}
	return b, nil
}

// Opened is a file opened in the reader: the file, what kind it is, where
// the person was, their marks, and for an EPUB its contents.
type Opened struct {
	File     files.Node `json:"file"`
	Kind     string     `json:"kind"`
	Title    string     `json:"title"`
	Author   string     `json:"author,omitempty"`
	Language string     `json:"language,omitempty"`
	Progress Progress   `json:"progress"`
	Marks    []Mark     `json:"marks"`
	// Bookmarks are the person's places to come back to (bookmarks.go).
	Bookmarks []Bookmark `json:"bookmarks"`
	// EPUB only: the chapters in reading order and the table of contents.
	Chapters []Chapter  `json:"chapters,omitempty"`
	TOC      []TOCEntry `json:"toc,omitempty"`
	// An audiobook only: its tracks and chapters (audiobook.go).
	Audio *Audiobook `json:"audio,omitempty"`
}

// Progress is where a person is in a file.
type Progress struct {
	// Position is the reader's own: {"chapter": n, "at": 0..1} for an
	// EPUB, {"page": n, "at": 0..1} for a PDF, with the PDF's zoom as
	// chosen ("zoom": a factor 0.5..4, "width" or "page"); for an
	// audiobook {"t": seconds from its start}, with the speed it plays
	// at ("speed": 0.5..3).
	Position json.RawMessage `json:"position"`
	Percent  float64         `json:"percent"`
	OpenedAt time.Time       `json:"openedAt"`
	// UpdatedAt is when the place was last saved, from any device.
	UpdatedAt time.Time `json:"updatedAt"`
}

// Open opens a file in the reader for a person: it goes to the top of
// their Library. Opening a folder adds it as an audiobook, when it has
// audio files directly inside it (audiobook.go).
func (s *Service) Open(ctx context.Context, u files.User, id int64) (Opened, error) {
	n, err := s.node(ctx, u, id)
	if err != nil {
		return Opened{}, err
	}
	kind := KindAudiobook
	if !n.IsDir {
		if kind = kindOfFile(n); kind == "" {
			return Opened{}, ErrNotReadable
		}
	}
	out := Opened{File: n, Kind: kind, Title: strings.TrimSuffix(n.Name, path.Ext(n.Name))}
	switch kind {
	case KindEPUB:
		b, err := s.book(ctx, u, n)
		if err != nil {
			return Opened{}, err
		}
		if b.Title != "" {
			out.Title = b.Title
		}
		out.Author, out.Language, out.Chapters, out.TOC = b.Author, b.Language, b.Chapters, b.TOC
	case KindAudiobook:
		m, err := s.audiobook(ctx, u, n)
		if err != nil {
			return Opened{}, err
		}
		out.Title, out.Author, out.Audio = m.Title, m.Author, &m.Audiobook
	}
	row, err := s.q.TouchReaderProgress(ctx, store.TouchReaderProgressParams{UserID: u.ID, FileID: n.ID, Kind: kind, Title: out.Title, Author: out.Author})
	if lookback.Refused(err) {
		// A copy keeps no place: the one of that night, if there was one.
		if row, err = s.q.GetReaderProgress(ctx, store.GetReaderProgressParams{UserID: u.ID, FileID: n.ID}); db.NotFound(err) {
			row.Position, err = []byte("{}"), nil
		}
	}
	if err != nil {
		return Opened{}, err
	}
	out.Progress = progressOf(row)
	if out.Marks, err = s.marks(ctx, u.ID, n.ID); err != nil {
		return Opened{}, err
	}
	if out.Bookmarks, err = s.bookmarks(ctx, u.ID, n.ID); err != nil {
		return Opened{}, err
	}
	return out, nil
}

func progressOf(r store.ReaderProgress) Progress {
	return Progress{Position: json.RawMessage(r.Position), Percent: float64(r.Percent), OpenedAt: r.OpenedAt, UpdatedAt: r.UpdatedAt}
}

// Chapter is one chapter of an EPUB as safe HTML. resourceURL makes a
// picture's address from its path in the book.
func (s *Service) Chapter(ctx context.Context, u files.User, id int64, i int, resourceURL func(string) string) (string, error) {
	n, kind, err := s.file(ctx, u, id)
	if err != nil {
		return "", err
	}
	if kind != KindEPUB {
		return "", ErrNotReadable
	}
	b, err := s.book(ctx, u, n)
	if err != nil {
		return "", err
	}
	if i < 0 || i >= len(b.Chapters) {
		return "", errNoChapter
	}
	html, err := b.Chapter(i, resourceURL)
	if errors.Is(err, ErrTooLarge) {
		return "", errBigBook
	}
	return html, err
}

// Resource is a picture inside an EPUB, with its media type and the
// book's etag (the picture changes only with the book).
func (s *Service) Resource(ctx context.Context, u files.User, id int64, name string) ([]byte, string, string, error) {
	n, kind, err := s.file(ctx, u, id)
	if err != nil {
		return nil, "", "", err
	}
	if kind != KindEPUB {
		return nil, "", "", ErrNotReadable
	}
	b, err := s.book(ctx, u, n)
	if err != nil {
		return nil, "", "", err
	}
	data, media, err := b.Resource(name)
	if err != nil {
		return nil, "", "", errNoResource
	}
	return data, media, n.ETag, nil
}

// SaveProgress records where a person is.
type SaveProgress struct {
	Position json.RawMessage `json:"position" doc:"The reader's own place: {chapter, at}, {page, at, zoom} or, in an audiobook, {t, speed}"`
	Percent  float64         `json:"percent" minimum:"0" maximum:"100"`
	// Title: a PDF's own title, which only the browser reads (pdf.js).
	Title string `json:"title,omitempty" maxLength:"500"`
}

// Save records progress in a file the person can read.
func (s *Service) Save(ctx context.Context, u files.User, id int64, p SaveProgress) (Progress, error) {
	n, kind, err := s.file(ctx, u, id)
	if err != nil {
		return Progress{}, err
	}
	if err := validPosition(kind, p.Position); err != nil {
		return Progress{}, err
	}
	row, err := s.q.SaveReaderProgress(ctx, store.SaveReaderProgressParams{UserID: u.ID, FileID: n.ID, Position: p.Position, Percent: float32(p.Percent), Title: p.Title})
	if errors.Is(err, pgx.ErrNoRows) {
		// Saved before the file was opened (a second tab after the Library
		// entry was removed): open it first.
		if _, err := s.q.TouchReaderProgress(ctx, store.TouchReaderProgressParams{UserID: u.ID, FileID: n.ID, Kind: kind, Title: p.Title}); err != nil {
			return Progress{}, err
		}
		row, err = s.q.SaveReaderProgress(ctx, store.SaveReaderProgressParams{UserID: u.ID, FileID: n.ID, Position: p.Position, Percent: float32(p.Percent), Title: p.Title})
	}
	if err != nil {
		return Progress{}, err
	}
	return progressOf(row), nil
}

// validPosition checks a position's shape, so the reader never gets back
// something it cannot use.
func validPosition(kind string, raw json.RawMessage) error {
	if kind == KindAudiobook {
		return validAudioPosition(raw)
	}
	var p struct {
		Chapter *int     `json:"chapter"`
		Page    *int     `json:"page"`
		At      *float64 `json:"at"`
		// Zoom: a PDF's zoom kept with the place (optional).
		Zoom json.RawMessage `json:"zoom"`
	}
	if len(raw) > 512 || json.Unmarshal(raw, &p) != nil || p.At == nil || *p.At < 0 || *p.At > 1 {
		return errBadAnchor
	}
	if kind == KindEPUB && (p.Chapter == nil || *p.Chapter < 0) {
		return errBadAnchor
	}
	if kind == KindPDF && (p.Page == nil || *p.Page < 1) {
		return errBadAnchor
	}
	if len(p.Zoom) > 0 && (kind != KindPDF || !validZoom(p.Zoom)) {
		return errBadAnchor
	}
	return nil
}

// validZoom says whether a PDF's kept zoom is one the reader shows: a
// factor in its range (web/src/screens/reader/layout.ts, MIN_ZOOM and
// MAX_ZOOM) or one of its two fits.
func validZoom(raw json.RawMessage) bool {
	var fit string
	if json.Unmarshal(raw, &fit) == nil {
		return fit == "width" || fit == "page"
	}
	var z float64
	return json.Unmarshal(raw, &z) == nil && z >= 0.5 && z <= 4
}

// LibraryItem is a file in a person's Library.
type LibraryItem struct {
	File     files.Node `json:"file"`
	Kind     string     `json:"kind"`
	Title    string     `json:"title"`
	Author   string     `json:"author,omitempty"`
	Percent  float64    `json:"percent"`
	OpenedAt time.Time  `json:"openedAt"`
	// ReadAt is when the place was last saved (zero: never read on).
	ReadAt time.Time `json:"readAt"`
	Marks  int64     `json:"marks"`
	// Shelves are the ids of the person's shelves it is on.
	Shelves []int64 `json:"shelves"`
	// Audio is an audiobook's length, narrator and cover.
	Audio *AudioSummary `json:"audio,omitempty"`
}

// Library lists what a person opened in the reader, latest first, leaving
// out what they can no longer see.
func (s *Service) Library(ctx context.Context, u files.User) ([]LibraryItem, error) {
	rows, err := s.q.ListReaderProgress(ctx, store.ListReaderProgressParams{UserID: u.ID, Limit: 500})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(rows))
	var audioIDs []int64
	for i, r := range rows {
		ids[i] = r.FileID
		if r.Kind == KindAudiobook {
			audioIDs = append(audioIDs, r.FileID)
		}
	}
	nodes, err := s.files.ByIDs(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	audio, err := s.audioSummaries(ctx, audioIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]files.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	// The marks' counts and the shelves in one statement each, never one
	// per file.
	counts, err := s.q.CountReaderMarksByFile(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	marks := make(map[int64]int64, len(counts))
	for _, c := range counts {
		marks[c.FileID] = c.Marks
	}
	on, err := s.q.ReaderShelfFiles(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	shelves := map[int64][]int64{}
	for _, o := range on {
		shelves[o.FileID] = append(shelves[o.FileID], o.ShelfID)
	}
	out := []LibraryItem{}
	for _, r := range rows {
		n, ok := byID[r.FileID]
		if !ok {
			continue
		}
		readAt := r.UpdatedAt
		if string(r.Position) == "{}" {
			readAt = time.Time{}
		}
		sh := shelves[r.FileID]
		if sh == nil {
			sh = []int64{}
		}
		out = append(out, LibraryItem{File: n, Kind: r.Kind, Title: r.Title, Author: r.Author, Percent: float64(r.Percent), OpenedAt: r.OpenedAt,
			ReadAt: readAt, Marks: marks[r.FileID], Shelves: sh, Audio: audio[r.FileID]})
	}
	return out, nil
}

// Forget takes a file out of a person's Library (its marks stay, for when
// it is opened again).
func (s *Service) Forget(ctx context.Context, u files.User, id int64) error {
	return s.q.DeleteReaderProgress(ctx, store.DeleteReaderProgressParams{UserID: u.ID, FileID: id})
}

// Mark is a highlight, with or without a note.
type Mark struct {
	ID int64 `json:"id"`
	// Anchor is where: {"chapter": n, "start": a, "end": b} in an EPUB
	// (offsets into the chapter's text), {"page": n, "rects": [[x0, y0,
	// x1, y1], ...]} in a PDF (fractions of the page).
	Anchor  json.RawMessage `json:"anchor"`
	Quote   string          `json:"quote"`
	Note    string          `json:"note"`
	Color   string          `json:"color"`
	Style   string          `json:"style" enum:"highlight,underline,strike"`
	Created time.Time       `json:"created"`
	Updated time.Time       `json:"updated"`
}

// NewMark is a highlight being made.
type NewMark struct {
	Anchor json.RawMessage `json:"anchor"`
	Quote  string          `json:"quote" maxLength:"5000"`
	Note   string          `json:"note,omitempty" maxLength:"10000"`
	Color  string          `json:"color,omitempty" enum:"yellow,green,blue,pink,purple"`
	Style  string          `json:"style,omitempty" enum:"highlight,underline,strike"`
}

// MarkChange edits a mark's note, colour and style.
type MarkChange struct {
	Note  string `json:"note" maxLength:"10000"`
	Color string `json:"color" enum:"yellow,green,blue,pink,purple"`
	// Style empty keeps a highlight.
	Style string `json:"style,omitempty" enum:"highlight,underline,strike"`
}

func markOf(r store.ReaderMark) Mark {
	return Mark{ID: r.ID, Anchor: json.RawMessage(r.Anchor), Quote: r.Quote, Note: r.Note, Color: r.Color, Style: r.Style, Created: r.CreatedAt, Updated: r.UpdatedAt}
}

func (s *Service) marks(ctx context.Context, userID, fileID int64) ([]Mark, error) {
	rows, err := s.q.ListReaderMarks(ctx, store.ListReaderMarksParams{UserID: userID, FileID: fileID})
	if err != nil {
		return nil, err
	}
	out := make([]Mark, len(rows))
	for i, r := range rows {
		out[i] = markOf(r)
	}
	return out, nil
}

// Marks lists a person's marks in a file they can read.
func (s *Service) Marks(ctx context.Context, u files.User, id int64) ([]Mark, error) {
	n, _, err := s.file(ctx, u, id)
	if err != nil {
		return nil, err
	}
	return s.marks(ctx, u.ID, n.ID)
}

// AddMark adds a highlight (and note) to a file the person can read.
func (s *Service) AddMark(ctx context.Context, u files.User, id int64, m NewMark) (Mark, error) {
	n, kind, err := s.file(ctx, u, id)
	if err != nil {
		return Mark{}, err
	}
	if err := validAnchor(kind, m.Anchor); err != nil {
		return Mark{}, err
	}
	if m.Color == "" {
		m.Color = "yellow"
	}
	if m.Style == "" {
		m.Style = "highlight"
	}
	row, err := s.q.AddReaderMark(ctx, store.AddReaderMarkParams{UserID: u.ID, FileID: n.ID, Anchor: m.Anchor, Quote: m.Quote, Note: m.Note, Color: m.Color, Style: m.Style})
	return markOf(row), err
}

// validAnchor checks a mark's place has the shape its kind of file uses.
func validAnchor(kind string, raw json.RawMessage) error {
	if len(raw) > 64<<10 {
		return errBadAnchor
	}
	switch kind {
	case KindAudiobook:
		// An audiobook has bookmarks, not highlights.
		return errBadAnchor
	case KindEPUB:
		var a struct {
			Chapter *int `json:"chapter"`
			Start   *int `json:"start"`
			End     *int `json:"end"`
		}
		if json.Unmarshal(raw, &a) != nil || a.Chapter == nil || a.Start == nil || a.End == nil || *a.Chapter < 0 || *a.Start < 0 || *a.End <= *a.Start {
			return errBadAnchor
		}
	case KindPDF:
		var a struct {
			Page  *int         `json:"page"`
			Rects [][4]float64 `json:"rects"`
		}
		if json.Unmarshal(raw, &a) != nil || a.Page == nil || *a.Page < 1 || len(a.Rects) == 0 || len(a.Rects) > 500 {
			return errBadAnchor
		}
		for _, r := range a.Rects {
			for _, v := range r {
				if v < -0.01 || v > 1.01 {
					return errBadAnchor
				}
			}
		}
	}
	return nil
}

// ChangeMark edits one of a person's own marks.
func (s *Service) ChangeMark(ctx context.Context, u files.User, id, markID int64, c MarkChange) (Mark, error) {
	n, _, err := s.file(ctx, u, id)
	if err != nil {
		return Mark{}, err
	}
	if c.Style == "" {
		c.Style = "highlight"
	}
	row, err := s.q.UpdateReaderMark(ctx, store.UpdateReaderMarkParams{ID: markID, UserID: u.ID, FileID: n.ID, Note: c.Note, Color: c.Color, Style: c.Style})
	if errors.Is(err, pgx.ErrNoRows) {
		return Mark{}, errNoMark
	}
	return markOf(row), err
}

// DeleteMark removes one of a person's own marks. Removing a mark needs no
// access to the file any more: one may tidy one's own notes.
func (s *Service) DeleteMark(ctx context.Context, u files.User, id, markID int64) error {
	n, err := s.q.DeleteReaderMark(ctx, store.DeleteReaderMarkParams{ID: markID, UserID: u.ID, FileID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return errNoMark
	}
	return nil
}

// Settings are a person's reading choices.
type Settings struct {
	// Model is "instance" (the admins' model and voice) or a model name.
	Model string  `json:"model" minLength:"1" maxLength:"200"`
	Voice string  `json:"voice" maxLength:"64" doc:"With a model of one's own: its voice"`
	Speed float64 `json:"speed" minimum:"0.5" maximum:"3"`
	// Theme is the reading column's colours; auto (the default) follows
	// Hearth's own light or dark, in the browser.
	Theme string `json:"theme" enum:"auto,light,sepia,dark"`
	Font  int    `json:"fontSize" minimum:"12" maximum:"32"`
	Width string `json:"width" enum:"narrow,normal,wide"`
	// A book's typeface, the space between its lines, its margins, and
	// whether it scrolls or turns pages. Left out, each keeps what was
	// saved before.
	Face       string  `json:"face,omitempty" enum:"original,sans,literata,atkinson"`
	LineHeight float64 `json:"lineHeight,omitempty" minimum:"1.2" maximum:"2.2"`
	Margins    string  `json:"margins,omitempty" enum:"small,normal,large"`
	Flow       string  `json:"flow,omitempty" enum:"scroll,pages"`
	// TranslateTo is the language Look up gives words in, the last one
	// chosen. Left out, it keeps what was saved before.
	TranslateTo string `json:"translateTo,omitempty" enum:"es,fr,en"`
}

// Mine is a person's settings with what read aloud uses.
type Mine struct {
	Settings
	// Speech: read aloud is set up (a model proxy is there).
	Speech       bool   `json:"speech"`
	DefaultModel string `json:"defaultModel"`
	DefaultVoice string `json:"defaultVoice"`
}

// Admin is the admins' read-aloud model and voice.
type Admin struct {
	Model string `json:"model" minLength:"1" maxLength:"200"`
	Voice string `json:"voice" minLength:"1" maxLength:"64"`
	// Models are the speech models LiteLLM offers, with their voices
	// (read only).
	Models []SpeechModel `json:"models" readOnly:"true"`
}

func (s *Service) admin(ctx context.Context) (store.ReaderSetting, error) {
	row, err := s.q.GetReaderSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := s.q.EnsureReaderSettings(ctx); err != nil {
			return row, err
		}
		row, err = s.q.GetReaderSettings(ctx)
	}
	return row, err
}

func (s *Service) settings(ctx context.Context, userID int64) (Settings, error) {
	row, err := s.q.GetUserReader(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{Model: Instance, Speed: 1, Theme: "auto", Font: 18, Width: "normal", Face: "original", LineHeight: 1.65, Margins: "normal", Flow: "scroll", TranslateTo: "es"}, nil
	}
	return Settings{Model: row.Model, Voice: row.Voice, Speed: float64(row.Speed), Theme: row.Theme, Font: int(row.FontSize), Width: row.Width,
		Face: row.Font, LineHeight: math.Round(float64(row.LineHeight)*100) / 100, Margins: row.Margins, Flow: row.Flow, TranslateTo: row.TranslateTo}, err
}

// For is a person's reading settings.
func (s *Service) For(ctx context.Context, userID int64) (Mine, error) {
	set, err := s.settings(ctx, userID)
	if err != nil {
		return Mine{}, err
	}
	a, err := s.admin(ctx)
	if err != nil {
		return Mine{}, err
	}
	return Mine{Settings: set, Speech: s.tts != nil, DefaultModel: a.Model, DefaultVoice: a.Voice}, nil
}

// SetMine saves a person's reading settings. A model of their own must be
// one LiteLLM offers, with one of its voices (checkVoice). Only a new
// model or voice is checked: the reading view saves its colours and
// speed with the same model and voice, and those saves ask nothing of
// LiteLLM.
func (s *Service) SetMine(ctx context.Context, userID int64, set Settings) (Mine, error) {
	set.Voice = strings.TrimSpace(set.Voice)
	was, err := s.settings(ctx, userID)
	if err != nil {
		return Mine{}, err
	}
	// What was left out stays as it was.
	set.Face = cmp.Or(set.Face, was.Face)
	set.Margins = cmp.Or(set.Margins, was.Margins)
	set.Flow = cmp.Or(set.Flow, was.Flow)
	set.LineHeight = cmp.Or(set.LineHeight, was.LineHeight)
	set.TranslateTo = cmp.Or(set.TranslateTo, was.TranslateTo)
	if set.Model != Instance {
		if was.Model != set.Model || was.Voice != set.Voice {
			if err := s.checkVoice(ctx, set.Model, set.Voice); err != nil {
				return Mine{}, err
			}
		}
	}
	err = s.q.PutUserReader(ctx, store.PutUserReaderParams{UserID: userID, Model: set.Model, Voice: set.Voice,
		Speed: float32(set.Speed), Theme: set.Theme, FontSize: int32(set.Font), Width: set.Width,
		Font: set.Face, LineHeight: float32(set.LineHeight), Margins: set.Margins, Flow: set.Flow, TranslateTo: set.TranslateTo})
	if err != nil {
		return Mine{}, err
	}
	return s.For(ctx, userID)
}

// Models are the speech models LiteLLM offers and their voices.
func (s *Service) Models(ctx context.Context) ([]SpeechModel, error) {
	if s.tts == nil {
		return nil, errSpeechOff
	}
	m, err := s.tts.Models(ctx)
	if err != nil {
		s.log.Warn("reader: speech models", "err", err)
		return nil, errModels
	}
	return m, nil
}

// checkVoice refuses a model LiteLLM does not offer for speech, and a
// voice the model does not read in: for a model whose voices are known,
// one of them; for any other, the model is asked once to say a word in
// it (tryVoice), so a mistyped name is refused when it is saved rather
// than at every sentence.
func (s *Service) checkVoice(ctx context.Context, model, voice string) error {
	models, err := s.Models(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(models, func(m SpeechModel) bool { return m.Name == model })
	if i < 0 {
		return errModel
	}
	if voice == "" {
		return fault.Invalid("voice_needed", "Choose a voice for that model")
	}
	if known := models[i].Voices; len(known) > 0 {
		if !slices.ContainsFunc(known, func(v Voice) bool { return v.ID == voice }) {
			return fault.Invalid("bad_voice", "The speech model "+model+" has no voice "+voice)
		}
		return nil
	}
	return s.tryVoice(ctx, model, voice)
}

// CheckVoice refuses a model LiteLLM does not offer for speech, or a
// voice it does not read in (checkVoice), for another part of Hearth
// keeping a voice of its own for the person.
func (s *Service) CheckVoice(ctx context.Context, model, voice string) error {
	if s.tts == nil {
		return errSpeechOff
	}
	return s.checkVoice(ctx, model, voice)
}

// tryVoice has a model say one word in a voice and throws the audio
// away; the model's refusal is the person's answer.
func (s *Service) tryVoice(ctx context.Context, model, voice string) error {
	a, err := s.speak(ctx, model, voice, "Hello.")
	if err != nil {
		if me, ok := errors.AsType[*modelError](err); ok {
			return fault.Invalid("voice_refused", "The speech model "+model+" refused the voice "+voice+": "+me.Reason)
		}
		return err
	}
	_, err = io.Copy(io.Discard, io.LimitReader(a.Body, 4<<20))
	a.Body.Close()
	return err
}

// AdminSettings is the admins' model and voice and the models offered.
func (s *Service) AdminSettings(ctx context.Context) (Admin, error) {
	a, err := s.admin(ctx)
	if err != nil {
		return Admin{}, err
	}
	models, err := s.Models(ctx)
	if err != nil {
		return Admin{}, err
	}
	return Admin{Model: a.Model, Voice: a.Voice, Models: models}, nil
}

// SetAdmin changes the admins' model and voice, checked as a person's
// (checkVoice) when either changed.
func (s *Service) SetAdmin(ctx context.Context, a Admin) (Admin, error) {
	a.Voice = strings.TrimSpace(a.Voice)
	was, err := s.admin(ctx)
	if err != nil {
		return Admin{}, err
	}
	if was.Model != a.Model || was.Voice != a.Voice {
		if err := s.checkVoice(ctx, a.Model, a.Voice); err != nil {
			return Admin{}, err
		}
	}
	if _, err := s.q.SetReaderSettings(ctx, store.SetReaderSettingsParams{Model: a.Model, Voice: a.Voice}); err != nil {
		return Admin{}, err
	}
	return s.AdminSettings(ctx)
}

// Audio is spoken text on its way to the browser.
type Audio struct {
	Body        io.ReadCloser
	ContentType string
}

// Speak reads text aloud in the person's model and voice. The text and the
// audio pass through; nothing is kept.
func (s *Service) Speak(ctx context.Context, userID int64, text string) (*Audio, error) {
	return s.SpeakIn(ctx, userID, "", "", text)
}

// SpeakIn reads text aloud in a model and voice another part of Hearth
// keeps for the person (the Copilot's voice for its answers; CheckVoice
// checked them when they were chosen); model "" is the person's own
// read-aloud model and voice, as Speak.
func (s *Service) SpeakIn(ctx context.Context, userID int64, model, voice, text string) (*Audio, error) {
	if s.tts == nil {
		return nil, errSpeechOff
	}
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > MaxSpeech {
		return nil, fault.Invalid("bad_text", "Read aloud takes up to 2000 characters at a time")
	}
	if model != "" {
		return s.spoken(ctx, model, voice, text)
	}
	set, err := s.settings(ctx, userID)
	if err != nil {
		return nil, err
	}
	model, voice = set.Model, set.Voice
	if model == Instance {
		a, err := s.admin(ctx)
		if err != nil {
			return nil, err
		}
		model, voice = a.Model, a.Voice
	}
	return s.spoken(ctx, model, voice, text)
}

// SampleText is what Play sample reads: a sentence with the sounds a
// voice is judged by.
const SampleText = "This is how I read your books and documents aloud: clearly, and at the pace you choose."

// Sample reads SampleText in a model's voice, for the settings' Play
// sample; the model must be one LiteLLM offers for speech. Any voice
// may be tried (a typed one included): the model's refusal is shown.
func (s *Service) Sample(ctx context.Context, model, voice string) (*Audio, error) {
	models, err := s.Models(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(models, func(m SpeechModel) bool { return m.Name == model }) {
		return nil, errModel
	}
	if voice = strings.TrimSpace(voice); voice == "" {
		return nil, fault.Invalid("voice_needed", "Choose a voice for that model")
	}
	return s.spoken(ctx, model, voice, SampleText)
}

// spoken is speak with the model's refusal turned into the person's
// error.
func (s *Service) spoken(ctx context.Context, model, voice, text string) (*Audio, error) {
	a, err := s.speak(ctx, model, voice, text)
	if me, ok := errors.AsType[*modelError](err); ok {
		s.log.Warn("reader: speech failed", "model", model, "status", me.Status, "reason", me.Reason)
		return nil, fault.New(502, "model_failed", "The speech model "+model+" failed: "+me.Reason)
	}
	return a, err
}

// speak asks LiteLLM for text in a model's voice, in one of the bounded
// slots, in the audio format the model's family makes (mp3 for a model
// of no known family, the API's usual answer).
func (s *Service) speak(ctx context.Context, model, voice, text string) (*Audio, error) {
	format := "mp3"
	f, err := s.tts.family(ctx, model)
	if err != nil {
		s.log.Warn("reader: speech models", "err", err)
		return nil, errModels
	}
	if f != nil {
		format = f.format
	}
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, SpeechTime)
	done := func() { cancel(); <-s.slots }
	body, ctype, err := s.tts.Speak(ctx, model, voice, format, text)
	if err != nil {
		done()
		return nil, err
	}
	return &Audio{Body: &release{ReadCloser: body, done: done}, ContentType: ctype}, nil
}

// release frees a speech slot when the audio has been passed on.
type release struct {
	io.ReadCloser
	done func()
	once bool
}

func (r *release) Close() error {
	if !r.once {
		r.once = true
		r.done()
	}
	return r.ReadCloser.Close()
}
