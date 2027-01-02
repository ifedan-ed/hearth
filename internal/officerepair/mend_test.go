package officerepair

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// Sound files with one thing lost or odd, and parts made to be slow.

func original(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/originals/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// changed is an original with its parts changed by change.
func changed(t *testing.T, name string, change func(data map[string][]byte)) []byte {
	t.Helper()
	return rezip(original(t, name), func(_ []string, data map[string][]byte) { change(data) })
}

// A part of things opened and never closed, and an element of very many
// attributes, take no longer than their size asks.
func TestBrokenPartsEnd(t *testing.T) {
	head := `<w:document xmlns:w="` + nsW + `"><w:body><w:p><w:r><w:t>kept</w:t></w:r></w:p>`
	var attrs strings.Builder
	for i := range 300_000 {
		attrs.WriteString(" a")
		for n := i; n > 0; n /= 26 {
			attrs.WriteByte(byte('a' + n%26))
		}
		attrs.WriteString(`="1"`)
	}
	for what, rest := range map[string]string{
		"CDATA":        strings.Repeat("<![CDATA[", 200_000),
		"instructions": strings.Repeat("<?a ", 400_000),
		"directives":   strings.Repeat("<!a ", 400_000),
		"declarations": strings.Repeat(`<?xml version="9" `, 100_000) + "?>",
		"attributes":   "<w:p" + attrs.String() + ">",
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		start := time.Now()
		out, _, err := fixXML(ctx, []byte(head+rest), fixOptions{maxDepth: 512})
		cancel()
		if err != nil || !bytes.Contains(out, []byte("kept")) {
			t.Errorf("%s: after %v: %v", what, time.Since(start), err)
		}
	}
}

// A few things left open lose only themselves.
func TestUnclosedKeepsTheRest(t *testing.T) {
	src := `<w:document xmlns:w="` + nsW + `"><w:body>` + strings.Repeat(`<w:p><![CDATA[<w:r><w:t>words</w:t></w:r></w:p>`, 8) + `</w:body></w:document>`
	out, _, err := fixXML(t.Context(), []byte(src), fixOptions{maxDepth: 512})
	if err != nil || bytes.Count(out, []byte("words")) != 8 {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestRepairStopsWithItsRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	src := changed(t, "word-sample.docx", func(d map[string][]byte) {
		d["word/document.xml"] = d["word/document.xml"][:len(d["word/document.xml"])/2]
	})
	if _, _, err := Repair(ctx, src, Options{Name: "a.docx"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

// repaired is the copy's parts, sound as a package.
func repaired(t *testing.T, name string, src []byte) (map[string][]byte, Report) {
	t.Helper()
	out, rep, err := Repair(t.Context(), src, Options{Name: name})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := Check(out); err != nil {
		t.Fatalf("%s: the copy: %v", name, err)
	}
	_, data := entries(out)
	return data, rep
}

// The type of a macro document's macros is kept when the original gave it
// as the default of every .bin.
func TestMacrosKeepTheirType(t *testing.T) {
	src := changed(t, "excel-sample.xlsx", func(d map[string][]byte) {
		ct := string(d["[Content_Types].xml"])
		ct = strings.Replace(ct, "<Default ", `<Default Extension="bin" ContentType="`+vbaType+`"/><Default `, 1)
		d["[Content_Types].xml"] = []byte(ct)
	})
	src = withPart(t, src, "xl/vbaProject.bin", "macros")
	data, _ := repaired(t, "a.xlsm", src)
	defs, overs := oldTypes(data["[Content_Types].xml"])
	if got := overs["xl/vbaproject.bin"]; got != vbaType && !(got == "" && defs["bin"] == vbaType) {
		t.Fatalf("the macros' type: %q, default %q", got, defs["bin"])
	}
	// Any other .bin has the original's default.
	src = changed(t, "excel-sample.xlsx", func(d map[string][]byte) {
		d["[Content_Types].xml"] = []byte(strings.Replace(string(d["[Content_Types].xml"]), "<Default ", `<Default Extension="bin" ContentType="application/x-printer"/><Default `, 1))
	})
	data, _ = repaired(t, "a.xlsx", withPart(t, src, "xl/printerSettings/printerSettings1.bin", "printer"))
	if defs, _ := oldTypes(data["[Content_Types].xml"]); defs["bin"] != "application/x-printer" {
		t.Fatalf("the default of .bin: %q", defs["bin"])
	}
}

// withPart is a package with one part more.
func withPart(t *testing.T, src []byte, name, content string) []byte {
	t.Helper()
	names, data := entries(src)
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, n := range append(names, name) {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if n == name {
			_, _ = w.Write([]byte(content))
		} else {
			_, _ = w.Write(data[n])
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The main part lost and its relationships whole: every sheet or slide the
// new one names leads to its part.
func TestLostMainPartFindsItsSheets(t *testing.T) {
	for name, main := range map[string]string{"excel-sample.xlsx": "xl/workbook.xml", "powerpoint-sample.pptx": "ppt/presentation.xml"} {
		data, rep := repaired(t, name, changed(t, name, func(d map[string][]byte) { d[main] = nil }))
		if len(rep.Lost) == 0 {
			t.Errorf("%s: nothing said to be lost", name)
		}
		leads := map[string]string{}
		for _, r := range parseRels(data[relsName(main)]) {
			leads[r.ID] = r.Target
		}
		found := 0
		for _, m := range idRefs.FindAllSubmatch(data[main], -1) {
			if el := string(m[1]); el == "sheet" || el == "sldId" {
				found++
			}
			if leads[string(m[2])] == "" {
				t.Errorf("%s: %s leads nowhere", name, m[2])
			}
		}
		if found == 0 {
			t.Errorf("%s: no sheets or slides named", name)
		}
	}
}

// A link to a place in the document, and a part stored under its escaped
// name, are no damage.
func TestSoundTargetsStay(t *testing.T) {
	src := changed(t, "word-picture.docx", func(d map[string][]byte) {
		rels := string(d["word/_rels/document.xml.rels"])
		rels = strings.Replace(rels, "</Relationships>", `<Relationship Id="rIdPlace" Type="`+relBase+`hyperlink" Target="#here"/>`+
			`<Relationship Id="rIdOdd" Type="`+relBase+`customXml" Target="my%20part.xml"/></Relationships>`, 1)
		d["word/_rels/document.xml.rels"] = []byte(rels)
	})
	data, rep := repaired(t, "word-picture.docx", withPart(t, src, "word/my%20part.xml", "<a/>"))
	if !rep.Intact || len(rep.Lost) != 0 {
		t.Errorf("a sound file is called damaged: %+v", rep)
	}
	if rels := string(data["word/_rels/document.xml.rels"]); !strings.Contains(rels, "#here") || !strings.Contains(rels, "my%20part.xml") {
		t.Errorf("links taken out: %s", rels)
	}
}

// A picture whose name is written escaped, as other programs do, is there.
func TestOpenDocumentEscapedPictures(t *testing.T) {
	const name, was = "libreoffice-document.odt", "Pictures/1000000000000040000000309CE13491.png"
	for href, part := range map[string]string{"Pictures/my%20pic.png": "Pictures/my pic.png", "Pictures/you&amp;me.png": "Pictures/you&me.png",
		"Pictures/50%.png": "Pictures/50%.png", "Pictures/as%20is.png": "Pictures/as%20is.png"} {
		src := changed(t, name, func(d map[string][]byte) {
			d["content.xml"] = bytes.ReplaceAll(d["content.xml"], []byte(was), []byte(href))
		})
		data, rep := repaired(t, name, withPart(t, src, part, "picture"))
		if !rep.Intact || len(rep.Lost) != 0 || !bytes.Contains(data["content.xml"], []byte(href)) {
			t.Errorf("%s: a sound file is called damaged: %+v", href, rep)
		}
	}
	src := changed(t, name, func(d map[string][]byte) {
		d["content.xml"] = bytes.ReplaceAll(d["content.xml"], []byte(was), []byte("Pictures/not%20there.png"))
	})
	if data, rep := repaired(t, name, src); rep.Intact || bytes.Contains(data["content.xml"], []byte("there.png")) {
		t.Errorf("a picture that is gone stays: %+v", rep)
	}
}
