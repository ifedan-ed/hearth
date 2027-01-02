package officerepair

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Step 2, across the package: the parts and how they point at each other.
//
// An OOXML package (Open Packaging Conventions) has [Content_Types].xml,
// which says what every part is, and relationship parts (_rels/*.rels),
// which say which part points at which. Programs refuse a package when
// either is missing, unreadable or names a part that is not there. Both
// are rebuilt here from what the package really holds, keeping what the
// originals said wherever it still agrees with the parts.
//
// An OpenDocument package has the same idea in mimetype and
// META-INF/manifest.xml, rebuilt the same way.

// extKinds maps an extension to its kind.
var extKinds = map[string]Kind{
	"docx": Word, "docm": Word, "dotx": Word, "dotm": Word,
	"xlsx": Excel, "xlsm": Excel, "xltx": Excel, "xltm": Excel,
	"pptx": PowerPoint, "pptm": PowerPoint, "potx": PowerPoint, "potm": PowerPoint, "ppsx": PowerPoint, "ppsm": PowerPoint,
	"odt": ODText, "ott": ODText, "ods": ODSheet, "ots": ODSheet, "odp": ODSlides, "otp": ODSlides,
}

// kindMain is each OOXML kind's usual main part, and the default
// extension of every kind.
var (
	kindMain = map[Kind]string{Word: "word/document.xml", Excel: "xl/workbook.xml", PowerPoint: "ppt/presentation.xml"}
	kindExt  = map[Kind]string{Word: "docx", Excel: "xlsx", PowerPoint: "pptx", ODText: "odt", ODSheet: "ods", ODSlides: "odp"}
)

// Relationship types (transitional; strict ones are mapped to these).
const (
	relBase      = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	relOfficeDoc = relBase + "officeDocument"
	relCore      = "http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties"
	relApp       = relBase + "extended-properties"
	relPkg       = "http://schemas.openxmlformats.org/package/2006/relationships"
	ctNS         = "http://schemas.openxmlformats.org/package/2006/content-types"
)

// rel is one relationship.
type rel struct {
	ID, Type, Target string
	External         bool
}

// pkg is a package being repaired.
type pkg struct {
	kind  Kind
	ext   string
	odf   bool
	main  string
	lim   Limits
	parts map[string]*part // by lower-cased name
	order []string         // names as found, for a stable output
	rels  map[string][]rel // by source part ("" the package)

	// changed: anything had to be repaired; cut: XML was cut into
	// (fragments dropped or elements closed early).
	changed, cut bool
	// Losses for the report.
	removed   map[string]int // pictures, charts... with missing targets
	lostParts map[string]int // whole parts gone, by what they were
	broken    []string       // "part of a table could not be read"
}

