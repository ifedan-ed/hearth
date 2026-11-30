package officerepair

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"
)

// The damage the corpus applies to each original. Each kind copies what
// real damage looks like: a download or a sync cut short, a zip whose
// directory was lost, a flipped run of bytes in a part's stream, a writer
// that put out broken XML or characters XML does not allow, and packages
// whose parts or bookkeeping went missing. Every function is
// deterministic: the same original gives the same damaged file.

type damage struct {
	name string
	// lossless: a repair must keep all of the original's text.
	lossless bool
	apply    func(orig []byte) []byte
}

var damages = []damage{
	{"truncated-90", false, func(b []byte) []byte { return b[:len(b)*9/10] }},
	{"truncated-60", false, func(b []byte) []byte { return b[:len(b)*6/10] }},
	{"no-directory", true, noDirectory},
	{"corrupt-deflate", false, corruptDeflate},
	{"malformed-xml", false, malformedXML},
	{"bad-characters", true, badCharacters},
	{"missing-pictures", true, func(b []byte) []byte { return rezip(b, dropParts(`(?i)/media/|^Pictures/`)) }},
	{"missing-styles", true, func(b []byte) []byte {
		return rezip(b, dropParts(`(?i)^(word|xl)/styles\.xml$|^ppt/slideLayouts/slideLayout2\.xml$|^styles\.xml$`))
	}},
	{"bad-rels", true, badRels},
	{"missing-rels", true, func(b []byte) []byte { return rezip(b, dropParts(`(?i)^(word|xl|ppt)/_rels/|^_rels/\.rels$`)) }},
	{"wrong-content-types", true, wrongTypes},
	{"no-content-types", true, func(b []byte) []byte {
		return rezip(b, dropParts(`(?i)^\[Content_Types\]\.xml$|^META-INF/manifest\.xml$|^mimetype$`))
	}},
}

// entries reads a whole zip into names and contents, in order.
func entries(b []byte) ([]string, map[string][]byte) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		panic(err)
	}
	var names []string
	data := map[string][]byte{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			panic(err)
		}
		d, _ := io.ReadAll(r)
		r.Close()
		names = append(names, f.Name)
		data[f.Name] = d
	}
	return names, data
}

// rezip writes the zip again through change (which may edit or delete
// entries; a nil value deletes).
func rezip(b []byte, change func(names []string, data map[string][]byte)) []byte {
	names, data := entries(b)
	change(names, data)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, n := range names {
		d, ok := data[n]
		if !ok || d == nil {
			continue
		}
		method := zip.Deflate
		if n == "mimetype" {
			method = zip.Store
		}
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: n, Method: method})
		w.Write(d)
	}
	zw.Close()
	return out.Bytes()
}

func dropParts(pattern string) func([]string, map[string][]byte) {
	re := regexp.MustCompile(pattern)
	return func(names []string, data map[string][]byte) {
		for _, n := range names {
			if re.MatchString(n) {
				delete(data, n)
			}
		}
	}
}

// mainPart names the part holding the text.
func mainPart(names []string) string {
	for _, want := range []string{"word/document.xml", "xl/sharedStrings.xml", "ppt/slides/slide2.xml", "content.xml"} {
		for _, n := range names {
			if strings.EqualFold(n, want) {
				return n
			}
		}
	}
	for _, n := range names {
		if strings.HasPrefix(n, "xl/worksheets/sheet") {
			return n
		}
	}
	return names[0]
}

// noDirectory cuts the central directory and its end record away: the
// local entries are all there.
func noDirectory(b []byte) []byte {
	i := bytes.LastIndex(b, []byte{0x50, 0x4b, 0x05, 0x06})
	if i < 0 {
		return b
	}
	cd := int(binary.LittleEndian.Uint32(b[i+16:]))
	return append([]byte(nil), b[:cd]...)
}

