package importer

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"hearth/internal/notes/convert"
	"hearth/internal/notes/doc"
)

// Evernote reads an Evernote export (.enex): one notebook's notes, each
// with its content in ENML (XHTML with en-media for pictures and files,
// en-todo for check boxes) and its resources as base64. The notes become
// pages of one notebook (named by the caller, as an .enex carries no
// notebook name) in its General section. Notes are read one at a time.
func Evernote(r io.Reader, notebook string, sink Sink) error {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.CharsetReader = func(label string, in io.Reader) (io.Reader, error) { return in, nil }
	pages := 0
	seen := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("not an Evernote export: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local == "en-export" {
			seen = true
			continue
		}
		if se.Name.Local != "note" {
			continue
		}
		var n enexNote
		if err := dec.DecodeElement(&n, &se); err != nil {
			return fmt.Errorf("a note could not be read: %w", err)
		}
		if pages++; pages > MaxPages {
			return fmt.Errorf("more than %d notes", MaxPages)
		}
		p, err := n.page(notebook)
		if err != nil {
			return err
		}
		if err := sink(p); err != nil {
			return err
		}
	}
	if !seen {
		return fmt.Errorf("not an Evernote export")
	}
	return nil
}

type enexNote struct {
	Title     string   `xml:"title"`
	Content   string   `xml:"content"`
	Created   string   `xml:"created"`
	Updated   string   `xml:"updated"`
	SourceURL string   `xml:"note-attributes>source-url"`
	Tags      []string `xml:"tag"`
	Resources []struct {
		Data struct {
			Encoding string `xml:"encoding,attr"`
			Value    string `xml:",chardata"`
		} `xml:"data"`
		Mime        string `xml:"mime"`
		FileName    string `xml:"resource-attributes>file-name"`
		Recognition string `xml:"recognition"`
	} `xml:"resource"`
}

var objIDRe = regexp.MustCompile(`objID="([0-9a-fA-F]{32})"`)

func (n enexNote) page(notebook string) (Page, error) {
	p := Page{ID: newID(), Notebook: notebook, Section: General, Title: cleanTitle(n.Title, "Untitled"), Source: n.SourceURL,
		Created: enexTime(n.Created), Files: map[string]File{}, Extra: doc.TagLines(n.Tags)}
	if len(n.Content) > MaxPage {
		return p.tooLarge(), nil
	}
	// Resources by the MD5 of their content, which en-media names.
	byHash := map[string]File{}
	mimes := map[string]string{}
	var order []string
	for i, r := range n.Resources {
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(r.Data.Value), ""))
		if err != nil {
			continue
		}
		sum := md5.Sum(b)
		h := hex.EncodeToString(sum[:])
		name := r.FileName
		if name == "" {
			name = fmt.Sprintf("attachment-%d%s", i+1, extOf(r.Mime))
		}
		f := File{Name: name, Data: b}
		byHash[h] = f
		mimes[h] = r.Mime
		order = append(order, h)
		// Some exports name a resource by its recognition id instead.
		if m := objIDRe.FindStringSubmatch(r.Recognition); m != nil {
			byHash[strings.ToLower(m[1])] = f
			mimes[strings.ToLower(m[1])] = r.Mime
		}
	}
	root, err := html.Parse(strings.NewReader(n.Content))
	if err != nil {
		return p, err
	}
	enml(root, &enmlFiles{byHash: byHash, mimes: mimes, order: order, used: map[string]bool{}})
	res, err := convert.Node(root, convert.Options{Pictures: func(src string, svg []byte) string {
		if strings.HasPrefix(src, "res:") {
			return src
		}
		return ""
	}})
	if err != nil {
		return p, err
	}
	p.Doc = res.Doc
	rewrite(p.Doc, func(src string) (string, bool) {
		h, ok := strings.CutPrefix(src, "res:")
		if !ok {
			return "", false
		}
		if f, ok := byHash[h]; ok {
			p.Files[src] = f
			return src, true
		}
		return "", false
	})
	return p, nil
}

// enml turns ENML's own elements into plain HTML: en-media into a picture
// or a link to the file (res:<hash>), en-todo into a check mark, en-crypt
// (encrypted text, which only Evernote can open) into a note saying so.
func enml(n *html.Node, ef *enmlFiles) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Type == html.ElementNode && strings.HasPrefix(c.Data, "en-") && c.Data != "en-note" && c.Data != "en-crypt" {
			// The HTML parser does not know ENML's empty elements
			// (<en-media/>), so what follows one lands inside it: lift
			// it out before the element is replaced.
			for k := c.FirstChild; k != nil; {
				kn := k.NextSibling
				c.RemoveChild(k)
				n.InsertBefore(k, next)
				k = kn
			}
			next = c.NextSibling
		}
		if c.Type == html.ElementNode {
			switch c.Data {
			case "en-media":
				h := ef.find(strings.ToLower(attrOf(c, "hash")))
				files := ef.byHash
				typ := attrOf(c, "type")
				if typ == "" {
					typ = ef.mimes[h]
				}
				var repl *html.Node
				if strings.HasPrefix(typ, "image/") {
					repl = &html.Node{Type: html.ElementNode, Data: "img", DataAtom: atom.Img, Attr: []html.Attribute{{Key: "src", Val: "res:" + h}, {Key: "alt", Val: files[h].Name}}}
				} else {
					repl = &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
					a := &html.Node{Type: html.ElementNode, Data: "a", DataAtom: atom.A, Attr: []html.Attribute{{Key: "href", Val: "res:" + h}}}
					a.AppendChild(&html.Node{Type: html.TextNode, Data: cleanTitle(files[h].Name, "attachment")})
					repl.AppendChild(a)
				}
				n.InsertBefore(repl, c)
				n.RemoveChild(c)
			case "en-todo":
				mark := "☐ "
				if attrOf(c, "checked") == "true" {
					mark = "☑ "
				}
				n.InsertBefore(&html.Node{Type: html.TextNode, Data: mark}, c)
				n.RemoveChild(c)
			case "en-crypt":
				n.InsertBefore(&html.Node{Type: html.TextNode, Data: "[Encrypted in Evernote: not imported]"}, c)
				n.RemoveChild(c)
			default:
				enml(c, ef)
			}
		}
		c = next
	}
}

// enmlFiles are a note's resources as en-media finds them.
type enmlFiles struct {
	byHash map[string]File
	mimes  map[string]string
	order  []string
	used   map[string]bool
}

// find is the resource an en-media names. Some exports' hashes match no
// resource's content; those take the next resource not yet used, in
// order, as Evernote lists them in the same order as the note shows them.
func (ef *enmlFiles) find(h string) string {
	if _, ok := ef.byHash[h]; ok {
		ef.used[h] = true
		return h
	}
	for _, o := range ef.order {
		if !ef.used[o] {
			ef.used[o] = true
			ef.byHash[h], ef.mimes[h] = ef.byHash[o], ef.mimes[o]
			return h
		}
	}
	return h
}

func attrOf(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func enexTime(s string) time.Time {
	t, err := time.Parse("20060102T150405Z", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

// extOf is a file extension for a media type.
func extOf(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "application/pdf":
		return ".pdf"
	case "audio/mpeg":
		return ".mp3"
	}
	return ""
}
