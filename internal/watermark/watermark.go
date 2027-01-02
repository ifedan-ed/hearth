// Package watermark draws the organisation's visible watermarks
// (docs/plans/organisations.md, O5): a line naming who is looking and
// when, across every page of a PDF (the PDF engine's doc_watermark, which
// draws any script through the engine's unicode_text) or tiled over a
// picture (the picture engine's watermark operation).
//
// Who is marked is the sharing policy's (orgpolicy.Sharing) and is
// decided by the routes that hand out a file's bytes to a person
// (internal/httpapi watermark.go); this package only draws and keeps what
// it drew. A marked copy is made whole in memory, so it is kept per
// viewer in a small cache bounded by bytes: the same viewer opening the
// same version within the same minute gets the same bytes back without
// another engine run, which is what a viewer that asks twice (a PDF
// viewer's first load and its retry, a picture shown and then saved)
// needs. Nothing here runs for a person no policy covers.
//
// End-to-end encrypted files are never marked: the server holds only
// sealed bytes it cannot read. The caller leaves them out.
package watermark

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/imageops"
	"hearth/internal/pdfengine"
)

// Kinds of file the engines can mark.
const (
	KindNone    = ""
	KindPDF     = "pdf"
	KindPicture = "picture"
)

// pictureTypes are the picture formats the picture engine reads and what
// a marked copy is written as: the same format where the engine writes
// it, else JPEG (or PNG for formats that carry transparency).
var pictureTypes = map[string]string{
	"image/jpeg": imageops.JPEG, "image/png": imageops.PNG, "image/webp": imageops.WebP, "image/avif": imageops.AVIF,
	"image/heic": imageops.JPEG, "image/heif": imageops.JPEG, "image/tiff": imageops.JPEG, "image/bmp": imageops.PNG,
	"image/gif": imageops.PNG,
}

// formatTypes are the formats' content types.
var formatTypes = map[string]string{imageops.JPEG: "image/jpeg", imageops.PNG: "image/png", imageops.WebP: "image/webp",
	imageops.AVIF: "image/avif"}

// KindOf says which engine marks a file of this content type ("" none:
// such files are handed out as they are).
func KindOf(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	switch {
	case mime == "application/pdf":
		return KindPDF
	case pictureTypes[mime] != "":
		return KindPicture
	}
	return KindNone
}

// Mark is what a watermark says: who (a person's name and address, or a
// link) and when.
type Mark struct {
	Who string
	At  time.Time
}

// PersonWho names a signed-in person on a mark: "Name (address)", or
// whichever of the two they have.
func PersonWho(u store.User) string {
	name := u.DisplayName
	if name == "" {
		name = u.Username
	}
	if u.Email != nil && *u.Email != "" {
		return name + " (" + *u.Email + ")"
	}
	return name
}

// LinkWho names a public link on a mark (a visitor has no name): the
// address of a link sent by mail, else "Public link <id>", so a copy that
// travels can be traced to the link.
func LinkWho(id int64, byMail bool, address string) string {
	if byMail && address != "" {
		return address
	}
	return "Public link " + strconv.FormatInt(id, 10)
}

// maxText is the longest line the picture engine draws.
const maxText = 200

// Text is the line drawn: "<who> · 2026-11-29 21:47 UTC", cut to what
// the engines take. The time is to the minute, in UTC, so it reads the
// same wherever the copy ends up.
func (m Mark) Text() string {
	at := m.At.UTC().Format("2006-01-02 15:04") + " UTC"
	who := strings.Join(strings.Fields(m.Who), " ")
	if room := maxText - utf8.RuneCountInString(at) - 3; utf8.RuneCountInString(who) > room {
		who = string([]rune(who)[:room])
	}
	if who == "" {
		return at
	}
	return who + " · " + at
}

// Limits of what is marked and kept.
const (
	// MaxSource is the largest file marked: a copy is made whole in
	// memory. A larger one is refused under a mark, never handed out
	// without it.
	MaxSource = 256 << 20
	// cacheBytes bounds the cache; maxEntry is the largest copy kept.
	cacheBytes = 128 << 20
	maxEntry   = 16 << 20
	// maxDrawn is how many copies are drawn at once; the others wait
	// before they read their file. It is the picture engine's own number
	// of places.
	maxDrawn = 4
)