func newPackage(parts []*part, name string, lim Limits) (*pkg, error) {
	p := &pkg{lim: lim, parts: map[string]*part{}, rels: map[string][]rel{}, removed: map[string]int{}, lostParts: map[string]int{}}
	for _, x := range parts {
		p.parts[strings.ToLower(x.name)] = x
		p.order = append(p.order, x.name)
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	byName := extKinds[ext]
	switch {
	case p.has("mimetype") || p.has("content.xml") || p.has("META-INF/manifest.xml"):
		p.odf = true
		p.kind = odfKind(p.data("mimetype"), byName)
	default:
		p.kind, p.main = p.findMain(byName)
	}
	if p.kind == "" {
		return nil, ErrNotOffice
	}
	p.ext = kindExt[p.kind]
	if extKinds[ext] == p.kind {
		p.ext = ext
	}
	return p, nil
}

// odfKind reads an OpenDocument kind from its mimetype part, else from
// the name.
func odfKind(mime []byte, byName Kind) Kind {
	m := string(bytes.TrimSpace(mime))
	switch {
	case strings.HasPrefix(m, "application/vnd.oasis.opendocument.text"):
		return ODText
	case strings.HasPrefix(m, "application/vnd.oasis.opendocument.spreadsheet"):
		return ODSheet
	case strings.HasPrefix(m, "application/vnd.oasis.opendocument.presentation"):
		return ODSlides
	}
	switch byName {
	case ODText, ODSheet, ODSlides:
		return byName
	}
	return ODText
}

// findMain finds the main part: where the package relationships say, or
// the usual name, or, last, the kind the file's name gives.
func (p *pkg) findMain(byName Kind) (Kind, string) {
	if d := p.data("_rels/.rels"); d != nil {
		for _, r := range parseRels(d) {
			if strings.HasSuffix(r.Type, "/officeDocument") && !r.External {
				t := p.target("", r.Target)
				for k, m := range kindMain {
					if p.has(t) && strings.HasPrefix(t, path.Dir(m)+"/") {
						return k, p.parts[strings.ToLower(t)].name
					}
				}
			}
		}
	}
	for _, k := range []Kind{Word, Excel, PowerPoint} {
		if p.has(kindMain[k]) {
			return k, kindMain[k]
		}
	}
	// The main part is gone but sheets or slides are there (a zip cut
	// short where the program wrote the main part last): a plain one is
	// made, listing them in number order.
	if m := p.rebuildMain(); m != "" {
		return mainKind(m), m
	}
	return "", ""
}

// mainKind is the kind of a rebuilt main part.
func mainKind(main string) Kind {
	if strings.HasPrefix(main, "xl/") {
		return Excel
	}
	return PowerPoint
}

// rebuildMain writes a minimal workbook or presentation part naming the
// sheets or slides present, and returns its name ("" when there are
// none). Sheet names, slide size and the like are lost and said so.
func (p *pkg) rebuildMain() string {
	var b strings.Builder
	if sheets := p.numbered("xl/worksheets/sheet"); len(sheets) > 0 {
		b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
		b.WriteString(`<workbook xmlns="` + nsS + `" xmlns:r="` + nsRel + `"><sheets>`)
		for i := range sheets {
			n := strconv.Itoa(i + 1)
			b.WriteString(`<sheet name="Sheet` + n + `" sheetId="` + n + `" r:id="rIdS` + n + `"/>`)
		}
		b.WriteString(`</sheets></workbook>`)
		p.addMain("xl/workbook.xml", b.String())
		return "xl/workbook.xml"
	}
	if slides := p.numbered("ppt/slides/slide"); len(slides) > 0 {
		b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
		b.WriteString(`<p:presentation xmlns:p="` + nsP + `" xmlns:r="` + nsRel + `" xmlns:a="` + nsA + `">`)
		if masters := p.numbered("ppt/slideMasters/slideMaster"); len(masters) > 0 {
			b.WriteString(`<p:sldMasterIdLst>`)
			for i := range masters {
				b.WriteString(`<p:sldMasterId id="` + strconv.Itoa(2147483648+i) + `" r:id="rIdM` + strconv.Itoa(i+1) + `"/>`)
			}
			b.WriteString(`</p:sldMasterIdLst>`)
		}
		b.WriteString(`<p:sldIdLst>`)
		for i := range slides {
			b.WriteString(`<p:sldId id="` + strconv.Itoa(256+i) + `" r:id="rIdP` + strconv.Itoa(i+1) + `"/>`)
		}
		b.WriteString(`</p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`)
		p.addMain("ppt/presentation.xml", b.String())
		return "ppt/presentation.xml"
	}
	return ""
}

// addMain adds a rebuilt main part; its relationships are made by
// rebuildMainRels, and the report says the main part was rebuilt.
func (p *pkg) addMain(name, xml string) {
	p.parts[strings.ToLower(name)] = &part{name: name, data: []byte(xml)}
	p.order = append(p.order, name)
	p.changed = true
	p.lostParts["main"]++
}

func (p *pkg) has(name string) bool { _, ok := p.parts[strings.ToLower(name)]; return ok }

// data is a part's bytes (nil when absent or kept raw).
func (p *pkg) data(name string) []byte {
	if x, ok := p.parts[strings.ToLower(name)]; ok {
		return x.data
	}
	return nil
}

func (p *pkg) drop(name string) {
	delete(p.parts, strings.ToLower(name))
}

// repair runs step 2.
func (p *pkg) repair(ctx context.Context) error {
	if p.odf {
		return p.repairODF(ctx)
	}
	if !p.has(p.main) {
		return ErrNoContent
	}
	// The relationships first, so a broken part is read once, with its
	// dangling references removed in the same pass. A part left with
	// nothing is dropped; what pointed at it is then checked again.
	p.readRels()
	p.ensureRequired()
	gone := p.checkTargets()
	done, dropped, err := p.fixBroken(ctx, gone)
	if err != nil {
		return err
	}
	if dropped {
		for src, ids := range p.checkTargets() {
			if gone[src] == nil {
				gone[src] = map[string]bool{}
			}
			for id := range ids {
				gone[src][id] = true
			}
			delete(done, src) // read again for the newly dangling ids
		}
	}
	return p.fixRefs(ctx, gone, done)
}

// readRels reads every relationship part, leniently; a source part that
// is gone takes its relationships with it.
func (p *pkg) readRels() {
	for key, x := range p.parts {
		if !strings.HasSuffix(key, ".rels") {
			continue
		}
		src := relsSource(x.name)
		if src != "" && !p.has(src) {
			p.drop(x.name)
			continue
		}
		if x.damaged || !wellFormed(x.data) {
			p.changed = true
		}
		p.rels[strings.ToLower(src)] = parseRels(x.data)
	}
}

// relsSource is the part a relationship part belongs to
// ("word/_rels/document.xml.rels" belongs to "word/document.xml"; "" the
// package).
func relsSource(name string) string {
	dir, file := path.Split(name)
	dir = strings.TrimSuffix(dir, "/")
	if path.Base(dir) != "_rels" {
		return "\x00" // not a relationship part's place: never a source
	}
	parent := path.Dir(dir)
	if parent == "." {
		parent = ""
	}
	src := strings.TrimSuffix(file, ".rels")
	if src == "" {
		return ""
	}
	return path.Join(parent, src)
}

// relsName is the relationship part of src.
func relsName(src string) string {
	if src == "" {
		return "_rels/.rels"
	}
	dir, file := path.Split(src)
	return dir + "_rels/" + file + ".rels"
}

// parseRels reads relationships from data, as many as read.
func parseRels(data []byte) []rel {
	data = cleanChars(data)
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var out []rel
	seen := map[string]bool{}
	for {
		tok, err := dec.RawToken()
		if err != nil {
			return out
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			continue
		}
		var r rel
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "Id":
				r.ID = a.Value
			case "Type":
				r.Type = strictType(a.Value)
			case "Target":
				r.Target = a.Value
			case "TargetMode":
				r.External = a.Value == "External"
			}
		}
		if r.ID == "" || r.Type == "" || r.Target == "" || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		out = append(out, r)
	}
}

