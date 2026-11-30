package importer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"hearth/internal/notes/importer/onenote"
)

// OneNote's own formats, told apart by their first bytes (SniffOneNote).
const (
	FormatMHT      = "mht"     // a page saved as Single File Web Page
	FormatSection  = "one"     // a section file (.one)
	FormatPackage  = "onepkg"  // OneNote's Export, Notebook (.onepkg)
	FormatFolder   = "zip"     // OneDrive's download of a notebook folder
	FormatTOC      = "onetoc2" // a notebook's table of contents alone
	maxSniff       = 16
	sectionGUID    = "\xe4\x52\x5c\x7b\x8c\xd8\xa7\x4d\xae\xb1\x53\x78\xd0\x29\x96\xd3" // {7B5C52E4-D88C-4DA7-AEB1-5378D02996D3}
	tocGUID        = "\xa1\x2f\xff\x43\xd9\xef\x76\x4c\x9e\xe2\x10\xea\x57\x22\x76\x5f" // {43FF2FA1-EFD9-4C76-9EE2-10EA5722765F}
	cabinetMagic   = "MSCF"
	zipMagic       = "PK\x03\x04"
	untitledPage   = "Untitled page"
	sectionJoiner  = " - "
	unresolvedNote = "links to pages outside this import were left as text"
)

// SniffOneNote says which of OneNote's formats a file is, by its first
// bytes rather than its name: OneNote section and table-of-contents files
// (desktop and OneDrive's alike) start with their type's GUID, packages
// are cabinets, OneDrive's downloads zips; anything else is read as an
// .mht page.
func SniffOneNote(r io.ReaderAt) string {
	var b [maxSniff]byte
	n, _ := r.ReadAt(b[:], 0)
	head := string(b[:n])
	switch {
	case strings.HasPrefix(head, sectionGUID):
		return FormatSection
	case strings.HasPrefix(head, tocGUID):
		return FormatTOC
	case strings.HasPrefix(head, cabinetMagic):
		return FormatPackage
	case strings.HasPrefix(head, zipMagic):
		return FormatFolder
	}
	return FormatMHT
}

// OneNoteReport is what an import of OneNote's own files could not bring
// in, in words for the person.
type OneNoteReport struct {
	Skipped []string
}

// OneNoteFile reads OneNote's own files (format from SniffOneNote) into
// pages of one notebook: sections in OneNote's order (a section inside
// section groups is named "Group - Section"), with their colours; pages
// in order, with their creation dates and, for subpages, their level;
// text with its formatting, lists, to-do boxes, tags, tables, links
// between the imported pages, pictures, attached files and pen drawings
// (as Hearth ink, so they can be drawn on further). fileName names a
// lone section.
//
// The file is read by the confined WebAssembly reader (package onenote);
// this side turns its plain description into Notes' documents.
func OneNoteFile(ctx context.Context, r io.ReaderAt, size int64, format, fileName, notebook string, sink Sink) (OneNoteReport, error) {
	var rep OneNoteReport
	if size > onenote.MaxInput {
		return rep, fmt.Errorf("the file is larger than %d MB", onenote.MaxInput>>20)
	}
	var (
		mode  string
		input io.Reader
		n     = size
	)
	switch format {
	case FormatSection:
		mode, input = onenote.ModeSection, io.NewSectionReader(r, 0, size)
	case FormatPackage:
		mode, input = onenote.ModePackage, io.NewSectionReader(r, 0, size)
	case FormatFolder:
		framed, err := frameZip(r, size)
		if err != nil {
			return rep, err
		}
		mode, input, n = onenote.ModeFolder, framed, int64(framed.Len())
	case FormatTOC:
		return rep, errors.New("that is a notebook's table of contents (.onetoc2) only: import the notebook's .onepkg, a .zip of its folder, or its .one files")
	default:
		return rep, errors.New("not a OneNote file")
	}
	res, err := onenote.Read(ctx, mode, strings.TrimSuffix(path.Base(fileName), path.Ext(fileName)), input, n)
	if err != nil {
		return rep, oneNoteError(err)
	}
	defer res.Close()
	nb := res.Notebook
	rep.Skipped = append(rep.Skipped, nb.Skipped...)

	// Every page gets its Hearth id first, so links between pages can be
	// written whichever comes first.
	ids := map[string]string{}
	for _, s := range nb.Sections {
		for _, p := range s.Pages {
			ids[strings.ToUpper(p.ID)] = newID()
		}
	}
	names := map[string]int{}
	unresolved := 0
	for si, s := range nb.Sections {
		section := sectionName(s.Path, names)
		for pi, p := range s.Pages {
			b := &oneNoteDoc{res: res, ids: ids, files: map[string]File{}, title: p.Title}
			d := b.page(p.Blocks)
			rep.Skipped = append(rep.Skipped, b.skipped...)
			unresolved += b.unresolved
			title := cleanTitle(p.Title, "")
			if title == "" {
				title = firstLine(b.firstText, untitledPage)
			}
			page := Page{
				ID: ids[strings.ToUpper(p.ID)], Notebook: notebook, Section: section, Title: title,
				Created: parseTime(p.Created), Doc: d, Files: b.files,
				Order: pi + 1, SectionOrder: si + 1, SectionColor: s.Color,
			}
			if m := parseTime(p.Modified); !m.IsZero() {
				page.Extra = append(page.Extra, "updated: "+m.Format(time.RFC3339))
			}
			if p.Level > 1 {
				// Notes has no subpages: the order keeps a subpage after
				// its page, and its level is kept in the front matter.
				page.Extra = append(page.Extra, fmt.Sprintf("onenote-level: %d", p.Level))
			}
			if err := sink(page); err != nil {
				return rep, err
			}
		}
	}
	if unresolved > 0 {
		rep.Skipped = append(rep.Skipped, fmt.Sprintf("%d %s", unresolved, unresolvedNote))
	}
	return rep, nil
}

