package compose

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/figures"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// fakeArt is the caller's pictures: the person's picture 1, pictures
// "made" after a delay, and figures drawn by Hearth's figures package
// (a refusal goes back to the model).
type fakeArt struct {
	delay time.Duration
	mu    sync.Mutex
	asked []prompt.Wish
	drawn int
}

func (a *fakeArt) Picture(ctx context.Context, n int, wish prompt.Wish) (spec.Image, error) {
	a.mu.Lock()
	a.asked = append(a.asked, wish)
	a.mu.Unlock()
	if wish.File != 0 {
		return spec.Image{Ref: "file-1", Width: 1600, Height: 1200}, nil
	}
	select {
	case <-time.After(a.delay):
		return spec.Image{Ref: "made-" + wish.Prompt, Width: 1536, Height: 1024}, nil
	case <-ctx.Done():
		return spec.Image{}, ctx.Err()
	}
}

func (a *fakeArt) Figure(_ context.Context, n int, raw []byte, title string) (spec.Image, error) {
	d, err := figures.Draw(raw, figures.Palette{Background: "#ffffff", Text: "#1e293b"})
	if err != nil {
		return spec.Image{}, err
	}
	a.mu.Lock()
	a.drawn++
	a.mu.Unlock()
	return spec.Image{Ref: "figure", Width: int(d.Width), Height: int(d.Height)}, nil
}

func pictureJob(subject string, art *fakeArt) Job {
	j := job(subject, 6)
	j.Art = art
	j.Offer = prompt.Art{Pictures: []prompt.Picture{{Number: 1, Name: "leaf.jpg", Folder: "/Garden", Width: 1600, Height: 1200}}, Generate: 2, Figures: figures.Types}
	return j
}

// The outline's pictures: the person's picture on its slide at once, a
// made one beside its bullets when it arrives (a placeholder until then),
// a figure drawn with its slide; the presentation lays out whole with
// every picture placed.
func TestPicturesAndFigures(t *testing.T) {
	s := newStandin(t)
	art := &fakeArt{delay: 300 * time.Millisecond}
	var rec saved
	st, err := Run(context.Background(), s.client, pictureJob("leaves with pictures", art), State{}, rec.save)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []spec.Kind{}
	for _, l := range st.Outline {
		kinds = append(kinds, l.Kind)
	}
	if kinds[1] != spec.KindPicture || kinds[2] != spec.KindPicture || kinds[3] != spec.KindFigure {
		t.Fatalf("kinds %v", kinds)
	}
	if st.Slides[1].Picture != PictureReady || st.Slides[1].Image.Ref != "file-1" || st.Slides[2].Picture != PictureReady {
		t.Fatalf("pictures %+v %+v", st.Slides[1], st.Slides[2])
	}
	if st.Slides[3].Spec.Image == nil || st.Slides[3].Spec.Image.Ref != "figure" || art.drawn != 1 {
		t.Fatalf("figure %+v, drawn %d", st.Slides[3].Spec, art.drawn)
	}
	// A placeholder was shown while the made picture was being made.
	pending := false
	for _, saved := range rec.states {
		if len(saved.Slides) > 2 && saved.Slides[2].Spec != nil && saved.Slides[2].Picture == PicturePending {
			d := saved.Deck(pictureJob("", art))
			for _, sl := range d.Slides {
				if sl.Kind == spec.KindPicture && sl.Image.Pending() {
					pending = true
				}
			}
		}
	}
	if !pending {
		t.Error("no state showed the made picture's placeholder")
	}
	deck := st.Deck(pictureJob("", art))
	scenes, problems := layout.Layout(deck, layout.Look{})
	if len(problems) > 0 {
		t.Fatalf("problems %v", problems)
	}
	refs := map[string]bool{}
	for _, sc := range scenes {
		for _, e := range sc.Elements {
			if img, ok := e.(*layout.Image); ok {
				refs[img.Ref] = true
			}
		}
	}
	if !refs["file-1"] || !refs["made-A green leaf in sunlight, photograph"] || !refs["figure"] {
		t.Fatalf("placed %v", refs)
	}
}

