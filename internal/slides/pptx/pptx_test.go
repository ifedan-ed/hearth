package pptx_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"

	"hearth/internal/slides/layout"
	"hearth/internal/slides/pptx"
	"hearth/internal/slides/slidestest"
	"hearth/internal/slides/spec"
)

var created = time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)

// parts reads every part of a written file.
func parts(t testing.TB, data []byte) map[string]string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range reader.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		r.Close()
		out[f.Name] = string(body)
	}
	return out
}

func write(t testing.TB, title string, scenes []layout.Scene) []byte {
	t.Helper()
	data, err := pptx.Write(title, "Ada Example", scenes, created, slidestest.Media)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Every presentation of the corpus is written with one slide per scene,
// every XML part well formed and named in [Content_Types].xml, and the
// same bytes when written twice.
func TestEveryCorpusDeckIsAWellFormedFile(t *testing.T) {
	for _, c := range slidestest.Corpus() {
		scenes, problems := layout.Layout(c.Deck, slidestest.Look)
		if len(problems) > 0 {
			t.Fatalf("%s: %v", c.Name, problems)
		}
		data := write(t, c.Deck.Title, scenes)
		if again := write(t, c.Deck.Title, scenes); !bytes.Equal(data, again) {
			t.Errorf("%s: the same presentation written twice differs", c.Name)
		}
		all := parts(t, data)
		slides := 0
		for name, body := range all {
			if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
				slides++
			}
			if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
				decoder := xml.NewDecoder(strings.NewReader(body))
				for {
					if _, err := decoder.Token(); err == io.EOF {
						break
					} else if err != nil {
						t.Fatalf("%s %s: %v", c.Name, name, err)
					}
				}
			}
			if name != "[Content_Types].xml" && !strings.HasSuffix(name, ".rels") && !strings.Contains(all["[Content_Types].xml"], `PartName="/`+name+`"`) {
				t.Errorf("%s: %s has no content type", c.Name, name)
			}
		}
		if slides != len(scenes) {
			t.Errorf("%s: %d slides in the file, %d laid out", c.Name, slides, len(scenes))
		}
	}
}

// The file's properties name the person it was made for and Hearth, and
// nothing else: no model, no assistant, no other product.
func TestThePropertiesNameThePersonAndHearth(t *testing.T) {
	scenes, _ := layout.Layout(slidestest.Photosynthesis(), layout.Look{})
	all := parts(t, write(t, "Photosynthesis", scenes))
	if core := all["docProps/core.xml"]; !strings.Contains(core, "<dc:creator>Ada Example</dc:creator>") || !strings.Contains(core, "<dc:title>Photosynthesis</dc:title>") {
		t.Errorf("core: %s", core)
	}
	if app := all["docProps/app.xml"]; !strings.Contains(app, "<Application>Hearth</Application>") {
		t.Errorf("app: %s", app)
	}
	for name, body := range all {
		for _, word := range []string{"another app", "python-pptx", "assistant", "Copilot"} {
			if strings.Contains(body, word) {
				t.Errorf("%s names %q", name, word)
			}
		}
	}
}

// An address wider than the whole slide is broken where a line may break,
// and the file says so with explicit line breaks, so PowerPoint breaks it
// in the same places; elsewhere wrapping is left to the program.
// (another app's TestAWordWiderThanTheSlideIsBrokenWhereALineMayBreak, its
// file half.)
func TestABrokenWordIsWrittenWithItsBreaks(t *testing.T) {
	deck := slidestest.Asthma()
	scenes, problems := layout.Layout(deck, layout.Look{})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	var address *layout.Text
	for _, e := range scenes[9].Elements {
		if text, ok := e.(*layout.Text); ok && text.Name == "Bullet 2" {
			address = text
		}
	}
	if address == nil || !address.Fit.Broken() {
		t.Fatal("the address was not broken")
	}
	all := parts(t, write(t, deck.Title, scenes))
	if n := strings.Count(all["ppt/slides/slide10.xml"], "<a:br>"); n != len(address.Fit.Lines)-1 {
		t.Errorf("%d line breaks in the file for %d lines", n, len(address.Fit.Lines))
	}
	if strings.Count(all["ppt/slides/slide2.xml"], "<a:br>") != 0 {
		t.Error("a slide without a broken word has line breaks")
	}
}

// Every text is a text box with no autofit and no insets, so what was
// measured is what is drawn, and the notes are kept.
func TestTextIsEditableTextBoxes(t *testing.T) {
	deck := slidestest.Photosynthesis()
	scenes, _ := layout.Layout(deck, layout.Look{})
	all := parts(t, write(t, deck.Title, scenes))
	slide := all["ppt/slides/slide2.xml"]
	if !strings.Contains(slide, `txBox="1"`) || !strings.Contains(slide, `lIns="0" tIns="0" rIns="0" bIns="0"`) || !strings.Contains(slide, "<a:noAutofit/>") {
		t.Errorf("slide 2: %s", slide)
	}
	if strings.Contains(slide, "<p:pic") {
		t.Error("a slide's text was written as a picture")
	}
	notes := 0
	for name := range all {
		if strings.HasPrefix(name, "ppt/notesSlides/notesSlide") && strings.HasSuffix(name, ".xml") {
			notes++
		}
	}
	if notes == 0 {
		t.Error("no speaker notes")
	}
}

