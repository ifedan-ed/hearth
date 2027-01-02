package officerepair

import (
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"sort"
	"strings"
)

// [Content_Types].xml, rebuilt from the parts present.
//
// Each XML part's type comes, in order, from what points at it (a
// relationship's type says what the part is, which is how a damaged
// "wrong content type" is put right), then from the original file's
// override when that part is still there, then from the extension's
// default. The main part's type follows the file's form: a .docm keeps
// its macros' type and a .dotx stays a template.

const (
	ctWML = "application/vnd.openxmlformats-officedocument.wordprocessingml."
	ctSML = "application/vnd.openxmlformats-officedocument.spreadsheetml."
	ctPML = "application/vnd.openxmlformats-officedocument.presentationml."
	ctDML = "application/vnd.openxmlformats-officedocument."
)

// mainTypes is the main part's content type by extension.
var mainTypes = map[string]string{
	"docx": ctWML + "document.main+xml",
	"docm": "application/vnd.ms-word.document.macroEnabled.main+xml",
	"dotx": ctWML + "template.main+xml",
	"dotm": "application/vnd.ms-word.template.macroEnabledTemplate.main+xml",
	"xlsx": ctSML + "sheet.main+xml",
	"xlsm": "application/vnd.ms-excel.sheet.macroEnabled.main+xml",
	"xltx": ctSML + "template.main+xml",
	"xltm": "application/vnd.ms-excel.template.macroEnabled.main+xml",
	"pptx": ctPML + "presentation.main+xml",
	"pptm": "application/vnd.ms-powerpoint.presentation.macroEnabled.main+xml",
	"potx": ctPML + "template.main+xml",
	"potm": "application/vnd.ms-powerpoint.template.macroEnabled.main+xml",
	"ppsx": ctPML + "slideshow.main+xml",
	"ppsm": "application/vnd.ms-powerpoint.slideshow.macroEnabled.main+xml",
}

// relTypes is a part's content type from the relationship that points at
// it; a relationship whose part's type depends on the kind (styles,
// comments) is keyed "kind:name".
var relTypes = map[string]string{
	"core-properties":     "application/vnd.openxmlformats-package.core-properties+xml",
	"extended-properties": ctDML + "extended-properties+xml",
	"custom-properties":   ctDML + "custom-properties+xml",
	"theme":               ctDML + "theme+xml",
	"themeOverride":       ctDML + "themeOverride+xml",
	"chart":               ctDML + "drawingml.chart+xml",
	"chartUserShapes":     ctDML + "drawingml.chartshapes+xml",
	"diagramData":         ctDML + "drawingml.diagramData+xml",
	"diagramLayout":       ctDML + "drawingml.diagramLayout+xml",
	"diagramQuickStyle":   ctDML + "drawingml.diagramStyle+xml",
	"diagramColors":       ctDML + "drawingml.diagramColors+xml",
	"customXmlProps":      ctDML + "customXmlProperties+xml",

	"document:styles":           ctWML + "styles+xml",
	"document:settings":         ctWML + "settings+xml",
	"document:numbering":        ctWML + "numbering+xml",
	"document:fontTable":        ctWML + "fontTable+xml",
	"document:webSettings":      ctWML + "webSettings+xml",
	"document:footnotes":        ctWML + "footnotes+xml",
	"document:endnotes":         ctWML + "endnotes+xml",
	"document:comments":         ctWML + "comments+xml",
	"document:header":           ctWML + "header+xml",
	"document:footer":           ctWML + "footer+xml",
	"document:glossaryDocument": ctWML + "document.glossary+xml",

	"spreadsheet:styles":               ctSML + "styles+xml",
	"spreadsheet:worksheet":            ctSML + "worksheet+xml",
	"spreadsheet:chartsheet":           ctSML + "chartsheet+xml",
	"spreadsheet:sharedStrings":        ctSML + "sharedStrings+xml",
	"spreadsheet:calcChain":            ctSML + "calcChain+xml",
	"spreadsheet:comments":             ctSML + "comments+xml",
	"spreadsheet:table":                ctSML + "table+xml",
	"spreadsheet:drawing":              ctDML + "drawing+xml",
	"spreadsheet:pivotTable":           ctSML + "pivotTable+xml",
	"spreadsheet:pivotCacheDefinition": ctSML + "pivotCacheDefinition+xml",
	"spreadsheet:pivotCacheRecords":    ctSML + "pivotCacheRecords+xml",
	"spreadsheet:externalLink":         ctSML + "externalLink+xml",
	"spreadsheet:connections":          ctSML + "connections+xml",
	"spreadsheet:queryTable":           ctSML + "queryTable+xml",

	"presentation:slide":          ctPML + "slide+xml",
	"presentation:slideLayout":    ctPML + "slideLayout+xml",
	"presentation:slideMaster":    ctPML + "slideMaster+xml",
	"presentation:notesSlide":     ctPML + "notesSlide+xml",
	"presentation:notesMaster":    ctPML + "notesMaster+xml",
	"presentation:handoutMaster":  ctPML + "handoutMaster+xml",
	"presentation:presProps":      ctPML + "presProps+xml",
	"presentation:viewProps":      ctPML + "viewProps+xml",
	"presentation:tableStyles":    ctPML + "tableStyles+xml",
	"presentation:commentAuthors": ctPML + "commentAuthors+xml",
	"presentation:comments":       ctPML + "comments+xml",
}