// oneNoteError words the reader's refusals for the person.
func oneNoteError(err error) error {
	var e *onenote.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case "encrypted":
		return errors.New("the section is password-protected: remove the password in OneNote, then export it again")
	case "not_onenote":
		return errors.New("not a OneNote file")
	case "too_large":
		return fmt.Errorf("the notebook is too large to import at once (%s)", e.Message)
	case "empty":
		return fmt.Errorf("nothing to import: %s", e.Message)
	case "package":
		return fmt.Errorf("the OneNote package is damaged (%s)", e.Message)
	}
	return fmt.Errorf("the OneNote file is damaged (%s)", e.Message)
}

// frameZip takes a OneDrive download's OneNote files (.one, .onetoc2) out
// of the zip and frames them for the reader, within the reader's input
// cap. Names not in UTF-8 are the old DOS code page, which Windows' own
// zip tool still writes.
func frameZip(r io.ReaderAt, size int64) (*bytes.Buffer, error) {
	t, err := Zip(r, size)
	if err != nil {
		return nil, err
	}
	names, err := t.Names()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	for _, n := range names {
		ext := strings.ToLower(path.Ext(n))
		if ext != ".one" && ext != ".onetoc2" {
			continue
		}
		b, err := t.Read(n)
		if err != nil {
			return nil, err
		}
		if int64(buf.Len()+len(b)+len(n)+8) > onenote.MaxInput {
			return nil, fmt.Errorf("the notebook is larger than %d MB", onenote.MaxInput>>20)
		}
		name := n
		if !utf8.ValidString(name) {
			if d, err := charmap.CodePage437.NewDecoder().String(name); err == nil {
				name = d
			}
		}
		if err := onenote.Frame(&buf, name, b); err != nil {
			return nil, err
		}
	}
	if buf.Len() == 0 {
		return nil, errors.New("the zip holds no OneNote files (.one)")
	}
	return &buf, nil
}

// sectionName joins a section's groups and name, numbering a repeat so
// two sections never pour into one.
func sectionName(p []string, seen map[string]int) string {
	name := cleanTitle(strings.Join(p, sectionJoiner), FirstSectionName)
	seen[strings.ToLower(name)]++
	if n := seen[strings.ToLower(name)]; n > 1 {
		name = fmt.Sprintf("%s (%d)", name, n)
	}
	return name
}

// FirstSectionName names a section that has none.
const FirstSectionName = "Section"

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// firstLine is the first line of text, shortened, for a page without a
// title.
func firstLine(s, fallback string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return cleanTitle(s, fallback)
}
