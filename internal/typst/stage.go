package typst

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"

	"hearth/internal/fault"
	"hearth/internal/typstpkg"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Source is the document's folder as the person sees it in Files. Open
// opens rel (a clean slash path inside the folder, "img/logo.png") as
// that person, so shares and permissions decide what may be read; a file
// that is not there (or not theirs to read) is fs.ErrNotExist.
type Source interface {
	Open(ctx context.Context, rel string) (io.ReadCloser, int64, error)
}

// A document may use any file inside its folder (Maintainer, 2026-11-25:
// "supports everything"): sources, bibliographies, data in any format,
// pictures, plugins (.wasm, run by typst's own sandbox), syntaxes and
// themes for raw, text read with read(). The folder is the person's
// own (or shared with them), and nothing leaves the compile but its
// output, so the kind of file is not a risk; its place is (Clean). Hidden
// files (a name starting with ".") are never used: they hold tools'
// settings, not a document's parts.
//
// Usable says whether rel (a clean path inside the folder) may be used.
func Usable(rel string) bool {
	if rel == "" {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}

// fileName is what a string written in Typst source must look like to be
// fetched before the compile (stage): a path ending in a name with an
// extension, no spaces at its ends (inside it they are common: "Screenshot
// 2026-12-01 at 10.15.png"). Other strings are text, and a name
// built some other way is fetched when typst asks for it (stageMissing).
var fileName = regexp.MustCompile(`^(?:[^\s"][^\r\n"]{0,239})?[^/\s.][.][A-Za-z0-9_+-]{1,16}$`)

// maxGuesses bounds the strings of one source file looked up as files
// before the compile: each is a lookup in Files, and a document of a
// thousand strings with dots in them ("e.g.") must not make a thousand.
const maxGuesses = 256

// stager copies a document's files into its job folder, as it is found
// to need them, counting what it copies against the limits.
type stager struct {
	e   *Engine
	dir interface {
		PutPath(string, io.Reader, int64) error
	}
	src    Source
	staged map[string]bool
	total  int64
	// packages are the package versions the sources import; missing,
	// those the mirror could not provide and why.
	packages []typstpkg.Spec
	missing  map[typstpkg.Spec]error
	// texts are the text of every file staged (for the font choice);
	// unread, that some file's text could not be read (then all fonts).
	texts  []string
	unread bool
	// root is the job folder (for the font folders' paths).
	root string
}

// maxTextScan is the largest file read for its characters; a larger one
// means all fonts.
const maxTextScan = 8 << 20

// binaryPicture says whether a file is a picture whose bytes hold no
// text typst sets (SVG is text, and is read).
func binaryPicture(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf", ".wasm":
		return true
	}
	return false
}

// Clean resolves ref, written in the file at from (both inside the
// folder), the way typst does: relative to that file's folder, or from
// the folder's top when it starts with "/". "" when it is not a plain
// path inside the folder (it climbs out, or holds a backslash or NUL).
func Clean(from, ref string) string {
	if ref == "" || strings.ContainsAny(ref, "\\\x00") || strings.Contains(ref, "://") {
		return ""
	}
	var parts []string
	if !strings.HasPrefix(ref, "/") {
		for _, seg := range strings.Split(path.Dir(from), "/") {
			if seg != "" && seg != "." {
				parts = append(parts, seg)
			}
		}
	}
	for _, seg := range strings.Split(ref, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(parts) == 0 {
				return ""
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, seg)
		}
	}
	return strings.Join(parts, "/")
}

// stageMain copies the main file in and what it names.
func (s *stager) stageMain(ctx context.Context, main string) error {
	if Clean("", main) != main || !strings.EqualFold(path.Ext(main), ".typ") {
		return errors.New("typst: the main file must be a .typ inside the folder")
	}
	ok, err := s.stage(ctx, main)
	if err != nil {
		return err
	}
	if !ok {
		return fs.ErrNotExist
	}
	return nil
}

