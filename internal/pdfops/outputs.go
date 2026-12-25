package pdfops

// What comes out of a PDF as other files (its pages as pictures, its
// attachments) and what is read about it without changing it (its
// properties and outline, which pages are blank).

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/imageops"
)

// PDFImages is how to turn pages into pictures: Format png, jpeg or webp,
// at DPI (72 to 300; 150 when none), the Pages given or all of them.
type PDFImages struct {
	Format string `json:"format" enum:"png,jpeg,webp"`
	DPI    int    `json:"dpi,omitempty" minimum:"0" maximum:"300"`
	Pages  []int  `json:"pages,omitempty" maxItems:"10000"`
}

// maxImagePages bounds one conversion: each page is a picture written.
const maxImagePages = 2000

// ToImages writes pages as pictures next to the PDF: one page as the
// picture itself ("name (page 3).png"), more as one zip of them ("name
// (pages).zip", the pictures stored as they are, since they are
// compressed already). WebP is drawn as PNG by the PDF engine and stored
// again by the picture engine, the one place pictures are encoded.
func (s *Service) ToImages(ctx context.Context, u files.User, id int64, in PDFImages) (files.Node, error) {
	dpi := in.DPI
	if dpi == 0 {
		dpi = 150
	}
	if dpi < 72 {
		return files.Node{}, fault.Invalid("bad_dpi", "Draw pages at 72 to 300 dpi")
	}
	if in.Format == "webp" && !s.images.Enabled() {
		return files.Node{}, fault.New(503, "images_off", "WebP needs the picture engine, which is not set up on this server")
	}
	engineFormat := map[string]string{"png": "png", "jpeg": "jpeg", "webp": "png"}[in.Format]
	if engineFormat == "" {
		return files.Node{}, fault.Invalid("bad_format", "Pictures are PNG, JPEG or WebP")
	}
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return files.Node{}, err
	}
	j, err := s.job()
	if err != nil {
		return files.Node{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return files.Node{}, err
	}
	a := map[string]any{"doc": 1, "folder": ".", "format": engineFormat, "dpi": dpi, "quality": 90}
	if len(in.Pages) > 0 {
		a["pages"] = in.Pages
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), step("doc_export_images", a))
	if err != nil {
		return files.Node{}, passwordFault(err)
	}
	var out struct {
		Files []string `json:"files"`
	}
	if err := rep.First(1, &out); err != nil {
		return files.Node{}, err
	}
	if len(out.Files) == 0 || len(out.Files) > maxImagePages {
		return files.Node{}, fault.Invalid("too_many_pages", fmt.Sprintf("Turn 1 to %d pages into pictures at a time", maxImagePages))
	}
	pages := in.Pages
	if len(pages) == 0 {
		pages = pageRange(1, len(out.Files))
	}
	ext := map[string]string{"png": ".png", "jpeg": ".jpg", "webp": ".webp"}[in.Format]
	dir := path.Dir(n.Path)
	picture := func(k int, w io.Writer) error {
		f, err := j.Open(path.Base(out.Files[k]))
		if err != nil {
			return err
		}
		defer f.Close()
		if in.Format != "webp" {
			_, err = io.Copy(w, f)
			return err
		}
		res, err := s.images.Render(ctx, f, imageops.Recipe{Output: imageops.Output{Format: imageops.WebP, Quality: 90}}, nil, 0)
		if err != nil {
			return err
		}
		defer res.Close()
		_, err = io.Copy(w, res.File)
		return err
	}
	if len(out.Files) == 1 {
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(picture(0, pw)) }()
		node, err := s.saveNew(ctx, u, pr, dir, fmt.Sprintf("%s (page %d)%s", base(n.Name), pages[0], ext))
		pr.CloseWithError(err)
		return node, err
	}
	// The zip is written into the job folder first: files.Write wants the
	// whole before it records anything, and a half-made zip must never
	// become a file.
	pr, pw := io.Pipe()
	go func() {
		zw := zip.NewWriter(pw)
		width := len(strconv.Itoa(pages[len(pages)-1]))
		for k := range out.Files {
			if err := ctx.Err(); err != nil {
				pw.CloseWithError(err)
				return
			}
			w, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%s page %0*d%s", base(n.Name), width, pages[k], ext), Method: zip.Store})
			if err == nil {
				err = picture(k, w)
			}
			if err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		pw.CloseWithError(zw.Close())
	}()
	err = j.Put("pages.zip", pr, -1)
	pr.CloseWithError(err)
	if err != nil {
		return files.Node{}, err
	}
	return s.writeNew(ctx, u, j, "pages.zip", dir, base(n.Name)+" (pages).zip")
}