// extTypes are the defaults by extension for binary parts.
var extTypes = map[string]string{
	"rels": "application/vnd.openxmlformats-package.relationships+xml",
	"xml":  "application/xml",
	"png":  "image/png", "jpeg": "image/jpeg", "jpg": "image/jpeg", "jpe": "image/jpeg", "gif": "image/gif",
	"bmp": "image/bmp", "tif": "image/tiff", "tiff": "image/tiff", "emf": "image/x-emf", "wmf": "image/x-wmf",
	"svg": "image/svg+xml", "wdp": "image/vnd.ms-photo", "jfif": "image/jpeg", "ico": "image/x-icon", "webp": "image/webp",
	"vml":  "application/vnd.openxmlformats-officedocument.vmlDrawing",
	"bin":  "application/vnd.openxmlformats-officedocument.oleObject",
	"xlsx": ctSML + "sheet", "docx": ctWML + "document", "pptx": ctPML + "presentation",
	"wav": "audio/wav", "mp3": "audio/mpeg", "m4a": "audio/mp4", "mp4": "video/mp4", "mov": "video/quicktime",
	"wmv": "video/x-ms-wmv", "avi": "video/x-msvideo", "odttf": "application/vnd.openxmlformats-officedocument.obfuscatedFont",
	"fntdata": "application/x-fontdata", "ttf": "application/x-font-ttf", "txt": "text/plain",
}

// vbaType is a macro project's type (a .bin named vbaProject).
const vbaType = "application/vnd.ms-office.vbaProject"

// oldTypes reads the original [Content_Types].xml, as much as reads.
func oldTypes(data []byte) (defaults, overrides map[string]string) {
	defaults, overrides = map[string]string{}, map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(cleanChars(data)))
	dec.Strict = false
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		tok, err := dec.RawToken()
		if err != nil {
			return
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		var a = map[string]string{}
		for _, at := range se.Attr {
			a[at.Name.Local] = at.Value
		}
		switch se.Name.Local {
		case "Default":
			if a["Extension"] != "" && a["ContentType"] != "" {
				defaults[strings.ToLower(a["Extension"])] = a["ContentType"]
			}
		case "Override":
			if a["PartName"] != "" && a["ContentType"] != "" {
				overrides[strings.ToLower(strings.TrimPrefix(a["PartName"], "/"))] = a["ContentType"]
			}
		}
	}
}

// contentTypes writes [Content_Types].xml for the package as it now is.
func (p *pkg) contentTypes() []byte {
	oldDef, oldOver := oldTypes(p.data("[Content_Types].xml"))
	if x, ok := p.parts["[content_types].xml"]; !ok || x.damaged || !wellFormed(x.data) {
		p.changed = true
	}
	// What points at each part says what it is.
	byRel := map[string]string{}
	for src, rs := range p.rels {
		for _, r := range rs {
			if r.External {
				continue
			}
			t := strings.ToLower(p.target(p.partName(src), r.Target))
			name := path.Base(r.Type)
			if ct, ok := relTypes[string(p.kind)+":"+name]; ok {
				byRel[t] = ct
			} else if ct, ok := relTypes[name]; ok {
				byRel[t] = ct
			}
		}
	}
	byRel[strings.ToLower(p.main)] = mainTypes[p.ext]
	// Macros are known by their name: what the original said of them may
	// have been the default for every .bin.
	byRel[strings.ToLower(path.Dir(p.main)+"/vbaProject.bin")] = vbaType

	defaults := map[string]string{"rels": extTypes["rels"], "xml": extTypes["xml"]}
	overrides := map[string]string{}
	for key, x := range p.parts {
		if key == "[content_types].xml" || strings.HasSuffix(key, ".rels") {
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(key), "."))
		if ct, ok := byRel[key]; ok {
			// The type the original gave this part, if different, was
			// wrong (or missing): that is a repair.
			if was, ok := oldOver[key]; ok && was != ct || !ok && oldDef[ext] != ct {
				p.changed = true
			}
			if ct != defaults[ext] {
				overrides[x.name] = ct
			}
			continue
		}
		if ct, ok := oldOver[key]; ok && ct != defaults[ext] && !strings.Contains(ct, "main+xml") {
			overrides[x.name] = ct
			continue
		}
		if _, ok := defaults[ext]; ok || ext == "" {
			if ext == "" {
				overrides[x.name] = "application/octet-stream"
			}
			continue
		}
		switch {
		case ext == "bin" && oldDef[ext] != "":
			// Printer settings, an embedded object: only the original
			// knows.
			defaults[ext] = oldDef[ext]
		case extTypes[ext] != "":
			defaults[ext] = extTypes[ext]
		case oldDef[ext] != "":
			defaults[ext] = oldDef[ext]
		default:
			defaults[ext] = "application/octet-stream"
		}
	}

	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
	b.WriteString(`<Types xmlns="` + ctNS + `">`)
	for _, ext := range sortedKeys(defaults) {
		b.WriteString(`<Default Extension="`)
		escapeAttr(&b, ext)
		b.WriteString(`" ContentType="`)
		escapeAttr(&b, defaults[ext])
		b.WriteString(`"/>`)
	}
	for _, name := range sortedKeys(overrides) {
		b.WriteString(`<Override PartName="/`)
		escapeAttr(&b, name)
		b.WriteString(`" ContentType="`)
		escapeAttr(&b, overrides[name])
		b.WriteString(`"/>`)
	}
	b.WriteString(`</Types>`)
	return b.Bytes()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