// Writing a 30-slide file: the plan's budget is under 100 ms.
func BenchmarkWriteThirtySlides(b *testing.B) {
	deck := slidestest.Photosynthesis()
	scenes, _ := layout.Layout(deck, layout.Look{})
	var thirty []layout.Scene
	for len(thirty) < 30 {
		thirty = append(thirty, scenes...)
	}
	thirty = thirty[:30]
	b.ReportAllocs()
	for b.Loop() {
		if _, err := pptx.Write(deck.Title, "Ada Example", thirty, created, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// Pictures are written as pictures with their alternative text, each
// picture's bytes once however many slides show it, a figure with its
// SVG beside its PNG; a missing picture is a grey box, never a broken
// part; a source's link is an external relationship its title's run
// opens.
func TestPicturesAndLinks(t *testing.T) {
	photo := slidestest.Photo
	figure := slidestest.Figure
	deck := spec.Deck{Title: "Leaves", Theme: spec.DefaultTheme, Sources: []spec.Source{{Number: 1, Title: "Leaf notes", Link: "https://hearth.example/files/all/Leaf%20notes.txt"}},
		Slides: []spec.Slide{
			{Kind: spec.KindTitle, Title: "Leaves"},
			{Kind: spec.KindPicture, Title: "A leaf", Caption: "In the sun", Alt: "A green leaf", Image: &photo, Cites: []int{1}},
			{Kind: spec.KindPicture, Title: "The same leaf", Bullets: []string{"Again"}, Image: &photo},
			{Kind: spec.KindFigure, Title: "Bars", Image: &figure, Figure: []byte(`{}`)},
			{Kind: spec.KindPicture, Title: "Gone", Caption: "Its bytes are missing", Image: &spec.Image{Ref: "missing", Width: 10, Height: 10}},
		}}
	scenes, problems := layout.Layout(deck, slidestest.Look)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	data, err := pptx.Write(deck.Title, "Ada Example", scenes, time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC), slidestest.Media)
	if err != nil {
		t.Fatal(err)
	}
	all := parts(t, data)
	var media []string
	for name := range all {
		if strings.HasPrefix(name, "ppt/media/") {
			media = append(media, name)
		}
	}
	// The logo, the photo once, the figure's PNG and SVG.
	if len(media) != 4 {
		t.Errorf("media %v", media)
	}
	if s := all["ppt/slides/slide2.xml"]; !strings.Contains(s, `<p:pic>`) || !strings.Contains(s, `descr="A green leaf"`) {
		t.Errorf("slide 2: %s", s)
	}
	if s := all["ppt/slides/slide4.xml"]; !strings.Contains(s, `asvg:svgBlip`) {
		t.Errorf("slide 4 has no SVG: %s", s)
	}
	if s := all["ppt/slides/slide5.xml"]; strings.Contains(s, `<p:pic>`) || !strings.Contains(s, `name="Picture"`) {
		t.Errorf("slide 5: %s", s)
	}
	rels := all["ppt/slides/_rels/slide6.xml.rels"]
	if !strings.Contains(rels, `relationships/hyperlink" Target="https://hearth.example/files/all/Leaf%20notes.txt" TargetMode="External"`) ||
		!strings.Contains(all["ppt/slides/slide6.xml"], `<a:hlinkClick r:id="`) {
		t.Errorf("sources slide: %s\n%s", rels, all["ppt/slides/slide6.xml"])
	}
	if ct := all["[Content_Types].xml"]; !strings.Contains(ct, `ContentType="image/jpeg"`) || !strings.Contains(ct, `ContentType="image/svg+xml"`) {
		t.Errorf("content types: %s", ct)
	}
}

// No slide of any theme carries a transition or an animation: a
// presentation comes in as plain slides (Hearth Office marks a slide that
// has either with a star in its slide list).
func TestNoTransitionsOrAnimations(t *testing.T) {
	for _, c := range slidestest.Corpus() {
		scenes, _ := layout.Layout(c.Deck, slidestest.Look)
		for name, part := range parts(t, write(t, c.Deck.Title, scenes)) {
			if strings.Contains(part, "<p:transition") || strings.Contains(part, "<p:timing") {
				t.Errorf("%s: %s has a transition or timing", c.Name, name)
			}
		}
	}
}

// Where a word is broken and the text written line by line, the space
// between a bold lead and what follows, and a source's link, are kept.
func TestABrokenWordKeepsSpacesAndLinks(t *testing.T) {
	address := "https://example.org/" + strings.Repeat("a-very-long/address/", 12)
	deck := spec.Deck{Title: "Leaves", Theme: spec.DefaultTheme, Sources: []spec.Source{{Number: 1, Title: address, Link: "https://example.org/paper"}},
		Slides: []spec.Slide{{Kind: spec.KindBullets, Title: "Links", Bullets: []string{"**Guidance:** " + address, "Short"}, Cites: []int{1}}}}
	scenes, problems := layout.Layout(deck, layout.Look{})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	last, ok := layout.Sources(deck, layout.Look{})
	if !ok {
		t.Fatal("no sources slide")
	}
	all := parts(t, write(t, deck.Title, append(scenes[:1:1], last)))
	if xml := all["ppt/slides/slide1.xml"]; !strings.Contains(xml, "<a:br>") || !strings.Contains(xml, "Guidance: <") {
		t.Errorf("the lead's space is gone: %s", xml)
	}
	if xml := all["ppt/slides/slide2.xml"]; !strings.Contains(xml, "hlinkClick") {
		t.Errorf("the source's link is gone: %s", xml)
	}
}
