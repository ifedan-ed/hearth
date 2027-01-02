package reader

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

// Limits on what an EPUB may make the server do. A book is a zip of
// small files; these keep a hostile one (a zip bomb, a million entries)
// from costing more than a real book does.
const (
	// MaxBook is the largest EPUB file opened (it is read into memory).
	MaxBook = 100 << 20
	// maxEntries is the most files a book's zip may list.
	maxEntries = 20000
	// maxPart is the most a chapter, the package document or the table of
	// contents may unpack to.
	maxPart = 16 << 20
	// MaxResource is the most an image (or other resource) may unpack to.
	MaxResource = 32 << 20
)

// Errors a book can be refused with; the API turns them into answers.
var (
	ErrNotEPUB  = errors.New("reader: not an EPUB book")
	ErrTooLarge = errors.New("reader: the book is too large to read here")
)

// Book is an EPUB opened for reading: its title and author, the chapters
// in reading order (the spine), the table of contents, and the zip it
// reads the chapters and pictures from.
type Book struct {
	Title    string
	Author   string
	Language string
	Chapters []Chapter
	TOC      []TOCEntry

	zip *zip.Reader
	// files maps each path in the zip to its entry.
	files map[string]*zip.File
	// media is each manifest item's media type, by path.
	media map[string]string
	// spineAt is a chapter's index by its path.
	spineAt map[string]int
	// size is the book's file size, for the cache's budget.
	size int64
	// text is the chapters' text for searching (find.go), read on the
	// first search.
	text bookText
	// Cover is the cover picture's path in the book ("" none): the
	// manifest's cover-image (EPUB 3), or the item an EPUB 2 book names in
	// <meta name="cover">.
	Cover string
}

// Chapter is one document of the spine.
type Chapter struct {
	Path  string `json:"-"`
	Title string `json:"title"`
	// Weight is the chapter's unpacked size: how much of the book it is,
	// for progress through the whole book.
	Weight int64 `json:"weight"`
	// Linear false: an aside the book reaches by links (notes, a cover),
	// not read in order.
	Linear bool `json:"linear"`
}

// TOCEntry is one line of the table of contents.
type TOCEntry struct {
	Title string `json:"title"`
	// Chapter is the spine index it opens; Fragment the place in it: the
	// element's id as the chapter's sanitised HTML carries it (prefixed).
	Chapter  int        `json:"chapter"`
	Fragment string     `json:"fragment,omitempty"`
	Children []TOCEntry `json:"children,omitempty"`
}

// Open reads an EPUB of size bytes from r. Only the container, the
// package document and the table of contents are read now; chapters and
// pictures are unpacked when asked for.
func Open(r io.ReaderAt, size int64) (*Book, error) {
	if size > MaxBook {
		return nil, ErrTooLarge
	}
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, ErrNotEPUB
	}
	if len(z.File) > maxEntries {
		return nil, ErrTooLarge
	}
	b := &Book{zip: z, files: map[string]*zip.File{}, media: map[string]string{}, spineAt: map[string]int{}, size: size}
	for _, f := range z.File {
		// Names are only ever looked up, never used as paths on a disk, so
		// a name with ".." in it reaches nothing outside the zip; a clean
		// form is kept so references resolve.
		name := path.Clean("/" + f.Name)[1:]
		if _, dup := b.files[name]; !dup {
			b.files[name] = f
		}
	}
	rootfile, err := b.rootfile()
	if err != nil {
		return nil, err
	}
	if err := b.readPackage(rootfile); err != nil {
		return nil, err
	}
	return b, nil
}

// container is META-INF/container.xml: where the package document is.
type container struct {
	Rootfiles []struct {
		FullPath  string `xml:"full-path,attr"`
		MediaType string `xml:"media-type,attr"`
	} `xml:"rootfiles>rootfile"`
}

func (b *Book) rootfile() (string, error) {
	data, err := b.read("META-INF/container.xml", maxPart)
	if err != nil {
		return "", ErrNotEPUB
	}
	var c container
	if err := decodeXML(data, &c); err != nil {
		return "", ErrNotEPUB
	}
	for _, r := range c.Rootfiles {
		if r.MediaType == "" || r.MediaType == "application/oebps-package+xml" {
			return path.Clean("/" + r.FullPath)[1:], nil
		}
	}
	return "", ErrNotEPUB
}