// corruptDeflate overwrites a run of bytes in the middle of the main
// part's stored data.
func corruptDeflate(b []byte) []byte {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		panic(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	want := mainPart(names)
	out := append([]byte(nil), b...)
	for _, f := range zr.File {
		if f.Name != want {
			continue
		}
		off, _ := f.DataOffset()
		mid := off + int64(f.CompressedSize64)/2
		rng := rand.New(rand.NewPCG(1, 2))
		for i := int64(0); i < 24 && mid+i < off+int64(f.CompressedSize64); i++ {
			out[mid+i] = byte(rng.IntN(256))
		}
	}
	return out
}

// malformedXML breaks the main part's XML in three places: an end tag
// cut short, a stray "<" and a raw ampersand, as a broken writer leaves.
func malformedXML(b []byte) []byte {
	return rezip(b, func(names []string, data map[string][]byte) {
		n := mainPart(names)
		d := string(data[n])
		third := len(d) / 3
		for i, at := range []int{third, 2 * third, len(d) - len(d)/8} {
			j := strings.Index(d[at:], "</")
			if j < 0 {
				continue
			}
			at += j
			switch i {
			case 0:
				k := strings.IndexByte(d[at:], '>')
				d = d[:at+k] + d[at+k+1:] // "</w:t" with no ">"
			case 1:
				d = d[:at] + "<<" + d[at:]
			case 2:
				d = d[:at] + " R&D " + d[at:]
			}
		}
		data[n] = []byte(d)
	})
}

// badCharacters puts control characters into the main part's text.
func badCharacters(b []byte) []byte {
	return rezip(b, func(names []string, data map[string][]byte) {
		n := mainPart(names)
		d := data[n]
		var out []byte
		count := 0
		for i := 0; i < len(d); i++ {
			out = append(out, d[i])
			// After a tag's end, now and then, a character Word refuses.
			if d[i] == '>' && i+1 < len(d) && d[i+1] != '<' && count < 5 {
				out = append(out, 0x0B, 0x01)
				count++
			}
		}
		data[n] = out
	})
}

// badRels garbles the main part's relationships: the XML cut in the
// middle of an entry.
func badRels(b []byte) []byte {
	return rezip(b, func(names []string, data map[string][]byte) {
		for _, n := range names {
			l := strings.ToLower(n)
			if strings.HasSuffix(l, ".rels") && (strings.HasPrefix(l, "word/_rels/document") || strings.HasPrefix(l, "xl/_rels/workbook") || strings.HasPrefix(l, "ppt/_rels/presentation")) {
				d := data[n]
				data[n] = append(append([]byte(nil), d[:len(d)*2/3]...), []byte(`<Relationship Id="rIdX" Type=`)...)
			}
		}
		if _, ok := data["META-INF/manifest.xml"]; ok {
			d := data["META-INF/manifest.xml"]
			data["META-INF/manifest.xml"] = d[:len(d)/2]
		}
	})
}

// wrongTypes says every part is plain XML, so programs find no main
// document.
func wrongTypes(b []byte) []byte {
	return rezip(b, func(names []string, data map[string][]byte) {
		if d, ok := data["[Content_Types].xml"]; ok {
			re := regexp.MustCompile(`ContentType="[^"]*main\+xml"`)
			data["[Content_Types].xml"] = re.ReplaceAll(d, []byte(`ContentType="application/xml"`))
			re = regexp.MustCompile(`(PartName="/(?:word|xl)/styles\.xml" )ContentType="[^"]*"`)
			data["[Content_Types].xml"] = re.ReplaceAll(data["[Content_Types].xml"], []byte(`${1}ContentType="text/plain"`))
		}
		if _, ok := data["mimetype"]; ok {
			data["mimetype"] = []byte("application/zip")
		}
	})
}

// randomDamage changes b at random (the property test): bytes flipped,
// runs overwritten or removed, the file cut.
func randomDamage(b []byte, rng *rand.Rand) []byte {
	out := append([]byte(nil), b...)
	for range 1 + rng.IntN(4) {
		if len(out) < 4 {
			break
		}
		switch rng.IntN(5) {
		case 0:
			out[rng.IntN(len(out))] ^= byte(1 + rng.IntN(255))
		case 1:
			at := rng.IntN(len(out))
			for i := at; i < min(len(out), at+1+rng.IntN(200)); i++ {
				out[i] = byte(rng.IntN(256))
			}
		case 2:
			at := rng.IntN(len(out))
			end := min(len(out), at+1+rng.IntN(500))
			out = append(out[:at], out[end:]...)
		case 3:
			out = out[:rng.IntN(len(out))]
		case 4:
			at := rng.IntN(len(out))
			junk := make([]byte, rng.IntN(64))
			for i := range junk {
				junk[i] = byte(rng.IntN(256))
			}
			out = append(out[:at], append(junk, out[at:]...)...)
		}
	}
	return out
}

// lines splits text into its non-empty lines, sorted, for comparing.
func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out
}