// Refusals.
var (
	ErrTooLarge = fault.New(413, "watermark_too_large", "This file is too large to show with your organisation's watermark")
	ErrFailed   = fault.New(422, "watermark_failed", "This file cannot be shown with your organisation's watermark")
	ErrNoEngine = fault.New(503, "watermark_off", "Watermarks need the PDF and picture tools, which are not set up")
)

// Service draws marks and keeps the copies.
type Service struct {
	pdf    *pdfengine.Engine
	images *imageops.Engine
	cache  *cache
	flight singleflight.Group
	// turns holds the copies being drawn: each keeps its file whole in
	// memory from before it waits for an engine until it is done.
	turns chan struct{}
	// drawn counts engine runs (tests read it to see a cache hit).
	drawn sync.Mutex
	runs  int
}

// New makes the Service; either engine may be nil (its kind is then
// refused under a mark).
func New(pdf *pdfengine.Engine, images *imageops.Engine) *Service {
	return &Service{pdf: pdf, images: images, cache: newCache(cacheBytes), turns: make(chan struct{}, maxDrawn)}
}

// Copy is a marked copy of a file.
type Copy struct {
	Data []byte
	Type string
}

// Key names one marked copy: the file's id and version, a variant (the
// whole file, or a preview's size), the mark's text (who and the
// minute).
type Key struct {
	FileID  int64
	ETag    string
	Variant string
}

// Apply is the file (or a preview of it, by Key.Variant) marked with m,
// from the cache or drawn now from open's bytes. kind is KindOf the bytes
// open gives (a preview is a picture even of a PDF). Drawing the same
// copy twice at once runs the engine once.
func (s *Service) Apply(ctx context.Context, k Key, kind string, mime string, m Mark, open func() (io.ReadCloser, error)) (Copy, error) {
	text := m.Text()
	id := k.ETag + "\x00" + k.Variant + "\x00" + text + "\x00" + strconv.FormatInt(k.FileID, 10)
	if c, ok := s.cache.get(id); ok {
		return c, nil
	}
	v, err, _ := s.flight.Do(id, func() (any, error) {
		if c, ok := s.cache.get(id); ok {
			return c, nil
		}
		c, err := s.draw(context.WithoutCancel(ctx), kind, mime, text, open)
		if err != nil {
			return Copy{}, err
		}
		s.cache.put(id, c)
		return c, nil
	})
	if err != nil {
		return Copy{}, err
	}
	return v.(Copy), nil
}

// Draw marks one file without keeping the copy (a zip's entry: an
// archive is downloaded once).
func (s *Service) Draw(ctx context.Context, kind, mime string, m Mark, open func() (io.ReadCloser, error)) (Copy, error) {
	return s.draw(ctx, kind, mime, m.Text(), open)
}

// Runs is how many copies the engines have drawn (for tests).
func (s *Service) Runs() int {
	s.drawn.Lock()
	defer s.drawn.Unlock()
	return s.runs
}

// draw reads the source whole and marks it, when its turn comes.
func (s *Service) draw(ctx context.Context, kind, mime, text string, open func() (io.ReadCloser, error)) (Copy, error) {
	switch {
	case kind == KindPDF && s.pdf == nil, kind == KindPicture && s.images == nil:
		return Copy{}, ErrNoEngine
	case kind != KindPDF && kind != KindPicture:
		return Copy{}, ErrFailed
	}
	select {
	case s.turns <- struct{}{}:
		defer func() { <-s.turns }()
	case <-ctx.Done():
		return Copy{}, ctx.Err()
	}
	r, err := open()
	if err != nil {
		return Copy{}, err
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxSource+1))
	r.Close()
	if err != nil {
		return Copy{}, err
	}
	if len(data) > MaxSource {
		return Copy{}, ErrTooLarge
	}
	s.drawn.Lock()
	s.runs++
	s.drawn.Unlock()
	if kind == KindPDF {
		return s.drawPDF(ctx, data, text)
	}
	return s.drawPicture(ctx, data, mime, text)
}