// strictType maps a Strict OOXML relationship type to its transitional
// name, which every program reads.
func strictType(t string) string {
	const strict = "http://purl.oclc.org/ooxml/officeDocument/relationships/"
	if strings.HasPrefix(t, strict) {
		return relBase + strings.TrimPrefix(t, strict)
	}
	return t
}

// resolveTarget is a relationship target as a part name, relative to the
// source part's folder.
func resolveTarget(src, target string) string {
	if u, err := url.PathUnescape(target); err == nil {
		target = u
	}
	return joinTarget(src, target)
}

// target is resolveTarget, or the name as the target writes it when only
// that one is there: some programs store a part under its escaped name.
func (p *pkg) target(src, target string) string {
	t := resolveTarget(src, target)
	if !p.has(t) {
		if raw := joinTarget(src, target); p.has(raw) {
			return raw
		}
	}
	return t
}

// joinTarget is a target, unescaped or not, as a part name.
func joinTarget(src, target string) string {
	if i := strings.IndexAny(target, "#?"); i >= 0 {
		target = target[:i]
	}
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(path.Clean(target), "/")
	}
	return strings.TrimPrefix(path.Join(path.Dir("/"+src), target), "/")
}

// ensureRequired puts back the relationships a program cannot open the
// package without, when their part is there but the relationship is
// gone: the package's to the main part (and the properties), and, in a
// presentation, the main part's to its slides and masters, each slide's
// to a layout, each layout's to a master, each master's to a theme.
func (p *pkg) ensureRequired() {
	p.need("", relOfficeDoc, p.main)
	p.need("", relCore, "docProps/core.xml")
	p.need("", relApp, "docProps/app.xml")
	mainKey := strings.ToLower(p.main)
	if _, ok := p.rels[mainKey]; !ok || p.lostParts["main"] > 0 {
		// Lost, or of the main part that was: one made anew (rebuildMain)
		// names ids of its own.
		p.rebuildMainRels()
	}
	if p.kind != PowerPoint {
		return
	}
	layouts := p.numbered("ppt/slideLayouts/slideLayout")
	masters := p.numbered("ppt/slideMasters/slideMaster")
	for _, s := range p.numbered("ppt/slides/slide") {
		if len(layouts) > 0 {
			p.needType(s, relBase+"slideLayout", layouts[0])
		}
	}
	for _, l := range layouts {
		if len(masters) > 0 {
			p.needType(l, relBase+"slideMaster", masters[0])
		}
	}
	for _, m := range masters {
		if p.has("ppt/theme/theme1.xml") {
			p.needType(m, relBase+"theme", "ppt/theme/theme1.xml")
		}
	}
}

