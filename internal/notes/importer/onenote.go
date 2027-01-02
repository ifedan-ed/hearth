package importer

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"path"
	"strings"

	"golang.org/x/net/html"

	"hearth/internal/notes/convert"
)

// OneNote reads pages OneNote saved as "Single File Web Page" (.mht):
// OneNote 2016 and later save a page, a section or a whole notebook that
// way (File, Export). An .mht is a MIME message (multipart/related) of
// the page's HTML and its pictures, each named by Content-Location; it
// becomes one page (a section's export, one page holding all of its
// pages, named by its title). OneNote's own files (.one, .onepkg) are
// read by OneNoteFile.
func OneNote(r io.Reader, notebook, section string, sink Sink) error {
	br := bufio.NewReader(r)
	tp := textproto.NewReader(br)
	h, err := tp.ReadMIMEHeader()
	if err != nil {
		return fmt.Errorf("not a OneNote .mht file: %w", err)
	}
	mt, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		return fmt.Errorf("not a OneNote .mht file: %w", err)
	}
	parts := map[string][]byte{}
	var page []byte
	var pageType string
	if strings.HasPrefix(mt, "multipart/") {
		mr := multipart.NewReader(br, params["boundary"])
		for {
			p, err := mr.NextRawPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("a part could not be read: %w", err)
			}
			b, err := decodePart(p.Header, p)
			if err != nil {
				return err
			}
			ct, cp, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
			if page == nil && ct == "text/html" {
				page, pageType = b, cp["charset"]
				continue
			}
			if loc := p.Header.Get("Content-Location"); loc != "" {
				parts[loc] = b
				parts[path.Base(strings.ReplaceAll(loc, "\\", "/"))] = b
			}
			if id := strings.Trim(p.Header.Get("Content-ID"), "<>"); id != "" {
				parts["cid:"+id] = b
			}
		}
	} else {
		b, err := decodePart(textproto.MIMEHeader(h), br)
		if err != nil {
			return err
		}
		page = b
	}
	if page == nil {
		return fmt.Errorf("the file has no page")
	}
	if len(page) > MaxPage {
		return fmt.Errorf("the page is too large (over 8 MB)")
	}
	if pageType != "" && !strings.EqualFold(pageType, "utf-8") {
		// OneNote writes UTF-8; anything else is read as its meta tag
		// says by the HTML parser, or as Latin-1 at worst.
		page = latin1(page)
	}
	root, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return err
	}
	files := map[string]File{}
	res, err := convert.Node(root, convert.Options{Pictures: func(src string, svg []byte) string {
		if svg != nil {
			key := fmt.Sprintf("svg:%d", len(files))
			files[key] = File{Name: "drawing.svg", Data: svg}
			return key
		}
		b, ok := parts[src]
		if !ok {
			b, ok = parts[path.Base(strings.ReplaceAll(src, "\\", "/"))]
		}
		if !ok {
			return ""
		}
		files[src] = File{Name: path.Base(strings.ReplaceAll(src, "\\", "/")), Data: b}
		return src
	}})
	if err != nil {
		return err
	}
	title := cleanTitle(res.Title, "OneNote page")
	if section == "" {
		section = General
	}
	return sink(Page{ID: newID(), Notebook: notebook, Section: section, Title: title, Doc: res.Doc, Files: files})
}

// decodePart reads one MIME part's body, undoing its transfer encoding.
func decodePart(h textproto.MIMEHeader, r io.Reader) ([]byte, error) {
	switch strings.ToLower(h.Get("Content-Transfer-Encoding")) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, &stripSpace{r: r})
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	b, err := io.ReadAll(io.LimitReader(r, MaxFile+1))
	if err != nil {
		return nil, fmt.Errorf("a part could not be decoded: %w", err)
	}
	if len(b) > MaxFile {
		return nil, fmt.Errorf("a part is too large")
	}
	return b, nil
}

// stripSpace drops line breaks and spaces from base64 text.
type stripSpace struct{ r io.Reader }

func (s *stripSpace) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	j := 0
	for _, c := range p[:n] {
		if c != '\r' && c != '\n' && c != ' ' && c != '\t' {
			p[j] = c
			j++
		}
	}
	return j, err
}

// latin1 reads bytes as Windows-1252/Latin-1 text (the old OneNote and
// Word default) into UTF-8.
func latin1(b []byte) []byte {
	var out bytes.Buffer
	for _, c := range b {
		out.WriteRune(rune(c))
	}
	return out.Bytes()
}
