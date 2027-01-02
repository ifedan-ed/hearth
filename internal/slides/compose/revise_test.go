package compose

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"hearth/internal/llm/llmtest"

	"hearth/internal/slides/layout"
	"hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// made is a presentation made by the stand-in, as a change starts from.
func made(t *testing.T, s *standin, j Job) State {
	t.Helper()
	st, err := Run(context.Background(), s.client, j, State{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func specJSON(sl Slide) string {
	b, _ := json.Marshal(sl)
	return string(b)
}

// A slide written again from the chat is one slide call (or a few, when
// refused), in the kind asked for; every other slide is the same to the
// byte. A slide added goes in its place; one taken out leaves the rest
// as they were; a slide's picture is made anew, or put beside a few
// bullets; a change to a slide that is not there changes nothing.
func TestChanges(t *testing.T) {
	s := newStandin(t)
	art := &fakeArt{}
	j := pictureJob("leaves", art)
	st := made(t, s, j)
	before := s.calls("")

	redone, err := Revise(context.Background(), s.client, j, st, Change{Action: ChangeRedo, Slide: 3, Request: "make it a timeline"})
	if err != nil {
		t.Fatal(err)
	}
	if redone.Slides[2].Spec.Kind != spec.KindTimeline || redone.Outline[2].Kind != spec.KindTimeline {
		t.Fatalf("slide 3 %+v", redone.Slides[2].Spec)
	}
	if calls := s.calls("") - before; calls != 1 {
		t.Errorf("%d model calls for one slide", calls)
	}
	for i := range st.Slides {
		if i != 2 && specJSON(redone.Slides[i]) != specJSON(st.Slides[i]) {
			t.Errorf("slide %d changed", i+1)
		}
	}

	added, err := Revise(context.Background(), s.client, j, redone, Change{Action: ChangeAdd, Slide: 2, Request: "a slide of stats on leaf size"})
	if err != nil {
		t.Fatal(err)
	}
	if len(added.Slides) != len(redone.Slides)+1 || added.Slides[2].Spec.Kind != spec.KindStats || specJSON(added.Slides[3]) != specJSON(redone.Slides[2]) {
		t.Fatalf("added: %d slides, slide 3 %+v", len(added.Slides), added.Slides[2].Spec)
	}

	removed, err := Revise(context.Background(), s.client, j, added, Change{Action: ChangeRemove, Slide: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed.Slides) != len(redone.Slides) || specJSON(removed.Slides[2]) != specJSON(redone.Slides[2]) {
		t.Fatalf("removed: %d slides", len(removed.Slides))
	}

	// Slide 2 is bullets of three: a picture goes beside them.
	pictured, err := Revise(context.Background(), s.client, j, removed, Change{Action: ChangePicture, Slide: 2, Request: "a leaf", Picture: &prompt.Wish{Prompt: "a leaf"}})
	if err != nil {
		t.Fatal(err)
	}
	if sl := pictured.Slides[1]; sl.Spec.Kind != spec.KindPicture || sl.Picture != PictureReady || sl.Image == nil || sl.Image.Ref != "made-a leaf" {
		t.Fatalf("picture: %+v", sl)
	}
	if d := pictured.Deck(j); d.Slides[1].Image == nil {
		t.Fatal("the picture is not placed")
	}

	// Bullets that fill the whole width have no room beside a picture: the
	// change is refused, never made with the text left out.
	full := removed
	full.Slides = append([]Slide(nil), removed.Slides...)
	long := strings.TrimSpace(strings.Repeat("leaves turn light into sugar ", 6))
	full.Slides[1] = Slide{Spec: &spec.Slide{Kind: spec.KindBullets, Title: "Leaves", Bullets: []string{long, long, long, long}}}
	deck := full.Deck(j)
	if _, fit := layout.Slide(deck, 1, j.Look); len(fit) > 0 {
		t.Fatalf("the bullets do not fit as they are: %v", fit)
	}
	if _, err := Revise(context.Background(), s.client, j, full, Change{Action: ChangePicture, Slide: 2, Request: "a leaf", Picture: &prompt.Wish{Prompt: "a leaf"}}); err == nil {
		t.Error("a picture put where the bullets no longer fit")
	}

	if _, err := Revise(context.Background(), s.client, j, st, Change{Action: ChangeRedo, Slide: 40, Request: "x"}); !errors.Is(err, ErrNoSuchSlide) {
		t.Errorf("slide 40: %v", err)
	}
	if _, err := Revise(context.Background(), s.client, j, st, Change{Action: ChangePicture, Slide: 4, Request: "x", Picture: &prompt.Wish{Prompt: "x"}}); err == nil {
		t.Error("a picture put on a diagram")
	}
}

// A slide written again from the chat in another shape was told only
// "never repeat", and a timeline (three to six events) took the next
// slide's points (live, 2026-11-27). Now the rewrite is told the slide's
// own facts, and a written slide that says another slide's point is sent
// back with the point and the slide it belongs to.
func TestARedoneSlideKeepsToItsOwnFacts(t *testing.T) {
	s := newStandin(t)
	j := job("leaves", 6)
	st := made(t, s, j)
	// Slide 4's points, which slide 3 redone may not take.
	four := spec.Slide{Kind: spec.KindBullets, Title: "How water climbs",
		Bullets: []string{"Water climbs from roots through xylem vessels to every leaf", "Stomata close in drought to keep water inside"}, Cites: []int{1}}
	st.Slides[3].Spec = &four
	st.Outline[2].Says = "Chlorophyll absorbs red and blue light; green light is reflected"

	taking := `{"kind":"timeline","title":"A day in a leaf","events":[{"label":"Dawn","text":"Chlorophyll absorbs red and blue light"},` +
		`{"label":"Noon","text":"Water climbs from roots through xylem vessels to the leaf"},{"label":"Dusk","text":"Green light is reflected all day"}],"cites":[1]}`
	own := `{"kind":"timeline","title":"A day in a leaf","events":[{"label":"Dawn","text":"Chlorophyll absorbs red light"},` +
		`{"label":"Noon","text":"Blue light is absorbed most"},{"label":"Dusk","text":"Green light is reflected all day"}],"cites":[1]}`
	var rewrites int
	s.server.Script = func(r llmtest.Request) llmtest.Reply {
		if !strings.Contains(r.Messages[1].Text(), "The person asks to change it") {
			return llmtest.Copilot(r)
		}
		rewrites++
		if len(r.Messages) == 2 {
			return llmtest.Reply{Text: taking}
		}
		return llmtest.Reply{Text: own}
	}
	redone, err := Revise(context.Background(), s.client, j, st, Change{Action: ChangeRedo, Slide: 3, Request: "make it a timeline"})
	if err != nil {
		t.Fatal(err)
	}
	if rewrites != 2 {
		t.Fatalf("%d calls; the repeat was not sent back", rewrites)
	}
	reqs := s.server.Requests()
	last := reqs[len(reqs)-1]
	if task := last.Messages[1].Text(); !strings.Contains(task, "Its facts are those its outline line listed: Chlorophyll absorbs red and blue light") {
		t.Errorf("the rewrite was not told its facts:\n%s", task)
	}
	if fix := last.Messages[len(last.Messages)-1].Text(); !strings.Contains(fix, "repeats slide 4") {
		t.Errorf("the problem sent back: %s", fix)
	}
	if got := Repeats(3, *redone.Slides[2].Spec, map[int]spec.Slide{4: four}); len(got) > 0 {
		t.Errorf("slide 3 still repeats: %v", got)
	}
	if specJSON(redone.Slides[3]) != specJSON(st.Slides[3]) {
		t.Error("slide 4 changed")
	}
}

// The title slide stays one when it is written again, and the presentation
// takes its new name.
func TestTheTitleSlideStaysOne(t *testing.T) {
	s := newStandin(t)
	j := job("leaves", 4)
	st := made(t, s, j)
	var asked string
	s.server.Script = func(r llmtest.Request) llmtest.Reply {
		if !strings.Contains(r.Messages[1].Text(), "The person asks to change it") {
			return llmtest.Copilot(r)
		}
		asked = r.Messages[1].Text()
		if len(r.Messages) == 2 {
			return llmtest.Reply{Text: `{"kind":"section","title":"Leaves"}`}
		}
		return llmtest.Reply{Text: `{"kind":"title","title":"Leaves","subtitle":"In short"}`}
	}
	got, err := Revise(context.Background(), s.client, j, st, Change{Action: ChangeRedo, Slide: 1, Request: "make the title shorter"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "Its kind stays title") {
		t.Errorf("asked: %s", asked)
	}
	if got.Slides[0].Spec.Kind != spec.KindTitle || got.Outline[0].Kind != spec.KindTitle || got.Title != "Leaves" || got.Subtitle != "In short" {
		t.Errorf("%q, %q, slide 1 %+v", got.Title, got.Subtitle, got.Slides[0].Spec)
	}
}
