package reader

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"hearth/internal/audiometa"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Audiobooks in the Library (docs/decisions.md, "Audiobooks in the
// Library"). One rule says what an audiobook is:
//
//   - an .m4b file is one, by its name; it opens in the reader as an
//     EPUB does;
//   - a folder becomes one when a person adds it to their Library (Add to
//     Library on the folder, which opens it here): the audio files
//     directly inside it (audioTypes below; not those of folders inside
//     it) are its parts. They play in the order of their
//     track tags when every file has a track number and no two share one
//     (disc first, then track); otherwise in the natural order of their
//     names ("Part 2" before "Part 10").
//
// A book is keyed by its file's or folder's entry, so where one is in it
// (reader_progress, position {"t": seconds, "speed": n}), its bookmarks
// and its shelves are kept where a book's are. What the files say
// (tracks, lengths, chapters, tags, where the cover lies) is read once
// through internal/audiometa, which bounds every read, and kept in
// reader_audiobooks until the files change. Nothing is transcoded or
// copied: a part is streamed as the file it is, with ranges, and a
// format a browser cannot play is that browser's to say so.

// KindAudiobook is an audiobook's kind in the Library.
const KindAudiobook = "audiobook"

// MaxTracks is the most audio files one folder may hold as a book.
const MaxTracks = 1000

// audioTypes are the files an audiobook is made of, with the type each
// is streamed as.
var audioTypes = map[string]string{
	".m4b": "audio/mp4", ".m4a": "audio/mp4", ".mp3": "audio/mpeg",
	".ogg": "audio/ogg", ".opus": "audio/ogg", ".flac": "audio/flac",
}

// coverFiles are the names (before the extension) of a picture in a
// book's folder that is its cover, the first found winning.
var coverFiles = []string{"cover", "folder", "front"}

// The audiobooks' refusals.
var (
	errNoAudio    = fault.Invalid("no_audio", "This folder has no audio files (MP3, M4A, M4B, Ogg, Opus or FLAC) directly inside it")
	errBadAudio   = fault.Invalid("bad_audiobook", "This audiobook cannot be read: it is damaged or not an audio file")
	errProtected  = fault.Invalid("protected", "This audiobook is copy-protected by its store and cannot be played here")
	errManyTracks = fault.Invalid("too_many_tracks", "A folder of more than 1000 audio files cannot be one audiobook")
	errNoTrack    = fault.New(404, "not_found", "No such part of this audiobook")
	errNoCover    = fault.New(404, "not_found", "This audiobook has no cover")
)

// Audiobook is an audiobook as its player needs it. Times are seconds
// from the start of the book.
type Audiobook struct {
	Duration float64 `json:"duration" doc:"The whole book, in seconds"`
	Narrator string  `json:"narrator,omitempty"`
	// Cover: the book has a cover picture (GET /reader/{id}/cover).
	Cover bool `json:"cover"`
	// Version changes when the book's files do; it is the cover's cache
	// key.
	Version string `json:"version"`
	// Tracks are the files, in playing order: an .m4b has one.
	Tracks   []AudioTrack   `json:"tracks"`
	Chapters []AudioChapter `json:"chapters"`
}

// AudioTrack is one file of an audiobook (GET /reader/{id}/audio/{n},
// n its place in Tracks).
type AudioTrack struct {
	File     int64   `json:"file" doc:"The file's id"`
	Name     string  `json:"name"`
	Mime     string  `json:"mime" doc:"The type it is streamed as"`
	Size     int64   `json:"size"`
	Start    float64 `json:"start" doc:"Where it starts in the book, in seconds"`
	Duration float64 `json:"duration"`
}

// AudioChapter is a chapter: an .m4b's own, or one per file of a folder
// (a file's own chapters where it has several).
type AudioChapter struct {
	Title string  `json:"title"`
	Start float64 `json:"start" doc:"Seconds from the start of the book"`
	Track int     `json:"track" doc:"The track it starts in"`
}

// AudioSummary is an audiobook in the Library's list.
type AudioSummary struct {
	Duration float64 `json:"duration"`
	Narrator string  `json:"narrator,omitempty"`
	Cover    bool    `json:"cover"`
	Version  string  `json:"version"`
}

// audioMeta is what reader_audiobooks keeps of a book.
type audioMeta struct {
	Title  string `json:"title"`
	Author string `json:"author,omitempty"`
	Audiobook
	// CoverAt is where the cover's bytes are.
	CoverAt *coverPlace `json:"coverAt,omitempty"`
}

// coverPlace is a cover's place: Length bytes at Offset of a file; a
// Length of 0 is the whole file (a picture in the book's folder).
type coverPlace struct {
	File   int64  `json:"file"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
	Mime   string `json:"mime"`
}

// isAudiobookFile says whether a file is an audiobook by itself.
func isAudiobookFile(name string) bool { return strings.EqualFold(path.Ext(name), ".m4b") }

// audiobook is a book's metadata: kept from the last reading when its
// files are as they were, else read now and kept.
func (s *Service) audiobook(ctx context.Context, u files.User, n files.Node) (audioMeta, error) {
	parts, picture, version, err := s.audioParts(ctx, u, n)
	if err != nil {
		return audioMeta{}, err
	}
	row, err := s.q.GetReaderAudiobook(ctx, n.ID)
	switch {
	case err == nil && row.Etag == version:
		var m audioMeta
		if json.Unmarshal(row.Meta, &m) == nil {
			return m, nil
		}
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return audioMeta{}, err
	}
	// Reading a long folder asks its storage many times: it gets a
	// minute, however long the request may run.
	rctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	m, err := s.readAudiobook(rctx, u, n, parts, picture)
	if err != nil {
		return audioMeta{}, err
	}
	m.Version = version
	raw, err := json.Marshal(m)
	if err != nil {
		return audioMeta{}, err
	}
	err = s.q.PutReaderAudiobook(ctx, store.PutReaderAudiobookParams{FileID: n.ID, Etag: version, Duration: m.Duration, Narrator: m.Narrator, HasCover: m.Cover, Meta: raw})
	return m, err
}

// audioParts lists a book's audio files as the person sees them, the
// picture file that is its cover (a folder's, if it has one), and the
// version of that state.
func (s *Service) audioParts(ctx context.Context, u files.User, n files.Node) ([]files.Node, *files.Node, string, error) {
	if !n.IsDir {
		return []files.Node{n}, nil, "f-" + n.ETag, nil
	}
	_, children, err := s.files.List(ctx, u, n.Path)
	if err != nil {
		return nil, nil, "", err
	}
	var parts []files.Node
	var picture *files.Node
	rank := len(coverFiles)
	for _, c := range children {
		if c.IsDir || !c.Perm.Has(files.PermRead) {
			continue
		}
		ext := strings.ToLower(path.Ext(c.Name))
		if _, ok := audioTypes[ext]; ok {
			parts = append(parts, c)
			continue
		}
		if ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp" {
			base := strings.ToLower(strings.TrimSuffix(c.Name, path.Ext(c.Name)))
			if i := slices.Index(coverFiles, base); i >= 0 && i < rank && c.Size <= audiometa.MaxCover {
				rank, picture = i, &c
			}
		}
	}
	if len(parts) == 0 {
		return nil, nil, "", errNoAudio
	}
	if len(parts) > MaxTracks {
		return nil, nil, "", errManyTracks
	}
	// The version: every part's id and etag, and the cover's, in a fixed
	// order.
	slices.SortFunc(parts, func(a, b files.Node) int { return cmp.Compare(a.ID, b.ID) })
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s\n", p.ID, p.ETag)
	}
	if picture != nil {
		fmt.Fprintf(h, "cover %d:%s\n", picture.ID, picture.ETag)
	}
	return parts, picture, "d-" + hex.EncodeToString(h.Sum(nil))[:32], nil
}

// readPart is one file as read.
type readPart struct {
	node files.Node
	info audiometa.Info
	err  error
	// failed is the storage's error, when it was not the file's fault.
	failed error
}

// readAudiobook reads a book's files and puts the book together.
func (s *Service) readAudiobook(ctx context.Context, u files.User, n files.Node, nodes []files.Node, picture *files.Node) (audioMeta, error) {
	parts := make([]readPart, len(nodes))
	// A few files at a time: each is a handful of small reads.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, node := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			parts[i].node = node
			at := &fileAt{ctx: ctx, files: s.files, u: u, path: node.Path, size: node.Size}
			parts[i].info, parts[i].err = audiometa.Read(at, node.Size)
			parts[i].failed = at.failed
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return audioMeta{}, err
	}
	// A storage that did not answer says nothing of the file: the book is
	// read again next time, not kept without that part.
	for _, p := range parts {
		if p.failed != nil {
			return audioMeta{}, p.failed
		}
	}
	if !n.IsDir {
		switch p := parts[0]; {
		case p.err != nil:
			return audioMeta{}, errBadAudio
		case p.info.Protected:
			return audioMeta{}, errProtected
		}
	}
	// A folder's files that are not audio after all, or are protected,
	// are left out.
	parts = slices.DeleteFunc(parts, func(p readPart) bool { return p.err != nil || p.info.Protected || p.info.Duration <= 0 })
	if len(parts) == 0 {
		if n.IsDir {
			return audioMeta{}, errNoAudio
		}
		return audioMeta{}, errBadAudio
	}
	orderParts(parts)

	first := parts[0].info
	m := audioMeta{Author: cmp.Or(first.AlbumArtist, first.Artist), Audiobook: Audiobook{Narrator: cmp.Or(first.Narrator, first.Composer)}}
	if n.IsDir {
		m.Title = cmp.Or(first.Album, n.Name)
	} else {
		m.Title = cmp.Or(first.Title, first.Album, strings.TrimSuffix(n.Name, path.Ext(n.Name)))
		m.Author = cmp.Or(first.Artist, first.AlbumArtist)
	}
	if m.Narrator == m.Author {
		// A composer tag that only repeats the author names no narrator.
		m.Narrator = first.Narrator
	}
	var at float64
	for i, p := range parts {
		d := p.info.Duration.Seconds()
		m.Tracks = append(m.Tracks, AudioTrack{File: p.node.ID, Name: p.node.Name, Mime: audioTypes[strings.ToLower(path.Ext(p.node.Name))], Size: p.node.Size, Start: round3(at), Duration: round3(d)})
		// The file's own chapters where it has several; else, in a
		// folder, the file is one chapter.
		switch {
		case len(p.info.Chapters) > 1 || (!n.IsDir && len(p.info.Chapters) == 1):
			for _, c := range p.info.Chapters {
				m.Chapters = append(m.Chapters, AudioChapter{Title: c.Title, Start: round3(at + c.Start.Seconds()), Track: i})
			}
		case n.IsDir:
			m.Chapters = append(m.Chapters, AudioChapter{Title: cmp.Or(p.info.Title, strings.TrimSuffix(p.node.Name, path.Ext(p.node.Name))), Start: round3(at), Track: i})
		}
		at += d
	}
	m.Duration = round3(at)
	if len(m.Chapters) == 0 {
		m.Chapters = []AudioChapter{{Title: m.Title, Start: 0}}
	}
	if len(m.Chapters) > audiometa.MaxChapters {
		m.Chapters = m.Chapters[:audiometa.MaxChapters]
	}
	// The first chapter starts where the book does, and each has a name.
	m.Chapters[0].Start = 0
	for i := range m.Chapters {
		if m.Chapters[i].Title == "" {
			m.Chapters[i].Title = "Chapter " + strconv.Itoa(i+1)
		}
	}
	// The cover: the folder's picture, else the first one inside a file.
	if picture != nil {
		mime, err := s.pictureType(ctx, u, *picture)
		if err != nil {
			return audioMeta{}, err
		}
		if mime != "" {
			m.CoverAt = &coverPlace{File: picture.ID, Mime: mime}
		}
	}
	for _, p := range parts {
		if m.CoverAt != nil {
			break
		}
		if c := p.info.Cover; c != nil {
			m.CoverAt = &coverPlace{File: p.node.ID, Offset: c.Offset, Length: c.Length, Mime: c.Mime}
		}
	}
	m.Cover = m.CoverAt != nil
	return m, nil
}

// pictureType names a picture file by its first bytes ("" when it is
// not a JPEG, PNG or WebP, whatever its name says).
func (s *Service) pictureType(ctx context.Context, u files.User, n files.Node) (string, error) {
	if n.Size < 12 {
		return "", nil
	}
	r, _, err := s.files.Read(ctx, u, n.Path, 0, 12)
	if err != nil {
		return "", err
	}
	defer r.Close()
	head, err := io.ReadAll(io.LimitReader(r, 12))
	return audiometa.PictureMime(head), err
}

// orderParts puts a folder's files in playing order: by their track tags
// when every file has a track number and no two files share a disc and
// track; otherwise by name, in natural order.
func orderParts(parts []readPart) {
	type key struct{ disc, track int }
	seen := map[key]bool{}
	tagged := true
	for _, p := range parts {
		k := key{p.info.Disc, p.info.Track}
		if p.info.Track <= 0 || seen[k] {
			tagged = false
			break
		}
		seen[k] = true
	}
	slices.SortStableFunc(parts, func(a, b readPart) int {
		if tagged {
			return cmp.Or(cmp.Compare(a.info.Disc, b.info.Disc), cmp.Compare(a.info.Track, b.info.Track))
		}
		return cmp.Or(naturalCompare(a.node.Name, b.node.Name), cmp.Compare(a.node.Name, b.node.Name))
	})
}

// naturalCompare orders names as people read them: runs of digits by
// their value ("2" before "10"), everything else without regard to case.
func naturalCompare(a, b string) int {
	ar, br := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	i, j := 0, 0
	for i < len(ar) && j < len(br) {
		if unicode.IsDigit(ar[i]) && unicode.IsDigit(br[j]) {
			si, sj := i, j
			for i < len(ar) && unicode.IsDigit(ar[i]) {
				i++
			}
			for j < len(br) && unicode.IsDigit(br[j]) {
				j++
			}
			// Without the zeros in front, the longer number is the
			// larger; of two as long, the one that sorts later.
			x, y := strings.TrimLeft(string(ar[si:i]), "0"), strings.TrimLeft(string(br[sj:j]), "0")
			if c := cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y)); c != 0 {
				return c
			}
			continue
		}
		if c := cmp.Compare(ar[i], br[j]); c != 0 {
			return c
		}
		i++
		j++
	}
	return cmp.Compare(len(ar)-i, len(br)-j)
}

func round3(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }

// fileAt reads a person's file by offset for the tag reader, a window at
// a time: the reader asks for many small pieces near each other (a box's
// header, then the next), and each window is one read of the storage.
type fileAt struct {
	ctx   context.Context
	files *files.Service
	u     files.User
	path  string
	size  int64
	// The last windows read, by where they start, and the order they
	// came in.
	windows map[int64][]byte
	order   []int64
	// failed is the last read that failed: the tag reader calls any error
	// a file that is not audio.
	failed error
}

// The windows' size and how many are kept.
const (
	audioWindow  = 32 << 10
	audioWindows = 8
)

func (f *fileAt) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) {
		at := off + int64(n)
		base := at / audioWindow * audioWindow
		w, err := f.window(base)
		if err != nil {
			f.failed = err
			return n, err
		}
		if at-base >= int64(len(w)) {
			return n, io.EOF
		}
		n += copy(p[n:], w[at-base:])
	}
	return n, nil
}

func (f *fileAt) window(base int64) ([]byte, error) {
	if w, ok := f.windows[base]; ok {
		return w, nil
	}
	if base >= f.size {
		return nil, nil
	}
	if err := f.ctx.Err(); err != nil {
		return nil, err
	}
	r, _, err := f.files.Read(f.ctx, f.u, f.path, base, min(audioWindow, f.size-base))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	w, err := io.ReadAll(io.LimitReader(r, audioWindow))
	if err != nil {
		return nil, err
	}
	if f.windows == nil {
		f.windows = map[int64][]byte{}
	}
	if len(f.order) >= audioWindows {
		delete(f.windows, f.order[0])
		f.order = f.order[1:]
	}
	f.windows[base] = w
	f.order = append(f.order, base)
	return w, nil
}

// stored is a book's kept metadata, for the routes that hand out its
// parts: the book must be in the reader for the person (file), and have
// been opened once.
func (s *Service) stored(ctx context.Context, u files.User, id int64) (files.Node, audioMeta, error) {
	book, kind, err := s.file(ctx, u, id)
	if err != nil {
		return files.Node{}, audioMeta{}, err
	}
	if kind != KindAudiobook {
		return files.Node{}, audioMeta{}, ErrNotReadable
	}
	row, err := s.q.GetReaderAudiobook(ctx, book.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return files.Node{}, audioMeta{}, errNoTrack
	}
	if err != nil {
		return files.Node{}, audioMeta{}, err
	}
	var m audioMeta
	if err := json.Unmarshal(row.Meta, &m); err != nil {
		return files.Node{}, audioMeta{}, errNoTrack
	}
	return book, m, nil
}

// part is a file of a book as the person sees it now: readable, and
// still the book itself or directly inside its folder.
func (s *Service) part(ctx context.Context, u files.User, book files.Node, fileID int64) (files.Node, error) {
	if !book.IsDir {
		if fileID != book.ID {
			return files.Node{}, files.ErrNotFound
		}
		return book, nil
	}
	n, err := s.node(ctx, u, fileID)
	if err != nil {
		return files.Node{}, err
	}
	if n.IsDir || path.Dir(path.Clean(n.Path)) != path.Clean(book.Path) {
		return files.Node{}, files.ErrNotFound
	}
	return n, nil
}

// Track is track n of an audiobook the person can read: the file to
// stream, and the type to stream it as. With a file it is that file's
// track wherever it is now: the folder may have been opened with other
// files in it since the player read the list n counts in.
func (s *Service) Track(ctx context.Context, u files.User, id int64, n int, file int64) (files.Node, string, error) {
	book, m, err := s.stored(ctx, u, id)
	if err != nil {
		return files.Node{}, "", err
	}
	if file != 0 {
		n = slices.IndexFunc(m.Tracks, func(t AudioTrack) bool { return t.File == file })
	}
	if n < 0 || n >= len(m.Tracks) {
		return files.Node{}, "", errNoTrack
	}
	node, err := s.part(ctx, u, book, m.Tracks[n].File)
	if errors.Is(err, files.ErrNotFound) {
		return files.Node{}, "", errNoTrack
	}
	return node, m.Tracks[n].Mime, err
}

// CoverPicture is an audiobook's cover on its way out.
type CoverPicture struct {
	Body    io.ReadCloser
	Mime    string
	Length  int64
	Version string
}

// Cover is an audiobook's cover: a picture inside one of its files, or
// the picture file in its folder.
func (s *Service) Cover(ctx context.Context, u files.User, id int64) (*CoverPicture, error) {
	book, m, err := s.stored(ctx, u, id)
	if err != nil {
		return nil, err
	}
	c := m.CoverAt
	if c == nil {
		return nil, errNoCover
	}
	node, err := s.part(ctx, u, book, c.File)
	if err != nil {
		return nil, errNoCover
	}
	off, n := c.Offset, c.Length
	if n == 0 {
		off, n = 0, node.Size
	}
	if off < 0 || n <= 0 || n > audiometa.MaxCover || off+n > node.Size {
		// The file changed under the kept place: the next opening reads
		// it again.
		return nil, errNoCover
	}
	r, _, err := s.files.Read(ctx, u, node.Path, off, n)
	if err != nil {
		return nil, err
	}
	return &CoverPicture{Body: r, Mime: c.Mime, Length: n, Version: m.Version}, nil
}

// Place is where a person is in a file they can read, as last saved from
// any device: a player asks before it plays on from a pause.
func (s *Service) Place(ctx context.Context, u files.User, id int64) (Progress, error) {
	n, _, err := s.file(ctx, u, id)
	if err != nil {
		return Progress{}, err
	}
	row, err := s.q.GetReaderProgress(ctx, store.GetReaderProgressParams{UserID: u.ID, FileID: n.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Progress{Position: json.RawMessage("{}")}, nil
	}
	if err != nil {
		return Progress{}, err
	}
	return progressOf(row), nil
}

// validAudioPosition checks an audiobook's place: {"t": seconds from the
// start, "speed": the playing speed kept with it, 0.5 to 3}.
func validAudioPosition(raw json.RawMessage) error {
	var p struct {
		T     *float64 `json:"t"`
		Speed *float64 `json:"speed"`
	}
	if len(raw) > 512 || json.Unmarshal(raw, &p) != nil || p.T == nil || *p.T < 0 || *p.T > 1e7 {
		return errBadAnchor
	}
	if p.Speed != nil && (*p.Speed < 0.5 || *p.Speed > 3) {
		return errBadAnchor
	}
	return nil
}

// audioSummaries are the Library's audiobooks' lengths, narrators and
// covers, in one statement.
func (s *Service) audioSummaries(ctx context.Context, ids []int64) (map[int64]*AudioSummary, error) {
	out := map[int64]*AudioSummary{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ReaderAudiobookSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.FileID] = &AudioSummary{Duration: r.Duration, Narrator: r.Narrator, Cover: r.HasCover, Version: r.Etag}
	}
	return out, nil
}
