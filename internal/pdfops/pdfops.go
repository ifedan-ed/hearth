// Package pdfops is the PDF workspace on the server: every PDF tool a
// person uses in Hearth (organising pages, merging and splitting,
// compressing, redacting, OCR, forms, text and image edits, comparing,
// exporting, converting, new PDFs) as one function each, over the files
// system and the PDF engine.
//
// The shape of every operation is the same: find the file the person can
// see (by id, through files.Service, so shares, team folders and
// permissions apply), copy it into an engine job, run the engine's steps,
// and write the result back through files.Service, either as a new
// version of the same file (the old one stays in its history) or as a new
// file next to it. Quotas, locks, the virus scan, encryption at rest and
// the activity feed are files.Service's, never done here.
//
// Annotations, comments and form values made in the browser are saved by
// the browser (pdf.js writes the file) through Save; everything else runs
// here.
package pdfops

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/ocrengine"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

// MaxInput is the largest file the PDF tools take: big enough for long
// scanned books, small enough that a job's copy cannot fill the disk.
const MaxInput = 512 << 20

// Service runs the PDF tools.
type Service struct {
	files  *files.Service
	engine *pdfengine.Engine
	// detector is the engine with one slot of its own for the analysis of
	// what PDFs ask for (detect.go): it never waits behind, or holds up,
	// a person's edit.
	detector *pdfengine.Engine
	convert  Converter
	// images is the picture engine: pictures of kinds the PDF engine does
	// not read (HEIC, WebP, AVIF) become pages through it, and pages
	// become WebP. Nil: those kinds are refused.
	images *imageops.Engine
	// ocr is what Recognise text reads with (ocr.go): the helper or the
	// provider OCR_PROVIDER names. Nil: Recognise text is off.
	ocr ocrengine.Reader
	log *slog.Logger
}

// Converter turns office files into PDFs: the office engine the admins
// chose (internal/office, convert.go). Whether it can is asked on each
// use, as the admins may switch Office on or off at any time.
type Converter interface {
	Converts(ctx context.Context) bool
	ToPDF(ctx context.Context, u files.User, n files.Node) (io.ReadCloser, error)
}

// Deps is what the PDF tools need.
type Deps struct {
	Files  *files.Service
	Engine *pdfengine.Engine
	OCR    ocrengine.Reader
	Images *imageops.Engine
	Log    *slog.Logger
}

// New returns the service. With no engine every tool refuses with
// pdfengine.ErrOff; with no converter (SetConverter), or one that cannot
// now, only conversion does.
func New(d Deps) *Service {
	if e, ok := d.OCR.(*ocrengine.Engine); ok && e == nil {
		d.OCR = nil // no helper: no recognition, not a reader that fails
	}
	return &Service{files: d.Files, engine: d.Engine, detector: d.Engine.Separate(1), images: d.Images, ocr: d.OCR, log: d.Log}
}

// SetConverter wires in the office engine's conversion. It is set after
// New, at start-up before any request, because Office is built after the
// PDF tools (the Copilot between them uses both).
func (s *Service) SetConverter(c Converter) { s.convert = c }

// Enabled reports whether the PDF tools are available.
func (s *Service) Enabled() bool { return s != nil && s.engine.Enabled() }

// Converts reports whether office files can be turned into PDFs now.
func (s *Service) Converts(ctx context.Context) bool {
	return s.Enabled() && s.convert != nil && s.convert.Converts(ctx)
}

// Refusals.
var (
	ErrNotPDF   = fault.Invalid("not_pdf", "That is not a PDF")
	ErrReadOnly = fault.New(403, "read_only", "You can only read this file")
	ErrNoChange = fault.Invalid("no_change", "Nothing to do")
	ErrTooLarge = fault.New(413, "too_large", "The file is too large for the PDF tools (512 MB at most)")
)

// isPDF says whether a node is a PDF, by name or type.
func isPDF(n files.Node) bool {
	return !n.IsDir && (strings.EqualFold(path.Ext(n.Name), ".pdf") || n.Mime == "application/pdf")
}

// node finds the file with id as u sees it; a PDF unless anyKind.
func (s *Service) node(ctx context.Context, u files.User, id int64, anyKind bool) (files.Node, error) {
	if !s.Enabled() {
		return files.Node{}, pdfengine.ErrOff
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, err
	}
	if len(nodes) == 0 {
		return files.Node{}, files.ErrNotFound
	}
	n := nodes[0]
	if n.IsDir {
		return files.Node{}, files.ErrIsDir
	}
	if !anyKind && !isPDF(n) {
		return files.Node{}, ErrNotPDF
	}
	if n.Size > MaxInput {
		return files.Node{}, ErrTooLarge
	}
	return n, nil
}

// editable finds a PDF u may change, as it was when they loaded it: etag
// is what their page has, so a file changed meanwhile is not overwritten.
func (s *Service) editable(ctx context.Context, u files.User, id int64, etag string) (files.Node, error) {
	n, err := s.node(ctx, u, id, false)
	if err != nil {
		return n, err
	}
	if !n.Perm.Has(files.PermUpdate) {
		return n, ErrReadOnly
	}
	if etag != "" && etag != n.ETag {
		return n, files.ErrPrecondition
	}
	return n, nil
}