// PDFBlank is which pages are blank, with how much of each page is ink.
type PDFBlank struct {
	Blank []int `json:"blank"`
	// Ink is the share of each page's area that is ink, page by page.
	Ink []float64 `json:"ink"`
}

// blankInk is the most ink a page without text may hold and be blank:
// a scan's specks and smudges stay under it, a line of handwriting does
// not. A page with any text is never blank (a short line of type is less
// ink than a scan's specks), and when the text cannot be read (a file
// that forbids copying) only a page with no ink at all is.
const (
	blankInk   = 0.0015
	noInkAtAll = 0.00002
)

// Blank finds the blank pages: those with no text and almost no ink when
// drawn small (blank scanned pages included). Nothing is changed: the
// workspace picks them for the person to look at and delete.
func (s *Service) Blank(ctx context.Context, u files.User, id int64) (PDFBlank, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFBlank{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFBlank{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFBlank{}, err
	}
	count, err := pageCount(ctx, j)
	if err != nil {
		return PDFBlank{}, passwordFault(err)
	}
	// The word count goes last: a file whose permissions refuse it still
	// has its ink measured.
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}),
		step("hearth_blank_pages", map[string]any{"doc": 1, "pages": pageRange(1, count)}), step("text_word_count", map[string]any{"doc": 1}))
	if err != nil && (rep == nil || len(rep.Steps) < 3 || rep.Steps[1].Status != "ok") {
		return PDFBlank{}, err
	}
	var r struct {
		Pages []struct {
			Page  int      `json:"page"`
			Ink   *float64 `json:"ink"`
			Error string   `json:"error"`
		} `json:"pages"`
	}
	if err := rep.First(1, &r); err != nil {
		return PDFBlank{}, err
	}
	var words struct {
		Pages []struct {
			Page   int `json:"page"`
			Counts struct {
				Characters int `json:"characters_without_spaces"`
			} `json:"counts"`
		} `json:"pages"`
	}
	counted := rep.Steps[2].Status == "ok" && rep.First(2, &words) == nil
	text := map[int]bool{}
	for _, p := range words.Pages {
		text[p.Page] = p.Counts.Characters > 0
	}
	out := PDFBlank{Blank: []int{}, Ink: make([]float64, count)}
	for _, p := range r.Pages {
		if p.Ink == nil || p.Page < 1 || p.Page > count {
			continue // a page that could not be drawn is never called blank
		}
		out.Ink[p.Page-1] = *p.Ink
		if (counted && !text[p.Page] && *p.Ink <= blankInk) || *p.Ink <= noInkAtAll {
			out.Blank = append(out.Blank, p.Page)
		}
	}
	return out, nil
}

// PDFProperties is what the Document panel shows: the information
// fields, the bookmarks, the attachments, the security, and how much of
// each kind of hidden information the file carries.
type PDFProperties struct {
	Title    string        `json:"title"`
	Author   string        `json:"author"`
	Subject  string        `json:"subject"`
	Keywords string        `json:"keywords"`
	Creator  string        `json:"creator"`
	Producer string        `json:"producer"`
	Version  string        `json:"version"`
	Custom   []PDFProperty `json:"custom"`
	// Bookmarks is the outline as the engine lists it (path, title,
	// page, children), at most the first 1000.
	Bookmarks json.RawMessage `json:"bookmarks"`
	// MoreBookmarks: the outline goes on past what is listed.
	MoreBookmarks bool            `json:"moreBookmarks"`
	Attachments   []PDFAttachment `json:"attachments"`
	Protected     bool            `json:"protected"`
	// Hidden counts what Sanitize would take out, by category.
	Hidden []PDFHidden `json:"hidden"`
}

// PDFProperty is one custom property of the document.
type PDFProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// PDFAttachment is one file attached to the PDF (Comment: on a page, as a
// paper-clip comment, rather than to the document).
type PDFAttachment struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Size        int64  `json:"size"`
	Comment     bool   `json:"comment"`
}

// PDFHidden is one kind of information a file may carry out of sight.
type PDFHidden struct {
	Category string `json:"category"`
	Label    string `json:"label"`
	Count    int    `json:"count"`
}

