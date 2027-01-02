// Package docpdf makes PDFs of documents in Files through Typst
// (internal/typst): a .typ file as written, and a Markdown file set on
// Hearth's Markdown page. The PDF is downloaded or saved beside the file.
//
// Everything is read as the person through files.Service: the document,
// and each file it uses, from its own folder and the folders under it
// only. A name that climbs out of the folder is refused before Files is
// asked (typst.Clean), and the compile itself runs where the kernel lets
// it read nothing else (internal/typst's jail), so an export can never
// read another person's files, nor this person's outside the folder.
package docpdf

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/typst"
)

// Service makes PDFs of documents.
type Service struct {
	files  *files.Service
	engine *typst.Engine
}

// New returns the service; with no engine every export refuses with
// typst.ErrOff.
func New(f *files.Service, e *typst.Engine) *Service { return &Service{files: f, engine: e} }

// Enabled reports whether export is available.
func (s *Service) Enabled() bool { return s != nil && s.engine.Enabled() }

// FontOrder is the bundled fonts in the order the server's typst finds
// them (typst.Engine.FontOrder), nil when export is off.
func (s *Service) FontOrder() []string {
	if !s.Enabled() {
		return nil
	}
	return s.engine.FontOrder()
}

// Engine is the compiler (for the fonts for everyone, which the admins
// manage through it); nil when export is off.
func (s *Service) Engine() *typst.Engine {
	if !s.Enabled() {
		return nil
	}
	return s.engine
}

// Refusals.
var (
	ErrKind = fault.Invalid("not_a_document", "Only Typst and Markdown files export to PDF this way")
	// MaxSource is the largest document file read (the source itself;
	// the files it uses count against the engine's input limit).
	MaxSource int64 = 8 << 20
)

// PDF is a made PDF: its bytes and name, and what it took.
type PDF struct {
	Data   []byte
	Name   string
	Pages  int
	TookMS int64
	// Warnings are typst's warnings (a .typ file's), at their lines.
	Warnings []typst.Diagnostic
}

// kind is which documents export: by extension, as Files shows them.
func kind(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".typ":
		return "typst"
	case ".md", ".markdown":
		return "markdown"
	}
	return ""
}

// Make compiles the file id to a PDF.
func (s *Service) Make(ctx context.Context, u files.User, id int64) (PDF, files.Node, error) {
	if !s.Enabled() {
		return PDF{}, files.Node{}, typst.ErrOff
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return PDF{}, files.Node{}, err
	}
	if len(nodes) == 0 {
		return PDF{}, files.Node{}, files.ErrNotFound
	}
	n := nodes[0]
	k := kind(n.Name)
	if n.IsDir || k == "" {
		return PDF{}, n, ErrKind
	}
	src := &folder{files: s.files, u: u, dir: path.Dir(n.Path)}
	var res *typst.Result
	if k == "typst" {
		res, err = s.engine.Compile(ctx, src, n.Name)
	} else {
		res, err = s.markdown(ctx, src, n)
	}
	var ce *typst.CompileError
	if errors.As(err, &ce) {
		return PDF{}, n, ce.Fault()
	}
	if err != nil {
		return PDF{}, n, err
	}
	return PDF{Data: res.PDF, Name: strings.TrimSuffix(n.Name, path.Ext(n.Name)) + ".pdf", Pages: res.Pages,
		TookMS: res.Took.Milliseconds(), Warnings: res.Warnings}, n, nil
}

// Save makes the PDF and writes it beside the file, as a new version
// when a PDF of that name is there already (an export again updates it).
func (s *Service) Save(ctx context.Context, u files.User, id int64) (PDF, files.Node, error) {
	p, n, err := s.Make(ctx, u, id)
	if err != nil {
		return p, files.Node{}, err
	}
	out, _, err := s.files.Write(ctx, u, path.Join(path.Dir(n.Path), p.Name), strings.NewReader(string(p.Data)), int64(len(p.Data)), files.WriteOptions{})
	return p, out, err
}

// markdown compiles a Markdown file: written as Typst (typst.
// MarkdownToTypst) under a name of its own that no file in the folder
// can take, with its pictures read from the folder.
func (s *Service) markdown(ctx context.Context, src *folder, n files.Node) (*typst.Result, error) {
	r, _, err := s.files.Read(ctx, src.u, n.Path, 0, -1)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxSource+1))
	r.Close()
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxSource {
		return nil, fault.New(413, "too_large", "The Markdown file is over 8 MB")
	}
	return s.compileMarkdown(ctx, src, n.Name, data)
}

// compileMarkdown sets Markdown text on Hearth's Markdown page; name is
// the document's own name in its folder, against which its pictures'
// references are read.
func (s *Service) compileMarkdown(ctx context.Context, src *folder, name string, data []byte) (*typst.Result, error) {
	doc := typst.MarkdownToTypst(data, func(ref string) string {
		if u, err := url.PathUnescape(ref); err == nil {
			ref = u
		}
		p := typst.Clean(name, strings.SplitN(ref, "?", 2)[0])
		if !typst.Usable(p) {
			return ""
		}
		// A picture that is not there (or is written into the text as data:)
		// is left out and named, not the end of the whole document.
		r, _, err := src.Open(ctx, p)
		if err != nil {
			return ""
		}
		r.Close()
		return p
	})
	src.main = &generated{name: markdownMain, text: doc}
	return s.engine.Compile(ctx, src, markdownMain)
}