// drawPDF writes the line diagonally across every page, over the
// content, and saves the file whole (not as an appended update, which
// would leave the unmarked file in front of it for anyone to cut out).
func (s *Service) drawPDF(ctx context.Context, data []byte, text string) (Copy, error) {
	j, err := s.pdf.NewJob()
	if err != nil {
		return Copy{}, err
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", data); err != nil {
		return Copy{}, err
	}
	// marked are the steps that mark document doc, open already.
	marked := func(doc int, steps ...pdfengine.Step) []pdfengine.Step {
		return append(steps,
			pdfengine.Step{Tool: "doc_watermark", Args: map[string]any{"doc": doc, "text": text, "opacity": 0.3, "rotation": 45.0, "color": "#808080",
				"behind": false, "replace": false}},
			pdfengine.Step{Tool: "doc_save", Args: map[string]any{"doc": doc, "path": "out.pdf", "full": true}})
	}
	open := pdfengine.Step{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}}
	_, err = j.Run(ctx, marked(1, open))
	var se *pdfengine.StepError
	if errors.As(err, &se) && strings.Contains(se.Message, "is signed") {
		// The engine never writes a signed file anew. The marked copy is no
		// signed file (no signature survives a mark): the signatures and
		// form values become part of the pages, as they look, and the pages
		// go into a new file (its own first page taken out), which is marked.
		_, err = j.Run(ctx, marked(2, open,
			pdfengine.Step{Tool: "doc_flatten", Args: map[string]any{"doc": 1}},
			pdfengine.Step{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "flat.pdf", "full": false}},
			pdfengine.Step{Tool: "doc_create", Args: map[string]any{"from": "blank"}},
			pdfengine.Step{Tool: "page_insert_file", Args: map[string]any{"doc": 2, "path": "flat.pdf", "at": 2}},
			pdfengine.Step{Tool: "page_delete", Args: map[string]any{"doc": 2, "pages": []int{1}}}))
	}
	if err != nil {
		if errors.As(err, &se) {
			// An encrypted or broken PDF: refused, never handed out
			// unmarked.
			return Copy{}, ErrFailed
		}
		return Copy{}, err
	}
	out, err := j.ReadFile("out.pdf")
	if err != nil {
		return Copy{}, err
	}
	return Copy{Data: out, Type: "application/pdf"}, nil
}

// drawPicture tiles the line over the picture in grey with the engine's
// faint shadow, so it reads on light and dark pictures alike.
func (s *Service) drawPicture(ctx context.Context, data []byte, mime, text string) (Copy, error) {
	format := pictureTypes[strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))]
	if format == "" {
		format = imageops.JPEG
	}
	rec := imageops.Recipe{
		Ops: []imageops.Op{{Op: imageops.OpWatermark, Watermark: &imageops.WatermarkSpec{Text: text, Anchor: "tile", Size: 0.45,
			Opacity: 0.5, Color: "#808080"}}},
		Output: imageops.Output{Format: format},
	}
	res, err := s.images.Render(ctx, bytes.NewReader(data), rec, nil, 0)
	if err != nil {
		var f *fault.Error
		if errors.As(err, &f) && f.Status < 500 {
			return Copy{}, ErrFailed
		}
		return Copy{}, err
	}
	defer res.Close()
	out, err := io.ReadAll(res)
	if err != nil {
		return Copy{}, err
	}
	return Copy{Data: out, Type: formatTypes[format]}, nil
}

// cache keeps marked copies, least recently used out first, bounded by
// their bytes. Per process: a copy is the same bytes whichever process
// draws it, so nothing has to be shared.
type cache struct {
	mu    sync.Mutex
	max   int
	size  int
	order *list.List
	items map[string]*list.Element
}

type entry struct {
	key string
	c   Copy
}

func newCache(max int) *cache {
	return &cache{max: max, order: list.New(), items: map[string]*list.Element{}}
}

func (c *cache) get(k string) (Copy, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*entry).c, true
	}
	return Copy{}, false
}

func (c *cache) put(k string, v Copy) {
	if len(v.Data) > maxEntry {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[k]; ok {
		return
	}
	c.items[k] = c.order.PushFront(&entry{key: k, c: v})
	c.size += len(v.Data)
	for c.size > c.max {
		last := c.order.Back()
		e := last.Value.(*entry)
		c.order.Remove(last)
		delete(c.items, e.key)
		c.size -= len(e.c.Data)
	}
}
