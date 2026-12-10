// Package pagefigures keeps the pictures of a PDF's pages for the
// Copilot: the embedded pictures internal/preview draws from a page
// (PDFPageFigures), made once per version of the file and page and kept
// beside the file's previews, so reading the same pages again, or
// sending their pictures to the model again on the turn's next call, is
// a read of a few small files and never PDFium's work again.
//
// What is kept: one file per page, previews/<file id>/<etag>-figures<v>-p<page>.json
// in the primary store, holding the page's figures (JPEG data, caption,
// size), an empty list for a page with none. The etag in the name ties it
// to the file's version: Files' preview making clears the names of older
// versions from the folder (files/preview.go), this package does when it
// writes, and the folder goes with the file. figuresVersion in the name
// retires what an earlier way of drawing pictures kept.
//
// Everything is reached as the person: Figure finds the file with their
// rights first, and folders encrypted end to end are never read. Pages
// is handed a node the caller already found as the person.
package pagefigures

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	filesvc "hearth/internal/files"
	"hearth/internal/preview"
)

// PDF finds and draws the figures of a PDF's pages (preview.Generator).
type PDF interface {
	PDFPageFigures(ctx context.Context, src preview.Source, pages []int) (map[int][]preview.PageFigure, int, error)
}

// figuresVersion is in every kept file's name: changing how figures are
// found or drawn changes it, so nothing kept the old way is read.
const figuresVersion = "1"

// Reading a PDF for PDFium: as the book tools do (books.Source), in
// blocks, the latest kept.
const (
	blockSize  = 256 << 10
	keptBlocks = 64
)

// Service prepares and keeps pages' figures.
type Service struct {
	files *filesvc.Service
	pdf   PDF
	log   *slog.Logger
}

// New is the service; pdf nil (no PDFium) gives no figures.
func New(files *filesvc.Service, pdf PDF, log *slog.Logger) *Service {
	return &Service{files: files, pdf: pdf, log: log}
}

// ErrEncrypted: the file is in a folder encrypted end to end.
var ErrEncrypted = errors.New("pagefigures: end-to-end encrypted")

// Pages are the pictures of the given pages of a PDF (a page with none
// has no entry), from what is kept or made now and kept. n is the file
// as the caller found it for the person (its id and etag).
func (s *Service) Pages(ctx context.Context, n filesvc.Node, pages []int) (map[int][]preview.PageFigure, error) {
	out, missing := s.Kept(ctx, n, pages)
	if len(missing) == 0 {
		return out, nil
	}
	src, _, err := s.files.OpenEntry(ctx, n.ID)
	if err != nil {
		return out, err
	}
	made, count, err := s.pdf.PDFPageFigures(ctx, preview.Blocks(src, blockSize, keptBlocks), missing)
	if err != nil {
		return out, err
	}
	s.Keep(ctx, n, slices.DeleteFunc(missing, func(p int) bool { return p > count }), made)
	maps.Copy(out, made)
	return out, nil
}

// Kept are the kept figures of the given pages (a page kept with none
// has no entry), and the pages nothing is kept for, in order.
func (s *Service) Kept(ctx context.Context, n filesvc.Node, pages []int) (map[int][]preview.PageFigure, []int) {
	out := map[int][]preview.PageFigure{}
	var missing []int
	if s == nil || s.pdf == nil || n.IsDir || n.Size == 0 {
		return out, nil
	}
	dir := dirOf(n.ID)
	seen := map[int]bool{}
	for _, p := range pages {
		if p < 1 || seen[p] {
			continue
		}
		seen[p] = true
		figs, ok := s.kept(ctx, dir+"/"+name(n.ETag, p))
		if !ok {
			missing = append(missing, p)
			continue
		}
		if len(figs) > 0 {
			out[p] = figs
		}
	}
	return out, missing
}

