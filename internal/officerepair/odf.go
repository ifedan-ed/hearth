package officerepair

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"html"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// OpenDocument packages (.odt, .ods, .odp): mimetype, stored first,
// names the kind; META-INF/manifest.xml lists every file with its type.
// Both are rebuilt from the parts present (an old manifest's types are
// kept for parts still there), the XML parts are read leniently, and a
// picture whose file is gone is removed with its frame.

var odfMimes = map[Kind]string{
	ODText:   "application/vnd.oasis.opendocument.text",
	ODSheet:  "application/vnd.oasis.opendocument.spreadsheet",
	ODSlides: "application/vnd.oasis.opendocument.presentation",
}

// odfTemplateMimes: the template forms keep their own type.
var odfTemplateMimes = map[string]string{
	"ott": "application/vnd.oasis.opendocument.text-template",
	"ots": "application/vnd.oasis.opendocument.spreadsheet-template",
	"otp": "application/vnd.oasis.opendocument.presentation-template",
}

const nsManifest = "urn:oasis:names:tc:opendocument:xmlns:manifest:1.0"

var hrefRe = regexp.MustCompile(`xlink:href="([^"]*)"`)

// repairODF runs step 2 for an OpenDocument package.
func (p *pkg) repairODF(ctx context.Context) error {
	man := p.data("META-INF/manifest.xml")
	if bytes.Contains(man, []byte("encryption-data")) {
		return ErrEncrypted
	}
	if !p.has("content.xml") {
		return ErrNoContent
	}
	if got := strings.TrimSpace(string(p.data("mimetype"))); got != p.odfMime() {
		p.changed = true
	}
	if x, ok := p.parts["meta-inf/manifest.xml"]; !ok || x.damaged || !wellFormed(x.data) {
		p.changed = true
	}
	for key, x := range p.parts {
		if x.raw != nil || !strings.HasSuffix(key, ".xml") || key == "meta-inf/manifest.xml" {
			continue
		}
		gone := map[string]bool{}
		for _, m := range hrefRe.FindAllSubmatch(x.data, -1) {
			// As the attribute reads; the part's name has its percent signs
			// resolved, or is stored with them (pkg.target).
			h := strings.TrimPrefix(html.UnescapeString(string(m[1])), "./")
			if h == "" || strings.Contains(h, ":") || strings.HasPrefix(h, "#") || strings.HasPrefix(h, "../") {
				continue // a link out of the package, or within the text
			}
			name, err := url.PathUnescape(h)
			if err != nil {
				name = h
			}
			if !p.has(h) && !p.hasDir(h) && !p.has(name) && !p.hasDir(name) {
				gone[h] = true
			}
		}
		ok := !x.damaged && wellFormed(x.data)
		if ok && len(gone) == 0 {
			continue
		}
		data := x.data
		if x.corrupt {
			data = cutBeforeBreak(cleanChars(data))
		}
		fixed, res, err := fixXML(ctx, data, fixOptions{goneHref: gone, maxDepth: p.lim.MaxDepth})
		if err == ErrNoContent && key != "content.xml" {
			p.drop(x.name)
			p.changed = true
			continue
		}
		if err != nil {
			return err
		}
		p.changed = true
		if res.dropped > 0 || res.closed > 0 || !ok {
			p.cut = true
		}
		for k, n := range res.removed {
			p.removed[k] += n
		}
		p.noteBroken(x.name, res, x.damaged)
		x.setData(fixed)
	}
	return nil
}

// hasDir says whether name is a folder of the package (an embedded
// object, "Object 1").
func (p *pkg) hasDir(name string) bool {
	prefix := strings.ToLower(strings.TrimSuffix(name, "/")) + "/"
	for key := range p.parts {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func (p *pkg) odfMime() string {
	if m, ok := odfTemplateMimes[p.ext]; ok {
		return m
	}
	return odfMimes[p.kind]
}

// writeODF writes mimetype (stored, first, as the format requires), the
// manifest, then every other part.
func (p *pkg) writeODF(zw *zip.Writer) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, p.odfMime()); err != nil {
		return err
	}
	if err := put(zw, "META-INF/manifest.xml", p.manifest()); err != nil {
		return err
	}
	for _, name := range p.order {
		key := strings.ToLower(name)
		x, ok := p.parts[key]
		if !ok || key == "mimetype" || key == "meta-inf/manifest.xml" {
			continue
		}
		if err := putPart(zw, x); err != nil {
			return err
		}
	}
	return nil
}

// manifest lists the package's files: the old manifest's types where it
// had them, else by extension.
func (p *pkg) manifest() []byte {
	old := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(cleanChars(p.data("META-INF/manifest.xml"))))
	dec.Strict = false
	for {
		tok, err := dec.RawToken()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "file-entry" {
			var fp, mt string
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "full-path":
					fp = a.Value
				case "media-type":
					mt = a.Value
				}
			}
			old[strings.ToLower(fp)] = mt
		}
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<manifest:manifest xmlns:manifest="` + nsManifest + `" manifest:version="1.3">`)
	entry := func(fp, mt string) {
		b.WriteString(`<manifest:file-entry manifest:full-path="`)
		escapeAttr(&b, fp)
		b.WriteString(`" manifest:media-type="`)
		escapeAttr(&b, mt)
		b.WriteString(`"/>`)
	}
	entry("/", p.odfMime())
	dirs := map[string]bool{}
	for _, name := range p.order {
		key := strings.ToLower(name)
		if _, ok := p.parts[key]; !ok || key == "mimetype" || strings.HasPrefix(key, "meta-inf/") {
			continue
		}
		// An embedded object's folder has an entry of its own, with the
		// object's type from the old manifest.
		if d := path.Dir(name); d != "." && !dirs[d] {
			dirs[d] = true
			if mt, ok := old[strings.ToLower(d)+"/"]; ok {
				entry(d+"/", mt)
			}
		}
		mt, ok := old[key]
		if !ok {
			ext := strings.ToLower(strings.TrimPrefix(path.Ext(key), "."))
			mt = extTypes[ext]
			if ext == "xml" {
				mt = "text/xml"
			}
		}
		entry(name, mt)
	}
	b.WriteString(`</manifest:manifest>`)
	return b.Bytes()
}