// Properties reads the PDF's properties, outline, attachments and hidden
// information, in one engine job.
func (s *Service) Properties(ctx context.Context, u files.User, id int64) (PDFProperties, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFProperties{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFProperties{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFProperties{}, err
	}
	rep, err := run(ctx, j, step("doc_open", map[string]any{"path": "in.pdf"}), infoStep(),
		step("bookmark_list", map[string]any{"doc": 1, "limit": 1000}), step("doc_hidden_info", map[string]any{"doc": 1}),
		step("hearth_attachments", map[string]any{"path": "in.pdf"}))
	if err != nil {
		return PDFProperties{}, passwordFault(err)
	}
	var info struct {
		Title, Author, Subject, Keywords, Creator, Producer string
		Version                                             string        `json:"pdf_version"`
		Custom                                              []PDFProperty `json:"custom"`
		Security                                            struct {
			Protected bool `json:"protected"`
		} `json:"security"`
	}
	var marks struct {
		Bookmarks json.RawMessage `json:"bookmarks"`
		Next      *int            `json:"next"`
	}
	var hidden struct {
		Categories []PDFHidden `json:"categories"`
	}
	var att struct {
		Attachments []PDFAttachment `json:"attachments"`
	}
	for i, v := range []any{&info, &marks, &hidden, &att} {
		if err := rep.First(i+1, v); err != nil {
			return PDFProperties{}, err
		}
	}
	p := PDFProperties{Title: info.Title, Author: info.Author, Subject: info.Subject, Keywords: info.Keywords, Creator: info.Creator,
		Producer: info.Producer, Version: info.Version, Custom: info.Custom, Bookmarks: marks.Bookmarks, MoreBookmarks: marks.Next != nil,
		Attachments: att.Attachments, Protected: info.Security.Protected, Hidden: hidden.Categories}
	if p.Custom == nil {
		p.Custom = []PDFProperty{}
	}
	if p.Attachments == nil {
		p.Attachments = []PDFAttachment{}
	}
	if p.Hidden == nil {
		p.Hidden = []PDFHidden{}
	}
	if len(p.Bookmarks) == 0 {
		p.Bookmarks = json.RawMessage("[]")
	}
	return p, nil
}

// ErrAttachments refuses to save attachments that unpack to more than the
// engine writes out in one job (pdf/src/extra.rs, MAX_WRITTEN).
var ErrAttachments = fault.New(413, "too_large", "These attachments are too large together (2 GB at most). Save them one at a time.")

// SaveAttachments saves the PDF's attachments (the 1-based indexes in
// which, or all) as files next to it, under their own names made safe.
func (s *Service) SaveAttachments(ctx context.Context, u files.User, id int64, which []int) (PDFMade, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return PDFMade{}, err
	}
	j, err := s.job()
	if err != nil {
		return PDFMade{}, err
	}
	defer j.Close()
	if err := s.stage(ctx, u, j, n, "in.pdf"); err != nil {
		return PDFMade{}, err
	}
	a := map[string]any{"path": "in.pdf", "out_dir": "."}
	if len(which) > 0 {
		a["which"] = which
	}
	rep, err := run(ctx, j, step("hearth_attachments", a))
	if err != nil {
		return PDFMade{}, passwordFault(err)
	}
	var r struct {
		Attachments []struct {
			Index int    `json:"index"`
			Name  string `json:"name"`
			File  string `json:"file"`
			Error string `json:"error"`
		} `json:"attachments"`
		TooMuch bool `json:"too_much"`
	}
	if err := rep.First(0, &r); err != nil {
		return PDFMade{}, err
	}
	// Said before any is saved, never some of them without a word.
	if r.TooMuch {
		return PDFMade{}, ErrAttachments
	}
	made := PDFMade{Files: []files.Node{}}
	for _, at := range r.Attachments {
		if len(which) > 0 && !slices.Contains(which, at.Index) {
			continue
		}
		if at.File == "" {
			return made, fault.Invalid("attachment_unreadable", fmt.Sprintf("%s cannot be read: %s", at.Name, at.Error))
		}
		f, err := j.Open(at.File)
		if err != nil {
			return made, err
		}
		node, err := s.saveNew(ctx, u, f, path.Dir(n.Path), freeFileName(at.Name, fmt.Sprintf("attachment %d", at.Index)))
		f.Close()
		if err != nil {
			return made, err
		}
		made.Files = append(made.Files, node)
	}
	if len(made.Files) == 0 {
		return made, ErrNoChange
	}
	return made, nil
}
