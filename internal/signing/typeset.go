package signing

// Setting the signing record and the production statement as PDFs, with
// Typst (internal/typst): fixed templates (typst/*.typ, built into the
// binary) and the request's facts as JSON beside them. The templates read
// the JSON with json() and show its strings as text, so nothing a person
// typed (a name, a file name, a disclosure) is ever written into Typst
// source; the compile is a confined job as every Typst compile is
// (internal/confined's jail, the TYPST_ limits).
//
// Both are PDF/A-3u: fonts embedded, every character mapped to Unicode
// (so the names can be searched and copied in any script), and the
// record's audit trail attached as a PDF/A-3 associated file. The record
// is then sealed by the PDF engine as before (record.go): the seal, its
// validation data and archive timestamps are incremental updates after
// these bytes.

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"hearth/internal/fault"
	"hearth/internal/typst"
)

// templates are the Typst sources, as built into the binary.
//
//go:embed typst/*.typ
var templates embed.FS

// pdfStandard is what both documents are set to: PDF/A-3 with Unicode
// text (a-3u). PDF/A-3 because the record carries a JSON attachment,
// which PDF/A-2 forbids.
var pdfStandard = []string{"a-3u"}

// ErrNoTypst is the answer when the server has no Typst to set records
// with: a signing request cannot be completed without its record.
var ErrNoTypst = fault.New(503, "typst_off", "Signing records need Typst, which is not set up on this server")

// jobFiles is a Typst job's folder held in memory: the templates and the
// data files. It is the compile's whole world (typst.Source); a name it
// does not hold is not there.
type jobFiles map[string][]byte

func (j jobFiles) Open(_ context.Context, rel string) (io.ReadCloser, int64, error) {
	if b, ok := j[rel]; ok {
		return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
	}
	if b, err := templates.ReadFile(path.Join("typst", rel)); err == nil {
		return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
	}
	return nil, 0, fs.ErrNotExist
}

// typeset compiles template main (record.typ, statement.typ) with data
// as main's JSON (record.json, statement.json) and the extra files.
//
// PDF/A refuses a character no bundled font can draw (a script none of
// them covers) and a few that may never appear (NUL); a record must never
// fail for a name. So when typst names such characters, they are shown
// as their code points ("[U+1230]") and the document compiled again, with
// a line saying so: the exact text stays in the data (the record's
// attached trail holds every name as typed).
func (s *Service) typeset(ctx context.Context, main string, data any, extra jobFiles) ([]byte, error) {
	if !s.d.Typst.Enabled() {
		return nil, ErrNoTypst
	}
	js, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	files := jobFiles{}
	for k, v := range extra {
		files[k] = v
	}
	name := strings.TrimSuffix(main, ".typ") + ".json"
	// Only the fonts this text can be set in are read (fontsFor); nil is
	// all of them.
	fonts := s.fontsFor(js)
	shown := map[string]bool{}
	for round := 0; ; {
		files[name] = js
		res, err := s.d.Typst.CompileWith(ctx, files, main, typst.Options{Standards: pdfStandard, Fonts: fonts})
		var ce *typst.CompileError
		if errors.As(err, &ce) {
			if fonts != nil && unshowable(ce.Diagnostics, map[string]bool{}) {
				// The chosen fonts lacked something every font together
				// may have. The choice is meant never to do this
				// (typst/fonts.go), so it is said in the log, and the
				// record is set again with every font, before any
				// character is written as its code point.
				s.d.Log.WarnContext(ctx, "signing: the record's chosen fonts could not show its text; set again with all fonts",
					"template", main, "fonts", fonts)
				fonts = nil
				continue
			}
			more := unshowable(ce.Diagnostics, shown)
			if more && round < 3 {
				if js, err = showCodePoints(js, shown); err != nil {
					return nil, err
				}
				round++
				continue
			}
			// The templates are Hearth's own: any other error in one is a
			// bug, not the person's text.
			return nil, errors.New("signing: " + ce.Error())
		}
		if err != nil {
			return nil, err
		}
		return res.PDF, nil
	}
}

// fontLists are the templates' font lists (common.typ's sans and mono),
// read from the template itself so the two can never differ: FontsFor
// needs them in their fallback order.
var fontLists = func() map[string][]string {
	src, err := templates.ReadFile("typst/common.typ")
	if err != nil {
		panic(err)
	}
	lists := map[string][]string{}
	for _, m := range fontListDef.FindAllStringSubmatch(string(src), -1) {
		for _, f := range familyName.FindAllStringSubmatch(m[2], -1) {
			lists[m[1]] = append(lists[m[1]], f[1])
		}
	}
	return lists
}()

var (
	fontListDef = regexp.MustCompile(`(?m)^#let (sans|mono) = \(([^)]*)\)`)
	familyName  = regexp.MustCompile(`"([^"]+)"`)
)

// hexDigits is all the text the mono list ever sets: hash() is given
// Hearth's own SHA-256 values only (common.typ says so).
const hexDigits = "0123456789abcdef"