// need adds a relationship of type typ from src to target when target is
// there and src has none of that type pointing at it.
func (p *pkg) need(src, typ, target string) {
	if !p.has(target) {
		return
	}
	key := strings.ToLower(src)
	for _, r := range p.rels[key] {
		if sameType(r.Type, typ) && strings.EqualFold(p.target(src, r.Target), target) {
			return
		}
	}
	p.addRel(src, typ, target)
}

// sameType compares relationship types as Office reads them: without
// regard to case, and with the core properties under either namespace
// (LibreOffice writes ".../officedocument/2006/relationships/metadata/
// core-properties").
func sameType(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	const core = "/metadata/core-properties"
	return strings.HasSuffix(a, core) && strings.HasSuffix(b, core)
}

// needType adds a relationship of type typ from src to target when src
// has no relationship of that type at all.
func (p *pkg) needType(src, typ, target string) {
	for _, r := range p.rels[strings.ToLower(src)] {
		if sameType(r.Type, typ) {
			return
		}
	}
	p.addRel(src, typ, target)
}

// addRel adds one relationship with a fresh id.
func (p *pkg) addRel(src, typ, target string) string {
	key := strings.ToLower(src)
	used := map[string]bool{}
	for _, r := range p.rels[key] {
		used[r.ID] = true
	}
	id := ""
	for i := 1; ; i++ {
		id = "rIdR" + strconv.Itoa(i)
		if !used[id] {
			break
		}
	}
	p.rels[key] = append(p.rels[key], rel{ID: id, Type: typ, Target: relTarget(src, target)})
	p.changed = true
	return id
}

// relTarget writes target relative to src's folder, as programs do.
func relTarget(src, target string) string {
	dir := path.Dir(src)
	if src == "" || dir == "." {
		return target
	}
	if strings.HasPrefix(target, dir+"/") {
		return strings.TrimPrefix(target, dir+"/")
	}
	return "/" + target
}

// numbered lists the parts named prefix<N>.xml, in order of N.
func (p *pkg) numbered(prefix string) []string {
	type n struct {
		name string
		i    int
	}
	var out []n
	lp := strings.ToLower(prefix)
	for key, x := range p.parts {
		if !strings.HasPrefix(key, lp) || !strings.HasSuffix(key, ".xml") {
			continue
		}
		i, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(key, lp), ".xml"))
		if err == nil {
			out = append(out, n{x.name, i})
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].i < out[b].i })
	names := make([]string, len(out))
	for i, x := range out {
		names[i] = x.name
	}
	return names
}

// idRefs finds the relationship ids the main part names on the given
// elements, in document order (the sheets of a workbook, the slides of a
// presentation).
var idRefs = regexp.MustCompile(`<(?:\w+:)?(sheet|sldId|sldMasterId|notesMasterId|handoutMasterId)\b[^>]*?\br:id="([^"]+)"`)