// stage copies rel in (once), and when it is Typst source, every file
// its string literals name that exists: image("logo.png"),
// bibliography("refs.bib"), #include "part.typ", read("data.csv"), and
// names kept in variables first. A name built at run time is found by the
// retry instead (stageMissing). It says whether rel was there.
func (s *stager) stage(ctx context.Context, rel string) (bool, error) {
	if s.staged[rel] {
		return true, nil
	}
	if !Usable(rel) {
		return false, nil
	}
	r, size, err := s.src.Open(ctx, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer r.Close()
	if len(s.staged) >= s.e.cfg.MaxFiles {
		return false, s.e.filesErr()
	}
	if s.total+size > s.e.cfg.MaxInput {
		return false, s.e.inputErr()
	}
	s.staged[rel] = true
	left := s.e.cfg.MaxInput - s.total
	if strings.EqualFold(path.Ext(rel), ".typ") {
		// Source is read whole (it is scanned for names), within the limit.
		data, err := io.ReadAll(io.LimitReader(r, left+1))
		if err != nil {
			return false, err
		}
		if int64(len(data)) > left {
			return false, s.e.inputErr()
		}
		s.total += int64(len(data))
		s.texts = append(s.texts, string(data))
		if err := s.dir.PutPath(docDir+"/"+rel, strings.NewReader(string(data)), -1); err != nil {
			return false, err
		}
		if s.e.cfg.Packages.Enabled() {
			s.packages = append(s.packages, typstpkg.SpecsIn(string(data))...)
		}
		for _, ref := range literals(string(data)) {
			if p := Clean(rel, ref); p != "" {
				if _, err := s.stage(ctx, p); err != nil {
					return false, err
				}
			}
		}
		return true, nil
	}
	cr := &countingReader{r: r}
	// A file small enough is kept as text too, for the font choice
	// (docfonts.go): data and SVG pictures can hold text and name fonts.
	var tee bytes.Buffer
	var src io.Reader = cr
	if size >= 0 && size <= maxTextScan {
		src = io.TeeReader(cr, &tee)
	} else {
		s.unread = true
	}
	if err := s.dir.PutPath(docDir+"/"+rel, src, left); err != nil {
		if strings.Contains(err.Error(), "too large") {
			return false, s.e.inputErr()
		}
		return false, err
	}
	s.total += cr.n
	if tee.Len() > 0 {
		if utf8.Valid(tee.Bytes()) {
			s.texts = append(s.texts, tee.String())
		} else if !binaryPicture(rel) {
			// Text in another encoding: its characters are not known.
			s.unread = true
		}
	}
	return true, nil
}

// searched is typst's report of a file it looked for, to the line's last
// bracket: a name may hold one ("photo (1).png").
var searched = regexp.MustCompile(`file not found \(searched at (.+)\)`)

// stageMissing copies in the files typst looked for and did not find,
// when they exist and are inside the folder; it says whether it copied
// any (and so whether another run can get further).
func (s *stager) stageMissing(ctx context.Context, stderr, root string) (bool, error) {
	more := false
	for _, m := range searched.FindAllStringSubmatch(stderr, -1) {
		abs := m[1]
		if !strings.HasPrefix(abs, root+"/") {
			continue
		}
		rel := Clean("", "/"+strings.TrimPrefix(abs, root+"/"))
		if rel == "" || s.staged[rel] {
			continue
		}
		ok, err := s.stage(ctx, rel)
		if err != nil {
			return false, err
		}
		more = more || ok
	}
	return more, nil
}

// ensureMissing mirrors the packages typst reports it could not find
// (one built at run time, or a package's own import the mirror did not
// see), and says whether any is now there for another run.
func (s *stager) ensureMissing(ctx context.Context, stderr string) bool {
	p := s.e.cfg.Packages
	if !p.Enabled() || !strings.Contains(stderr, "package") {
		return false
	}
	more := false
	for _, sp := range typstpkg.SpecsIn(stderr) {
		if _, tried := s.missing[sp]; tried {
			continue
		}
		if err := p.Ensure(ctx, sp); err != nil {
			s.missing[sp] = err
			continue
		}
		s.missing[sp] = nil
		more = true
	}
	return more
}

// packageNote is what a person reads for typst's message about a package
// it could not have.
func (s *stager) packageNote(msg string) string {
	if !s.e.cfg.Packages.Enabled() {
		return "packages are off on this server"
	}
	// typst names the version in "package not found" but not in its
	// download error; then the one the mirror refused is meant.
	specs := typstpkg.SpecsIn(msg)
	if len(specs) == 0 {
		for sp, err := range s.missing {
			if err != nil {
				specs = append(specs, sp)
			}
		}
	}
	for _, sp := range specs {
		if err := s.missing[sp]; err != nil {
			if f, ok := fault.As(err); ok {
				return sp.String() + ": " + f.Message
			}
			return sp.String() + " could not be fetched to this server"
		}
	}
	return "a package this document imports could not be fetched to this server"
}

// literal is a Typst string literal (escapes kept as written).
var literal = regexp.MustCompile(`"((?:[^"\\\n]|\\.)*)"`)

// literals are the strings written in Typst source that could name a
// file (fileName), at most maxGuesses of them.
func literals(src string) []string {
	var out []string
	for _, m := range literal.FindAllStringSubmatch(src, -1) {
		v := strings.ReplaceAll(m[1], `\\`, `\`)
		v = strings.ReplaceAll(v, `\"`, `"`)
		if fileName.MatchString(v) {
			out = append(out, v)
			if len(out) == maxGuesses {
				break
			}
		}
	}
	return out
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// FontLister is a Source that can name the person's own fonts for a
// document: font files (.ttf, .otf, .ttc, .otc) in its folder and in a
// "fonts" folder beside it, as typst.app uses the fonts of a project.
type FontLister interface {
	Fonts(ctx context.Context) ([]string, error)
}

// maxOwnFonts bounds the person's fonts one compile reads.
const maxOwnFonts = 64

// IsFontFile says whether a name is a font typst reads.
func IsFontFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".ttf", ".otf", ".ttc", ".otc":
		return true
	}
	return false
}

// stageFonts copies the person's fonts in, each into a folder of its own
// (typst reads font folders in the order they are given, and a folder's
// files in no fixed order: one a folder keeps the order the names'),
// and returns those folders. Counted against the input limit.
func (s *stager) stageFonts(ctx context.Context) ([]string, error) {
	fl, ok := s.src.(FontLister)
	if !ok {
		return nil, nil
	}
	names, err := fl.Fonts(ctx)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	sort.Strings(names)
	if len(names) > maxOwnFonts {
		names = names[:maxOwnFonts]
	}
	var dirs []string
	for i, rel := range names {
		if Clean("", rel) != rel || !IsFontFile(rel) || !Usable(rel) {
			continue
		}
		r, size, err := s.src.Open(ctx, rel)
		if err != nil {
			continue
		}
		if s.total+size > s.e.cfg.MaxInput {
			r.Close()
			return nil, s.e.inputErr()
		}
		dir := fmt.Sprintf("ownfonts/%03d", i)
		cr := &countingReader{r: r}
		err = s.dir.PutPath(dir+"/"+path.Base(rel), cr, s.e.cfg.MaxInput-s.total)
		r.Close()
		if err != nil {
			return nil, err
		}
		s.total += cr.n
		dirs = append(dirs, s.root+"/"+dir)
	}
	return dirs, nil
}