// FromMarkdown makes a PDF of Markdown that is not a file (the Copilot's
// answer saved as a PDF) on the same page as a Markdown file's export.
// Pictures it names are read from the folder dir as the person, as a
// file's would be from its own folder.
func (s *Service) FromMarkdown(ctx context.Context, u files.User, dir string, md []byte) (PDF, error) {
	if !s.Enabled() {
		return PDF{}, typst.ErrOff
	}
	if int64(len(md)) > MaxSource {
		return PDF{}, fault.New(413, "too_large", "The text is over 8 MB")
	}
	res, err := s.compileMarkdown(ctx, &folder{files: s.files, u: u, dir: dir}, markdownMain, md)
	var ce *typst.CompileError
	if errors.As(err, &ce) {
		return PDF{}, ce.Fault()
	}
	if err != nil {
		return PDF{}, err
	}
	return PDF{Data: res.PDF, Pages: res.Pages, TookMS: res.Took.Milliseconds(), Warnings: res.Warnings}, nil
}

// markdownMain is the generated document's name. The folder source
// answers it itself, before Files, so a file of that name in the folder
// is never compiled in its place.
const markdownMain = "hearth-markdown-export.typ"

type generated struct{ name, text string }

// folder is a document's folder as typst.Source: files read as the
// person, inside the folder only.
type folder struct {
	files *files.Service
	u     files.User
	dir   string
	main  *generated
}

func (f *folder) Open(ctx context.Context, rel string) (io.ReadCloser, int64, error) {
	if f.main != nil && rel == f.main.name {
		return io.NopCloser(strings.NewReader(f.main.text)), int64(len(f.main.text)), nil
	}
	if typst.Clean("", rel) != rel || rel == "" {
		return nil, 0, fs.ErrNotExist
	}
	r, n, err := f.files.Read(ctx, f.u, path.Join(f.dir, rel), 0, -1)
	if err != nil {
		// Missing, a folder, or not the person's to read: all the same to
		// the document.
		if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrForbidden) || errors.Is(err, files.ErrIsDir) {
			return nil, 0, fs.ErrNotExist
		}
		if f, ok := fault.As(err); ok && (f.Status == 404 || f.Status == 403) {
			return nil, 0, fs.ErrNotExist
		}
		return nil, 0, err
	}
	return r, n.Size, nil
}

// Export is a file of a .typ document in another format typst makes
// itself (typst.Options.Format: png, svg, html): pictures of the pages
// (one, or a .zip of them all when there are several) or the HTML.
type Export struct {
	Data []byte
	Name string
	Mime string
	// Of is the document's own name.
	Of string
}

// ErrFormat refuses a format typst does not make.
var ErrFormat = fault.Invalid("export_format", "Export as pdf, png, svg or html")

// Export compiles the .typ file id to format.
func (s *Service) Export(ctx context.Context, u files.User, id int64, format string) (Export, error) {
	mimes := map[string]string{"png": "image/png", "svg": "image/svg+xml", "html": "text/html; charset=utf-8"}
	mime, ok := mimes[format]
	if !ok {
		return Export{}, ErrFormat
	}
	if !s.Enabled() {
		return Export{}, typst.ErrOff
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return Export{}, err
	}
	if len(nodes) == 0 {
		return Export{}, files.ErrNotFound
	}
	n := nodes[0]
	if n.IsDir || kind(n.Name) != "typst" {
		return Export{}, fault.Invalid("not_typst", "Only Typst documents export to pictures and HTML")
	}
	src := &folder{files: s.files, u: u, dir: path.Dir(n.Path)}
	res, err := s.engine.CompileWith(ctx, src, n.Name, typst.Options{Format: format})
	var ce *typst.CompileError
	if errors.As(err, &ce) {
		return Export{}, ce.Fault()
	}
	if err != nil {
		return Export{}, err
	}
	base := strings.TrimSuffix(n.Name, path.Ext(n.Name))
	if len(res.Files) == 1 {
		return Export{Data: res.Files[0].Data, Name: base + "." + format, Mime: mime, Of: n.Name}, nil
	}
	// Several pages: one .zip of them, named base-01.png and so on.
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, f := range res.Files {
		w, err := zw.Create(base + "-" + strings.TrimPrefix(f.Name, "page-"))
		if err != nil {
			return Export{}, err
		}
		if _, err := w.Write(f.Data); err != nil {
			return Export{}, err
		}
	}
	if err := zw.Close(); err != nil {
		return Export{}, err
	}
	return Export{Data: b.Bytes(), Name: base + "-" + format + ".zip", Mime: "application/zip", Of: n.Name}, nil
}

// Fonts names the person's own fonts for the document (typst.FontLister):
// font files in its folder and in a "fonts" folder in it, as they may
// read them.
func (f *folder) Fonts(ctx context.Context) ([]string, error) {
	var out []string
	for _, sub := range []string{"", "fonts"} {
		_, kids, err := f.files.List(ctx, f.u, path.Join(f.dir, sub))
		if err != nil {
			if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrForbidden) || errors.Is(err, files.ErrNotDir) {
				continue
			}
			if fe, ok := fault.As(err); ok && (fe.Status == 404 || fe.Status == 403) {
				continue
			}
			return nil, err
		}
		for _, k := range kids {
			if !k.IsDir && typst.IsFontFile(k.Name) {
				out = append(out, path.Join(sub, k.Name))
			}
		}
	}
	return out, nil
}