// rebuildMainRels makes the main part's relationships again when they
// are lost: the parts with fixed names are found by name, and the sheets
// and slides the main part lists are matched to sheet and slide parts in
// number order (how every program numbers them when it saves).
func (p *pkg) rebuildMainRels() {
	key := strings.ToLower(p.main)
	p.rels[key] = nil
	p.changed = true
	dir := path.Dir(p.main)
	fixed := map[Kind][][2]string{
		Word: {{"styles", "styles.xml"}, {"settings", "settings.xml"}, {"numbering", "numbering.xml"}, {"fontTable", "fontTable.xml"},
			{"webSettings", "webSettings.xml"}, {"theme", "theme/theme1.xml"}, {"footnotes", "footnotes.xml"}, {"endnotes", "endnotes.xml"},
			{"comments", "comments.xml"}},
		Excel:      {{"styles", "styles.xml"}, {"sharedStrings", "sharedStrings.xml"}, {"theme", "theme/theme1.xml"}},
		PowerPoint: {{"presProps", "presProps.xml"}, {"viewProps", "viewProps.xml"}, {"tableStyles", "tableStyles.xml"}, {"theme", "theme/theme1.xml"}},
	}
	for _, f := range fixed[p.kind] {
		if p.has(dir + "/" + f[1]) {
			p.rels[key] = append(p.rels[key], rel{ID: "rIdR" + f[0], Type: relBase + f[0], Target: f[1]})
		}
	}
	lists := map[string][]string{
		"sheet":           p.numbered(dir + "/worksheets/sheet"),
		"sldId":           p.numbered(dir + "/slides/slide"),
		"sldMasterId":     p.numbered(dir + "/slideMasters/slideMaster"),
		"notesMasterId":   p.numbered(dir + "/notesMasters/notesMaster"),
		"handoutMasterId": p.numbered(dir + "/handoutMasters/handoutMaster"),
	}
	types := map[string]string{"sheet": "worksheet", "sldId": "slide", "sldMasterId": "slideMaster", "notesMasterId": "notesMaster", "handoutMasterId": "handoutMaster"}
	if p.kind == Word {
		// A document lists no sheets or slides: no need to search it.
		return
	}
	next := map[string]int{}
	for _, m := range idRefs.FindAllSubmatch(p.data(p.main), -1) {
		el, id := string(m[1]), string(m[2])
		i := next[el]
		if i >= len(lists[el]) {
			continue // more listed than there are parts: the reference goes
		}
		next[el]++
		p.rels[key] = append(p.rels[key], rel{ID: id, Type: relBase + types[el], Target: relTarget(p.main, lists[el][i])})
	}
}

// checkTargets drops relationships whose part is missing, and returns,
// per source part, the ids that now lead nowhere.
func (p *pkg) checkTargets() map[string]map[string]bool {
	gone := map[string]map[string]bool{}
	for src, rs := range p.rels {
		kept := rs[:0]
		for _, r := range rs {
			// "#Sheet2!A1" is a place in the document itself, no part.
			if r.External || strings.HasPrefix(r.Target, "#") || p.has(p.target(p.partName(src), r.Target)) {
				kept = append(kept, r)
				continue
			}
			if gone[src] == nil {
				gone[src] = map[string]bool{}
			}
			gone[src][r.ID] = true
			p.changed = true
			if what := partKind(r.Type); what != "" {
				p.lostParts[what]++
			}
		}
		p.rels[src] = kept
	}
	return gone
}

// partName is the stored name of the part with lower-cased key.
func (p *pkg) partName(key string) string {
	if x, ok := p.parts[key]; ok {
		return x.name
	}
	return key
}

// partKind names a lost part that is not one of the things counted where
// it was used (pictures and charts are counted in the XML that shows
// them), in the report's words.
func partKind(typ string) string {
	switch path.Base(typ) {
	case "styles":
		return "styles"
	case "numbering":
		return "list numbering"
	case "footnotes", "endnotes":
		return "notes"
	case "comments":
		return "comments"
	case "sharedStrings":
		return "text in cells"
	case "theme":
		return "theme"
	}
	return ""
}