// job makes an engine job.
func (s *Service) job() (*pdfengine.Job, error) { return s.engine.NewJob() }

// stage copies n's content into the job as name.
func (s *Service) stage(ctx context.Context, u files.User, j *pdfengine.Job, n files.Node, name string) error {
	r, _, err := s.files.Read(ctx, u, n.Path, 0, -1)
	if err != nil {
		return err
	}
	defer r.Close()
	return j.Put(name, r, MaxInput)
}

// run runs steps, turning a step's failure into the API's 422 with the
// engine's words, or Hearth's own for a refusal people meet (letters a
// font lacks, what the document's security does not allow).
func run(ctx context.Context, j *pdfengine.Job, steps ...pdfengine.Step) (*pdfengine.Report, error) {
	rep, err := j.Run(ctx, steps)
	var se *pdfengine.StepError
	if errors.As(err, &se) {
		if chars, ok := missingGlyphs(se.Message); ok {
			return rep, fault.Conflict("missing_glyphs", "This text's font has no letters for "+chars)
		}
		// What the document's security does not allow, in Hearth's words.
		if f, ok := permissionFault(se.Message); ok {
			return rep, f
		}
		// A signature field signed already (the engine's form_set_image
		// refuses it, by hand or with a certificate).
		if se.Tool == "form_set_image" && strings.Contains(se.Message, " is already signed") {
			return rep, pdfdetect.ErrSigned
		}
		// A tool that has to write the file anew (a part of it, a repair, a
		// password taken off) in the engine's words: "rewriting it would
		// invalidate its signatures (save it incrementally instead)".
		if strings.Contains(se.Message, "is signed: rewriting it would invalidate") || strings.Contains(se.Message, "isn't possible in a signed document: it would rewrite") {
			return rep, fault.Conflict("signed", "This PDF is signed, and this would write it anew, which its signatures do not survive.")
		}
		// A file that asks for a password, in Hearth's words for every tool
		// (some answered the engine's "the document is protected by a
		// password", others "This PDF is protected by a password").
		return rep, passwordFault(se.Fault())
	}
	return rep, err
}

// missingGlyphs reads the engine's refusal of a text edit whose fonts
// cannot draw some characters (patches 0003 and 0011: "missing glyphs: Žž (...)")
// and returns those characters, quoted, for the person.
func missingGlyphs(msg string) (string, bool) {
	_, rest, ok := strings.Cut(msg, "missing glyphs: ")
	if !ok {
		return "", false
	}
	chars, _, _ := strings.Cut(rest, " (")
	if chars == "" {
		return "some of the characters typed", true
	}
	return "“" + chars + "”", true
}

// step is a shorthand for one engine step.
func step(tool string, args map[string]any) pdfengine.Step {
	return pdfengine.Step{Tool: tool, Args: args}
}

// writeBack stores the job's file name as the new content of n (its
// previous content becomes a version), if n is still as etag says.
func (s *Service) writeBack(ctx context.Context, u files.User, j *pdfengine.Job, name string, n files.Node) (files.Node, error) {
	f, err := j.Open(name)
	if err != nil {
		return files.Node{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return files.Node{}, err
	}
	out, _, err := s.files.Write(ctx, u, n.Path, f, st.Size(), files.WriteOptions{IfMatch: n.ETag})
	return out, err
}

// writeNew stores the job's file name as a new file called want in dir
// (" (2)" and so on when the name is taken).
func (s *Service) writeNew(ctx context.Context, u files.User, j *pdfengine.Job, name, dir, want string) (files.Node, error) {
	f, err := j.Open(name)
	if err != nil {
		return files.Node{}, err
	}
	defer f.Close()
	return s.saveNew(ctx, u, f, dir, want)
}

// saveNew writes r as a new file called want (or a free variant) in dir.
func (s *Service) saveNew(ctx context.Context, u files.User, r io.Reader, dir, want string) (files.Node, error) {
	free, err := s.files.FreeName(ctx, u, dir, want)
	if err != nil {
		return files.Node{}, err
	}
	size := int64(-1)
	if f, ok := r.(*os.File); ok {
		if st, err := f.Stat(); err == nil {
			size = st.Size()
		}
	}
	out, _, err := s.files.Write(ctx, u, path.Join(dir, free), r, size, files.WriteOptions{IfNoneMatch: "*"})
	return out, err
}

// base is a file name without its extension.
func base(name string) string { return strings.TrimSuffix(name, path.Ext(name)) }

// validName refuses names no file may have (for names people type).
func validName(name string) bool {
	return name != "" && len(name) <= 250 && !strings.ContainsAny(name, "/\\\x00") && strings.TrimSpace(name) == name && !strings.HasPrefix(name, ".")
}

// pdfName is name with ".pdf" added when it has no extension of its own.
func pdfName(name string) string {
	if strings.EqualFold(path.Ext(name), ".pdf") {
		return name
	}
	return name + ".pdf"
}
