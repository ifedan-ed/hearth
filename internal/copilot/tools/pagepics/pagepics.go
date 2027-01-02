// Package pagepics shows the model the pictures embedded in the PDF pages
// read_pages returns, beside their text, with no tool of their own and no
// extra model call: the result names each picture under its page, with
// the caption right next to it, and the pictures themselves follow the
// step's results as picture parts (the Copilot's historian, from the
// references in tool.Result.PagePictures). Only to a model that sees
// pictures; a model that does not gets the text as before, and nothing
// is drawn.
//
// The pictures come from internal/pagefigures (drawn by PDFium, kept per
// version of the file and page): the pages not kept yet are drawn in the
// same pass over each page that reads its text (Begin, then Made), so a
// page read again costs a few small reads.
package pagepics

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
	"hearth/internal/pagefigures"
	"hearth/internal/preview"
)

// Sees says whether a model sees pictures (llm.Client.Vision).
type Sees interface {
	Vision(ctx context.Context, model string) (bool, error)
}

// Deps is what the pictures need; either service nil leaves them off.
type Deps struct {
	Figures *pagefigures.Service
	Sees    Sees
	Log     *slog.Logger
}

// On says whether pages' pictures can be shown at all.
func (d Deps) On() bool { return d.Figures != nil && d.Sees != nil }

// Prepared are the pictures of a set of pages; nil when none are to be
// shown (off, or a model that does not see pictures).
type Prepared struct {
	d    Deps
	file filesvc.Node
	figs map[int][]preview.PageFigure
	// missing are the pages nothing is kept for yet: the reader's pass
	// over the pages draws them (Made).
	missing []int
}

// Begin starts the pictures of pages of a PDF found as the person (n):
// whether the model sees pictures, and what is kept of the pages'
// pictures. nil when none are to be shown.
func Begin(ctx context.Context, c *tool.Call, d Deps, n filesvc.Node, pages []int) *Prepared {
	if !d.On() || len(pages) == 0 {
		return nil
	}
	if sees, err := d.Sees.Vision(ctx, c.Model); err != nil || !sees {
		return nil
	}
	figs, missing := d.Figures.Kept(ctx, n, pages)
	return &Prepared{d: d, file: n, figs: figs, missing: missing}
}

// Missing says of a page whether its pictures are still to be drawn; nil
// when none are.
func (p *Prepared) Missing() func(page int) bool {
	if p == nil || len(p.missing) == 0 {
		return nil
	}
	return func(page int) bool { return slices.Contains(p.missing, page) }
}

// Made takes the pictures the reader's pass drew for the missing pages
// (made: those with any; count: the PDF's pages) and keeps them.
func (p *Prepared) Made(ctx context.Context, made map[int][]preview.PageFigure, count int) {
	if p == nil || len(p.missing) == 0 {
		return
	}
	done := slices.DeleteFunc(p.missing, func(pg int) bool { return pg > count })
	p.d.Figures.Keep(ctx, p.file, done, made)
	for _, pg := range done {
		if f := made[pg]; len(f) > 0 {
			p.figs[pg] = f
		}
	}
	p.missing = nil
}

// Show names the pictures of a page the result shows (lines to go under
// its text) and gives their references for the result.
func (p *Prepared) Show(page int) (string, []tool.PagePicture) {
	if p == nil {
		return "", nil
	}
	var lines []string
	var refs []tool.PagePicture
	for i, f := range p.figs[page] {
		lines = append(lines, "("+Label(page, i+1, f, "")+": shown after these results)")
		refs = append(refs, tool.PagePicture{File: p.file.ID, Page: page, N: i + 1})
	}
	return strings.Join(lines, "\n"), refs
}

// Label names a picture: its number on the page, the page (of file, when
// given), and its caption.
func Label(page, i int, f preview.PageFigure, file string) string {
	s := fmt.Sprintf("Picture %d on page %d", i, page)
	if file != "" {
		s += " of " + file
	}
	if f.Caption != "" {
		s += ", captioned " + f.Caption
	}
	return s
}