// templateText is the text the templates themselves print (every line
// but comments): their labels need fonts too.
var templateText = func() string {
	var b strings.Builder
	ents, _ := templates.ReadDir("typst")
	for _, e := range ents {
		src, _ := templates.ReadFile("typst/" + e.Name())
		for _, l := range strings.Split(string(src), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(l), "//") {
				b.WriteString(l)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}()

// fontsFor picks the fonts for a document whose data is js: its text
// and the templates' own text in the sans list, hashes in the mono list.
//
// The JSON is read as text whole, its escapes undone (jsonText), rather
// than decoded into values: decoding a long record's 100 KB took 6 ms,
// more than the choice saves. Its keys and punctuation are ASCII, which
// the first font has anyway, so they choose nothing.
func (s *Service) fontsFor(js []byte) []string {
	return s.d.Typst.FontsFor(typst.FontUse{Families: fontLists["sans"], Texts: []string{templateText, jsonText(js)}},
		typst.FontUse{Families: fontLists["mono"], Texts: []string{hexDigits}})
}

// jsonText is the JSON document js as text, with its string escapes
// undone (\n, \u2028, a surrogate pair), so every character a string
// holds is there as itself. js is Go's own encoding, so it is valid.
func jsonText(js []byte) string {
	var b strings.Builder
	b.Grow(len(js))
	for i := 0; i < len(js); i++ {
		c := js[i]
		if c != '\\' || i+1 >= len(js) {
			b.WriteByte(c)
			continue
		}
		i++
		switch js[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'b', 'f':
			b.WriteByte(' ')
		case 'u':
			if i+4 >= len(js) {
				continue
			}
			r := hex4(js[i+1 : i+5])
			i += 4
			if utf16.IsSurrogate(r) && i+6 < len(js) && js[i+1] == '\\' && js[i+2] == 'u' {
				if pair := utf16.DecodeRune(r, hex4(js[i+3:i+7])); pair != unicode.ReplacementChar {
					r = pair
					i += 6
				}
			}
			b.WriteRune(r)
		default:
			b.WriteByte(js[i])
		}
	}
	return b.String()
}

// hex4 reads four hex digits.
func hex4(h []byte) rune {
	n, err := strconv.ParseUint(string(h), 16, 32)
	if err != nil {
		return unicode.ReplacementChar
	}
	return rune(n)
}

// unshowableText finds the text in typst's PDF/A refusals: "the text
// `"ሰ"` could not be displayed with font ..." and "the text contains the
// disallowed codepoint `"\u{0}"`".
var unshowableText = regexp.MustCompile("(?:the text |disallowed codepoint )`(\"(?:[^\"\\\\]|\\\\.)*\")`")

// unshowable adds to shown every text the diagnostics say cannot be in
// the PDF, and reports whether it found one not there before.
func unshowable(ds []typst.Diagnostic, shown map[string]bool) bool {
	more := false
	for _, d := range ds {
		for _, m := range unshowableText.FindAllStringSubmatch(d.Message, -1) {
			if t, ok := typstUnquote(m[1]); ok && t != "" && !shown[t] {
				shown[t], more = true, true
			}
		}
	}
	return more
}

// typstUnquote reads a string as typst writes one in its messages: in
// quotes, with \\, \", \n, \r, \t and \u{hex} escapes.
func typstUnquote(q string) (string, bool) {
	if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		return "", false
	}
	q = q[1 : len(q)-1]
	var b strings.Builder
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		if i++; i >= len(q) {
			return "", false
		}
		switch q[i] {
		case '\\', '"':
			b.WriteByte(q[i])
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'u':
			end := strings.IndexByte(q[i:], '}')
			if end < 0 || i+1 >= len(q) || q[i+1] != '{' {
				return "", false
			}
			n, err := strconv.ParseUint(q[i+2:i+end], 16, 32)
			if err != nil {
				return "", false
			}
			b.WriteRune(rune(n))
			i += end
		default:
			return "", false
		}
	}
	return b.String(), true
}

// codePointNotice is said on the page when a character was shown by its
// code point.
const codePointNotice = "Characters that none of the record's fonts can show are written as their Unicode code points, as [U+1230]. The attached audit trail holds every name exactly as it was given."

// showCodePoints rewrites every string in the JSON document js with each
// text in shown replaced by its code points, and adds the notice.
func showCodePoints(js []byte, shown map[string]bool) ([]byte, error) {
	var doc any
	if err := json.Unmarshal(js, &doc); err != nil {
		return nil, err
	}
	// Longest first, so a cluster is replaced before a letter inside it.
	texts := make([]string, 0, len(shown))
	for t := range shown {
		texts = append(texts, t)
	}
	sort.Slice(texts, func(i, j int) bool { return len(texts[i]) > len(texts[j]) })
	pairs := make([]string, 0, 2*len(texts))
	for _, t := range texts {
		var cp strings.Builder
		for _, r := range t {
			fmt.Fprintf(&cp, "[U+%04X]", r)
		}
		pairs = append(pairs, t, cp.String())
	}
	rep := strings.NewReplacer(pairs...)
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			return rep.Replace(v)
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		case map[string]any:
			for k := range v {
				v[k] = walk(v[k])
			}
		}
		return v
	}
	doc = walk(doc)
	if m, ok := doc.(map[string]any); ok {
		m["notice"] = codePointNotice
	}
	return json.Marshal(doc)
}