// opf is the package document, as much of it as reading needs.
type opf struct {
	Metadata struct {
		Titles    []string `xml:"title"`
		Creators  []string `xml:"creator"`
		Languages []string `xml:"language"`
		Metas     []struct {
			Name    string `xml:"name,attr"`
			Content string `xml:"content,attr"`
		} `xml:"meta"`
	} `xml:"metadata"`
	Manifest []struct {
		ID         string `xml:"id,attr"`
		Href       string `xml:"href,attr"`
		MediaType  string `xml:"media-type,attr"`
		Properties string `xml:"properties,attr"`
	} `xml:"manifest>item"`
	Spine struct {
		TOC   string `xml:"toc,attr"`
		Items []struct {
			IDRef  string `xml:"idref,attr"`
			Linear string `xml:"linear,attr"`
		} `xml:"itemref"`
	} `xml:"spine"`
}

func (b *Book) readPackage(at string) error {
	data, err := b.read(at, maxPart)
	if err != nil {
		return ErrNotEPUB
	}
	var p opf
	if err := decodeXML(data, &p); err != nil {
		return ErrNotEPUB
	}
	b.Title = firstText(p.Metadata.Titles)
	b.Author = firstText(p.Metadata.Creators)
	b.Language = firstText(p.Metadata.Languages)
	dir := path.Dir(at)
	byID := map[string]string{}
	var navPath, ncxPath string
	coverID := ""
	for _, m := range p.Metadata.Metas {
		if m.Name == "cover" {
			coverID = m.Content
		}
	}
	for _, it := range p.Manifest {
		full, ok := resolve(dir, it.Href)
		if !ok {
			continue
		}
		byID[it.ID] = full
		b.media[full] = it.MediaType
		if strings.HasPrefix(it.MediaType, "image/") && (strings.Contains(" "+it.Properties+" ", " cover-image ") || (b.Cover == "" && it.ID == coverID)) {
			b.Cover = full
		}
		if strings.Contains(" "+it.Properties+" ", " nav ") {
			navPath = full
		}
		if it.ID == p.Spine.TOC || (ncxPath == "" && it.MediaType == "application/x-dtbncx+xml") {
			ncxPath = full
		}
	}
	for _, ref := range p.Spine.Items {
		full, ok := byID[ref.IDRef]
		if !ok {
			continue
		}
		f := b.files[full]
		if f == nil {
			continue
		}
		if _, dup := b.spineAt[full]; dup {
			continue
		}
		b.spineAt[full] = len(b.Chapters)
		b.Chapters = append(b.Chapters, Chapter{Path: full, Weight: max(int64(f.UncompressedSize64), 1), Linear: ref.Linear != "no"})
	}
	if len(b.Chapters) == 0 {
		return ErrNotEPUB
	}
	// The EPUB 3 navigation document first; the EPUB 2 NCX when there is
	// none or it lists nothing. A book with neither gets a contents list
	// made from its chapters.
	if navPath != "" {
		b.TOC = b.readNav(navPath)
	}
	if len(b.TOC) == 0 && ncxPath != "" {
		b.TOC = b.readNCX(ncxPath)
	}
	b.nameChapters(b.TOC)
	if len(b.TOC) == 0 {
		for i, c := range b.Chapters {
			if c.Linear {
				b.TOC = append(b.TOC, TOCEntry{Title: fmt.Sprintf("Part %d", i+1), Chapter: i})
			}
		}
	}
	return nil
}

// nameChapters gives each chapter the title of the first contents entry
// that opens it.
func (b *Book) nameChapters(entries []TOCEntry) {
	for _, e := range entries {
		if b.Chapters[e.Chapter].Title == "" {
			b.Chapters[e.Chapter].Title = e.Title
		}
		b.nameChapters(e.Children)
	}
}