// fixBroken rewrites the XML parts that are damaged or do not read
// (pass 1). A part with nothing left is dropped, unless it is the main
// part, without which there is nothing to repair.
func (p *pkg) fixBroken(ctx context.Context, gone map[string]map[string]bool) (done map[string]bool, dropped bool, err error) {
	done = map[string]bool{}
	for key, x := range p.parts {
		if x.raw != nil || !textual(x.name) || key == "mimetype" || strings.HasSuffix(key, ".rels") || key == "[content_types].xml" || key == "meta-inf/manifest.xml" {
			continue
		}
		if !x.damaged && wellFormed(x.data) {
			continue
		}
		data := x.data
		if x.corrupt {
			data = cutBeforeBreak(cleanChars(data))
		}
		fixed, res, err := fixXML(ctx, data, fixOptions{gone: p.refsGone(key, x.data, gone), maxDepth: p.lim.MaxDepth})
		p.changed, p.cut = true, true
		if err == ErrNoContent && key != strings.ToLower(p.main) && key != "content.xml" {
			p.drop(x.name)
			dropped = true
			continue
		}
		if err != nil {
			return nil, false, err
		}
		for k, n := range res.removed {
			p.removed[k] += n
		}
		p.noteBroken(x.name, res, x.damaged)
		x.setData(fixed)
		done[key] = true
	}
	return done, dropped, nil
}

// refsGone is the test for a part's dangling references: every id its
// relationships no longer have, when they were lost or broken; else the
// ids whose targets are missing; nil when nothing dangles.
func (p *pkg) refsGone(key string, data []byte, gone map[string]map[string]bool) func(string) bool {
	if p.relsChanged(key, data) {
		valid := map[string]bool{}
		for _, r := range p.rels[key] {
			valid[r.ID] = true
		}
		return func(id string) bool { return !valid[id] }
	}
	if g := gone[key]; len(g) > 0 {
		return func(id string) bool { return g[id] }
	}
	return nil
}

// fixRefs removes, from each part, the references that lead nowhere
// (pass 2): to targets found missing, or, where the part's relationships
// were lost or broken, to any id they no longer have.
func (p *pkg) fixRefs(ctx context.Context, gone map[string]map[string]bool, done map[string]bool) error {
	for key, x := range p.parts {
		if done[key] || x.raw != nil || !textual(x.name) || strings.HasSuffix(key, ".rels") || key == "[content_types].xml" {
			continue
		}
		isGone := p.refsGone(key, x.data, gone)
		if isGone == nil {
			continue
		}
		fixed, res, err := fixXML(ctx, x.data, fixOptions{gone: isGone, maxDepth: p.lim.MaxDepth})
		if err != nil {
			return err
		}
		if len(res.removed) == 0 {
			// Nothing pointed nowhere: the part stays byte for byte.
			continue
		}
		p.changed = true
		for k, n := range res.removed {
			p.removed[k] += n
		}
		x.setData(fixed)
	}
	return nil
}

// relsChanged says whether a part's relationships were damaged, lost or
// rebuilt, so every reference in it must be checked: its relationship
// part is damaged, or missing while the part refers to relationships.
func (p *pkg) relsChanged(key string, data []byte) bool {
	r, ok := p.parts[strings.ToLower(relsName(p.partName(key)))]
	if !ok {
		return bytes.Contains(data, []byte(nsRel)) || bytes.Contains(data, []byte(nsRelStrict))
	}
	return r.damaged || !wellFormed(r.data)
}

// noteBroken words what a cut part lost, for the report.
func (p *pkg) noteBroken(name string, res fixResult, damaged bool) {
	if res.dropped == 0 && res.closed == 0 && !damaged {
		return
	}
	whereIn := placeName(name)
	if whereIn == "" {
		if strings.EqualFold(name, p.main) || strings.EqualFold(name, "content.xml") {
			whereIn = "the " + p.noun()
		} else {
			return // a part people do not see as text (settings, a theme)
		}
	}
	if res.closed > 0 || damaged {
		p.broken = append(p.broken, "The end of "+whereIn+" is missing")
	}
	if res.dropped > 0 {
		what := "the text"
		for _, k := range []string{"table", "cells", "shape", "paragraph"} {
			if res.where[k] > 0 {
				what = map[string]string{"table": "a table", "cells": "some cells", "shape": "a shape", "paragraph": "the text"}[k]
				break
			}
		}
		p.broken = append(p.broken, fmt.Sprintf("Part of %s in %s could not be read", what, whereIn))
	}
}

// placeName names a slide, sheet, header or footer part the way people
// count them ("slide 3"); "" for other parts.
var placeRe = regexp.MustCompile(`(?i)^(?:ppt/slides/slide|xl/worksheets/sheet|word/header|word/footer)(\d+)\.xml$`)