// A made picture later than its limit leaves its slide in its text
// layout; the presentation is not held for it.
func TestALatePictureLeavesTheSlideInWords(t *testing.T) {
	s := newStandin(t)
	art := &fakeArt{delay: time.Minute}
	j := pictureJob("leaves with pictures", art)
	j.PictureTimeout = 200 * time.Millisecond
	began := time.Now()
	st, err := Run(context.Background(), s.client, j, State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(began) > 10*time.Second {
		t.Fatal("the run waited for the picture")
	}
	if st.Slides[2].Picture != PictureFailed {
		t.Fatalf("slide 3 %+v", st.Slides[2])
	}
	d := st.Deck(j)
	if d.Slides[2].Image != nil {
		t.Fatal("a failed picture is still placed")
	}
	if _, problems := layout.Layout(d, layout.Look{}); len(problems) > 0 {
		t.Fatalf("problems %v", problems)
	}
}

// What the run cannot make is turned to words: a picture not offered, a
// second use of one, more made pictures than allowed, a figure type not
// drawn, and any picture at all with no Art.
func TestOfferedLines(t *testing.T) {
	r := &run{job: pictureJob("x", &fakeArt{})}
	r.job.Offer.Generate = 1
	made := prompt.Line{Kind: spec.KindPicture, Picture: &prompt.Wish{Prompt: "a leaf"}}
	cases := []struct {
		line   prompt.Line
		before []prompt.Line
		want   spec.Kind
	}{
		{prompt.Line{Kind: spec.KindPicture, Picture: &prompt.Wish{File: 1}}, nil, spec.KindPicture},
		{prompt.Line{Kind: spec.KindPicture, Picture: &prompt.Wish{File: 2}}, nil, spec.KindBullets},
		{prompt.Line{Kind: spec.KindPicture, Picture: &prompt.Wish{File: 1}}, []prompt.Line{{Kind: spec.KindPicture, Picture: &prompt.Wish{File: 1}}}, spec.KindBullets},
		{prompt.Line{Kind: spec.KindPicture, Picture: &prompt.Wish{Prompt: "a leaf"}}, nil, spec.KindPicture},
		{prompt.Line{Kind: spec.KindPicture, Picture: &prompt.Wish{Prompt: "a tree"}}, []prompt.Line{made}, spec.KindBullets},
		{prompt.Line{Kind: spec.KindPicture}, nil, spec.KindBullets},
		{prompt.Line{Kind: spec.KindFigure, Figure: "line_chart"}, nil, spec.KindFigure},
		{prompt.Line{Kind: spec.KindFigure, Figure: "mermaid"}, nil, spec.KindBullets},
	}
	for i, c := range cases {
		if got := r.offered(c.line, c.before); got.Kind != c.want {
			t.Errorf("case %d: %s, want %s", i, got.Kind, c.want)
		}
	}
	r.job.Art = nil
	if got := r.offered(prompt.Line{Kind: spec.KindPicture, Picture: &prompt.Wish{File: 1}}, nil); got.Kind != spec.KindBullets {
		t.Errorf("no art: %s", got.Kind)
	}
}

// A figure the model gets wrong is sent back with its type's fields, and
// the second answer is drawn.
func TestABadFigureIsSentBack(t *testing.T) {
	s := newStandin(t)
	art := &fakeArt{}
	st, err := Run(context.Background(), s.client, pictureJob("leaves with pictures and a bad figure", art), State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Slides[3].Calls != 2 || st.Slides[3].Spec.Image == nil || st.Slides[3].Trimmed || st.Slides[3].Failed {
		t.Fatalf("slide 4 %+v", st.Slides[3])
	}
	told := false
	for _, r := range s.server.Requests() {
		if n := len(r.Messages); n > 3 && strings.Contains(r.Messages[n-1].Text(), "Expected for line_chart") {
			told = true
		}
	}
	if !told {
		t.Error("the refusal did not carry the type's fields")
	}
}