// target turns a reference from the document at base into a chapter index
// and fragment; ok is false when it points outside the spine.
func (b *Book) target(base, href string) (int, string, bool) {
	ref, frag, _ := strings.Cut(href, "#")
	full := base
	if ref != "" {
		var ok bool
		if full, ok = resolve(path.Dir(base), ref); !ok {
			return 0, "", false
		}
	}
	i, ok := b.spineAt[full]
	return i, frag, ok
}

// tocLevels is how many levels below the first a book's contents keep:
// more is no book's, and each costs whoever draws or indents the list.
const tocLevels = 6

// ncx is the EPUB 2 table of contents.
type ncxPoint struct {
	Label   string `xml:"navLabel>text"`
	Content struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Children []ncxPoint `xml:"navPoint"`
}

func (b *Book) readNCX(at string) []TOCEntry {
	data, err := b.read(at, maxPart)
	if err != nil {
		return nil
	}
	var doc struct {
		Points []ncxPoint `xml:"navMap>navPoint"`
	}
	if decodeXML(data, &doc) != nil {
		return nil
	}
	var walk func([]ncxPoint, int) []TOCEntry
	walk = func(ps []ncxPoint, depth int) []TOCEntry {
		var out []TOCEntry
		for _, p := range ps {
			ch, frag, ok := b.target(at, p.Content.Src)
			kids := []TOCEntry(nil)
			if depth < tocLevels {
				kids = walk(p.Children, depth+1)
			}
			if !ok {
				out = append(out, kids...)
				continue
			}
			out = append(out, TOCEntry{Title: clean(p.Label), Chapter: ch, Fragment: htmlID(frag), Children: kids})
		}
		return out
	}
	return walk(doc.Points, 0)
}

// readNav reads the EPUB 3 navigation document's table of contents (the
// nav with epub:type="toc", or the first nav): nested ol/li/a. A list
// below the last level kept (tocLevels) adds its entries to that level.
func (b *Book) readNav(at string) []TOCEntry {
	data, err := b.read(at, maxPart)
	if err != nil {
		return nil
	}
	d := newDecoder(data)
	type frame struct {
		entries []TOCEntry
		cur     *TOCEntry
	}
	var (
		inNav, done bool
		navDepth    int
		stack       []*frame
		// below counts the lists open under the last level kept.
		below int
		// entry is the element whose text is the entry being read ("":
		// none): the <a>, or the <span> of a heading without a link. A
		// <span> inside an <a> is part of its words.
		entry  string
		aText  strings.Builder
		aHref  string
		result []TOCEntry
	)
	for !done {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if !inNav {
				if name == "nav" && (attr(t, "type") == "toc" || attr(t, "type") == "") {
					inNav, navDepth = true, 0
				}
				continue
			}
			switch name {
			case "nav":
				navDepth++
			case "ol":
				if len(stack) > tocLevels {
					below++
					continue
				}
				stack = append(stack, &frame{})
			case "a", "span":
				if len(stack) > 0 && (name == "a" || entry == "") {
					entry, aHref = name, attr(t, "href")
					aText.Reset()
				}
			}
		case xml.CharData:
			if entry != "" {
				aText.Write(t)
			}
		case xml.EndElement:
			if !inNav {
				continue
			}
			switch name := strings.ToLower(t.Name.Local); name {
			case "a", "span":
				if entry == name && len(stack) > 0 {
					entry = ""
					top := stack[len(stack)-1]
					e := TOCEntry{Title: clean(aText.String()), Chapter: -1}
					if ch, frag, ok := b.target(at, aHref); ok && aHref != "" {
						e.Chapter, e.Fragment = ch, htmlID(frag)
					}
					top.entries = append(top.entries, e)
					top.cur = &top.entries[len(top.entries)-1]
				}
			case "ol":
				if below > 0 {
					below--
					continue
				}
				if len(stack) == 0 {
					continue
				}
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				kept := keepTargets(top.entries)
				if len(stack) == 0 {
					result = kept
					continue
				}
				if parent := stack[len(stack)-1]; parent.cur != nil {
					parent.cur.Children = kept
				} else {
					parent.entries = append(parent.entries, kept...)
				}
			case "nav":
				if navDepth == 0 {
					done = true
				}
				navDepth--
			}
		}
	}
	return result
}