func placeName(name string) string {
	m := placeRe.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	l := strings.ToLower(name)
	switch {
	case strings.HasPrefix(l, "ppt/"):
		return "slide " + m[1]
	case strings.HasPrefix(l, "xl/"):
		return "sheet " + m[1]
	case strings.Contains(l, "header"):
		return "a header"
	}
	return "a footer"
}

func (p *pkg) noun() string {
	switch p.kind {
	case Excel, ODSheet:
		return "spreadsheet"
	case PowerPoint, ODSlides:
		return "presentation"
	}
	return "document"
}

// lost lists what the copy does not have, in plain words.
func (p *pkg) lost() []string {
	out := append([]string(nil), p.broken...)
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + many
	}
	for _, k := range []struct{ key, one, many, tail string }{
		{"picture", "picture", "pictures", " missing"},
		{"chart", "chart", "charts", " missing"},
		{"object", "embedded object", "embedded objects", " missing"},
		{"slide", "slide", "slides", " missing"},
		{"sheet", "sheet", "sheets", " missing"},
		{"header", "header or footer", "headers or footers", " missing"},
		{"link", "link", "links", " no longer lead anywhere"},
		{"other", "other item", "other items", " missing"},
	} {
		if n := p.removed[k.key]; n > 0 {
			tail := k.tail
			if n == 1 && k.key == "link" {
				tail = " no longer leads anywhere"
			}
			out = append(out, plural(n, k.one, k.many)+tail)
		}
	}
	if p.lostParts["main"] > 0 {
		if p.kind == Excel {
			out = append(out, "Sheet names missing")
		} else {
			out = append(out, "Slide size missing")
		}
	}
	for _, k := range []string{"styles", "list numbering", "notes", "comments", "text in cells", "theme"} {
		if p.lostParts[k] > 0 {
			out = append(out, strings.ToUpper(k[:1])+k[1:]+" missing")
		}
	}
	return out
}

func (p *pkg) note() string {
	return fmt.Sprintf("kind %s, cut %v, removed %v, lost parts %v", p.kind, p.cut, p.removed, p.lostParts)
}

// write builds the repaired package.
func (p *pkg) write() ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if p.odf {
		if err := p.writeODF(zw); err != nil {
			return nil, err
		}
	} else if err := p.writeOOXML(zw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (p *pkg) writeOOXML(zw *zip.Writer) error {
	if err := put(zw, "[Content_Types].xml", p.contentTypes()); err != nil {
		return err
	}
	written := map[string]bool{"[content_types].xml": true}
	// The relationship parts are written from p.rels, never copied.
	for src, rs := range p.rels {
		name := relsName(p.partName(src))
		written[strings.ToLower(name)] = true
		if err := put(zw, name, relsXML(rs)); err != nil {
			return err
		}
	}
	for _, name := range p.order {
		key := strings.ToLower(name)
		x, ok := p.parts[key]
		if !ok || written[key] || strings.HasSuffix(key, ".rels") {
			continue
		}
		written[key] = true
		if err := putPart(zw, x); err != nil {
			return err
		}
	}
	return nil
}

// put writes one deflated entry.
func put(zw *zip.Writer, name string, data []byte) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// putPart writes a part: an intact stored one as it was, else its data.
func putPart(zw *zip.Writer, x *part) error {
	src := x.raw
	if src == nil {
		src = x.stored
	}
	if src == nil {
		return put(zw, x.name, x.data)
	}
	fh := src.FileHeader
	fh.Name = x.name
	w, err := zw.CreateRaw(&fh)
	if err != nil {
		return err
	}
	r, err := src.OpenRaw()
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return err
}

// relsXML writes a relationship part.
func relsXML(rs []rel) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
	b.WriteString(`<Relationships xmlns="` + relPkg + `">`)
	for _, r := range rs {
		b.WriteString(`<Relationship Id="`)
		escapeAttr(&b, r.ID)
		b.WriteString(`" Type="`)
		escapeAttr(&b, r.Type)
		b.WriteString(`" Target="`)
		escapeAttr(&b, r.Target)
		b.WriteString(`"`)
		if r.External {
			b.WriteString(` TargetMode="External"`)
		}
		b.WriteString(`/>`)
	}
	b.WriteString(`</Relationships>`)
	return b.Bytes()
}