// Keep keeps the figures prepared for pages of a file's version (made:
// those with any; the other pages are kept as having none), for the
// next read; older versions' are removed. A failure to keep is logged:
// the figures are made again next time.
func (s *Service) Keep(ctx context.Context, n filesvc.Node, pages []int, made map[int][]preview.PageFigure) {
	if len(pages) == 0 {
		return
	}
	prim := s.files.Primary()
	dir := dirOf(n.ID)
	s.forget(ctx, dir, n.ETag)
	if err := prim.MakeDir(ctx, dir); err != nil {
		s.log.WarnContext(ctx, "pagefigures: not kept", "file", n.ID, "err", err)
		return
	}
	for _, p := range pages {
		data, _ := json.Marshal(nonNil(made[p]))
		if _, err := prim.Write(ctx, dir+"/"+name(n.ETag, p), bytes.NewReader(data), int64(len(data))); err != nil {
			s.log.WarnContext(ctx, "pagefigures: not kept", "file", n.ID, "page", p, "err", err)
		}
	}
}

// dirOf is where a file's figures are kept: beside its previews.
func dirOf(id int64) string { return "previews/" + strconv.FormatInt(id, 10) }

// Figure is figure i (from 1) of a page of a file, found as the person
// u: for the model again later in the turn, or for the chat that shows
// it. The node comes back for its name.
func (s *Service) Figure(ctx context.Context, u filesvc.User, file int64, page, i int) (preview.PageFigure, filesvc.Node, error) {
	nodes, err := s.files.ByIDs(ctx, u, []int64{file})
	if err != nil {
		return preview.PageFigure{}, filesvc.Node{}, err
	}
	if len(nodes) == 0 {
		return preview.PageFigure{}, filesvc.Node{}, filesvc.ErrNotFound
	}
	n := nodes[0]
	cr, err := s.files.CryptOf(ctx, u, n.Path)
	if err != nil {
		return preview.PageFigure{}, n, err
	}
	if cr != nil && cr.Mode == filesvc.CryptE2EE {
		return preview.PageFigure{}, n, ErrEncrypted
	}
	figs, err := s.Pages(ctx, n, []int{page})
	if err != nil {
		return preview.PageFigure{}, n, err
	}
	if i < 1 || i > len(figs[page]) {
		return preview.PageFigure{}, n, filesvc.ErrNotFound
	}
	return figs[page][i-1], n, nil
}

// name is the kept file of a page of a file's version: the etag first
// (with "/" made safe, as Files' previews), so Files' clearing of older
// versions' previews takes these too.
func name(etag string, page int) string {
	return strings.ReplaceAll(etag, "/", "_") + "-figures" + figuresVersion + "-p" + strconv.Itoa(page) + ".json"
}

// kept reads a page's kept figures; ok is false when none are kept (or
// what is kept cannot be read: it is made again).
func (s *Service) kept(ctx context.Context, p string) ([]preview.PageFigure, bool) {
	r, err := s.files.Primary().Read(ctx, p, 0, -1)
	if err != nil {
		return nil, false
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, false
	}
	var figs []preview.PageFigure
	if err := json.Unmarshal(data, &figs); err != nil {
		return nil, false
	}
	return figs, true
}

// forget removes the figures kept for other versions of the file (or by
// an earlier figuresVersion): only the current version's are read.
func (s *Service) forget(ctx context.Context, dir, etag string) {
	prim := s.files.Primary()
	old, err := prim.List(ctx, dir)
	if err != nil {
		return
	}
	keep := strings.ReplaceAll(etag, "/", "_") + "-figures" + figuresVersion + "-"
	for _, o := range old {
		if strings.Contains(o.Name, "-figures") && !strings.HasPrefix(o.Name, keep) {
			_ = prim.Remove(ctx, o.Path)
		}
	}
}

// nonNil keeps an empty page as "[]", so it reads back as kept.
func nonNil(f []preview.PageFigure) []preview.PageFigure {
	if f == nil {
		return []preview.PageFigure{}
	}
	return f
}