// keepTargets drops entries that open nothing (a heading without a link)
// but keeps what is under them.
func keepTargets(es []TOCEntry) []TOCEntry {
	out := make([]TOCEntry, 0, len(es))
	for _, e := range es {
		if e.Chapter < 0 {
			out = append(out, e.Children...)
			continue
		}
		out = append(out, e)
	}
	return out
}

// read unpacks one file of the book, refusing one larger than limit.
func (b *Book) read(name string, limit int64) ([]byte, error) {
	f := b.files[name]
	if f == nil {
		return nil, fmt.Errorf("reader: %q is not in the book", name)
	}
	if f.UncompressedSize64 > uint64(limit) {
		return nil, ErrTooLarge
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	// The size in the zip's directory can lie: read one byte past the
	// limit to tell.
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Resource is a picture (or other file) inside the book, by its path,
// with its media type. Only the book's own manifest says what a file is.
func (b *Book) Resource(name string) ([]byte, string, error) {
	media, ok := b.media[name]
	if !ok || !strings.HasPrefix(media, "image/") {
		return nil, "", fmt.Errorf("reader: %q is not a picture in the book", name)
	}
	data, err := b.read(name, MaxResource)
	return data, media, err
}

// resolve joins a relative reference to the folder it is in. ok is false
// for a reference that is not to a file in the book (a URL with a
// scheme, or one climbing out of the zip's top).
func resolve(dir, ref string) (string, bool) {
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" {
		return "", false
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") {
		p = path.Join("/"+dir, p)
	}
	p = path.Clean(p)
	if p == "/" {
		return "", false
	}
	return p[1:], true
}

// newDecoder reads the navigation document (XHTML) leniently: it may
// carry HTML entities (&nbsp;) and the odd unclosed <br>.
func newDecoder(data []byte) *xml.Decoder {
	d := xmlDecoder(data)
	d.AutoClose = xml.HTMLAutoClose
	return d
}

// xmlDecoder reads the package document, container and NCX: XML, where
// <meta> and <link> have content and must not be closed early, but still
// with HTML entities allowed.
func xmlDecoder(data []byte) *xml.Decoder {
	d := xml.NewDecoder(bytes.NewReader(toUTF8(data)))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	// It is UTF-8 by now, whatever it declares.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d
}

// declared is the charset an XML declaration names.
var declared = regexp.MustCompile(`^\s*<\?xml[^>]*\sencoding\s*=\s*["']([^"'>]+)`)

// toUTF8 is a document of the book in UTF-8: most are; an older one is
// converted from what its first bytes, its XML declaration or its <meta>
// say, and a byte that is no letter in it shows as a replacement mark.
// No text holds a NUL: bytes that do are not a document (a protected
// book's chapters), and give nothing.
func toUTF8(data []byte) []byte {
	if !utf8.Valid(data) {
		kind := "text/html"
		if m := declared.FindSubmatch(data); m != nil {
			kind += "; charset=" + string(m[1])
		}
		e, _, _ := charset.DetermineEncoding(data, kind)
		if out, err := e.NewDecoder().Bytes(data); err == nil {
			data = out
		}
		data = bytes.ToValidUTF8(data, []byte("\uFFFD"))
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	return data
}

func decodeXML(data []byte, v any) error { return xmlDecoder(data).Decode(v) }

// attr is an attribute's value by local name.
func attr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if strings.EqualFold(a.Name.Local, name) {
			return a.Value
		}
	}
	return ""
}

// clean folds runs of white space, as a reader shows a title.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func firstText(ss []string) string {
	for _, s := range ss {
		if c := clean(s); c != "" {
			return c
		}
	}
	return ""
}

// CoverOf is the cover picture of an EPUB of size bytes in r, with its
// media type (internal/preview makes the book's thumbnail from it, the
// Library's and Files' covers). ErrNotEPUB when it is no book; a book
// without a declared cover gives no picture and no error.
func CoverOf(r io.ReaderAt, size int64) ([]byte, string, error) {
	b, err := Open(r, size)
	if err != nil {
		return nil, "", err
	}
	if b.Cover == "" {
		return nil, "", nil
	}
	return b.Resource(b.Cover)
}
