package layout

import (
	"testing"

	"hearth/internal/slides/spec"
)

// boxes are a scene's text boxes by name, where they are.
func boxes(sc Scene) map[string][4]float64 {
	out := map[string][4]float64{}
	for _, e := range sc.Elements {
		if t, ok := e.(*Text); ok {
			out[t.Name] = [4]float64{t.X, t.Y, t.W, t.H}
		}
	}
	return out
}

// A picture slide's words keep their boxes (the caption its size, under
// the picture) whether its picture is being made or has come at any
// shape; the picture keeps its own shape inside its place, never
// stretched; a failed picture's slide is its words alone.
func TestPictureSlidesKeepTheirWordsInPlace(t *testing.T) {
	for _, bullets := range [][]string{nil, {"Leaves turn light into sugar", "Water is split and oxygen let out"}} {
		var want map[string][4]float64
		for _, img := range []*spec.Image{{}, {Ref: "wide", Width: 3000, Height: 1000}, {Ref: "tall", Width: 600, Height: 1800}, {Ref: "nosize"}} {
			s := spec.Slide{Kind: spec.KindPicture, Title: "A leaf in the sun", Bullets: bullets, Caption: "Light falls on a leaf", Image: img}
			deck := spec.Deck{Theme: spec.DefaultTheme, Slides: []spec.Slide{s}}
			sc, problems := Slide(deck, 0, Look{})
			if len(problems) > 0 {
				t.Fatalf("%v: %v", img, problems)
			}
			got := boxes(sc)
			if want == nil {
				want = got
			}
			for name, box := range want {
				// The caption sits under the picture, so only its size,
				// which decides its fit, is the same.
				if g := got[name]; g != box && !(name == "Caption" && g[2] == box[2] && g[3] == box[3]) {
					t.Errorf("%s with %+v: %s at %v, not %v", s.Kind, img, name, got[name], box)
				}
			}
			for _, e := range sc.Elements {
				if p, ok := e.(*Image); ok && img.Width > 0 {
					if d := p.W/p.H - float64(img.Width)/float64(img.Height); d > 0.01 || d < -0.01 {
						t.Errorf("%+v drawn %vx%v", img, p.W, p.H)
					}
					if p.X < marginX-0.01 || p.X+p.W > SlideW-marginX+0.01 || p.Y < contentTop-0.01 || p.Y+p.H > contentBot+0.01 {
						t.Errorf("%+v outside the content: %+v", img, p)
					}
				}
			}
		}
		s := spec.Slide{Kind: spec.KindPicture, Title: "A leaf in the sun", Bullets: bullets, Caption: "Light falls on a leaf"}
		sc, problems := Slide(spec.Deck{Theme: spec.DefaultTheme, Slides: []spec.Slide{s}}, 0, Look{})
		if len(problems) > 0 {
			t.Fatal(problems)
		}
		for _, e := range sc.Elements {
			if _, ok := e.(*Image); ok {
				t.Error("a slide without its picture places one")
			}
		}
	}
}

// The organisation's logo is on the title slide, at its shape, above the
// title, and on no other slide.
func TestTheLogoIsOnTheTitleSlide(t *testing.T) {
	look := Look{Logo: &spec.Image{Ref: "logo", Width: 900, Height: 300}}
	deck := spec.Deck{Theme: "night", Slides: []spec.Slide{{Kind: spec.KindTitle, Title: "Bees"}, {Kind: spec.KindSection, Title: "Hives"}}}
	scenes, problems := Layout(deck, look)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	var logo *Image
	for _, e := range scenes[0].Elements {
		if p, ok := e.(*Image); ok {
			logo = p
		}
	}
	title := boxes(scenes[0])["Title"]
	if logo == nil || logo.Ref != "logo" || logo.H > 64.01 || logo.W/logo.H < 2.99 || logo.Y+logo.H > title[1] {
		t.Fatalf("logo %+v, title at %v", logo, title)
	}
	for _, e := range scenes[1].Elements {
		if _, ok := e.(*Image); ok {
			t.Error("the logo is on a section slide")
		}
	}
}
