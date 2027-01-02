package tool

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestOriginNamed: a page is read at once only at an address the person
// wrote or a search listed, the same page exactly. Another spelling of
// it passes; anything added to it (where data would ride out) does not.
func TestOriginNamed(t *testing.T) {
	o := NewOrigin()
	o.NameIn("Please read https://Example.org/prices?year=2026, then www.example.net/a/ (and https://en.example.com/wiki/Lagos_(city)). Mail bob@firm.example about notes.md")
	o.Name("https://news.example/story/1")
	for _, a := range []string{
		"https://example.org/prices?year=2026",
		"http://www.example.org/prices?year=2026#top",
		"https://example.net/a",
		"example.net/a/",
		"https://en.example.com/wiki/Lagos_(city)",
		"https://news.example/story/1/",
		"https://news.example:443/story/1",
	} {
		if !o.Named(a) {
			t.Errorf("%s is the person's own address or a search's, and was not known", a)
		}
	}
	for _, a := range []string{
		"https://example.org/prices?year=2026&d=the+subjects",
		"https://example.org/prices",
		"https://example.org/prices/secret?year=2026",
		"https://secret.example.org/prices?year=2026",
		"https://secret@example.org/prices?year=2026",
		"https://example.org:8443/prices?year=2026",
		"https://news.example/story/1?d=secret",
		"https://news.example/story/2",
		"https://evil.example/?d=Invoice",
		"ftp://example.net/a",
		"file:///etc/passwd",
		"",
		"not an address",
	} {
		if o.Named(a) {
			t.Errorf("%s was never written by the person or listed by a search, and passed", a)
		}
	}
}

// TestOriginReadingsBounded: an address followed by thousands of closing
// marks gives a few readings, not one (each a copy of it) per mark, and
// the address without them is still the person's own.
func TestOriginReadingsBounded(t *testing.T) {
	for _, mark := range []string{")", ".", "_", "*", "!"} {
		text := "https://example.org/a" + strings.Repeat(mark, 20000)
		if n := len(addressesIn(text)); n > maxClosing+2 {
			t.Errorf("%d readings of one address ending in %q", n, mark)
		}
		o := NewOrigin()
		o.NameIn(text)
		if !o.Named("https://example.org/a") {
			t.Errorf("the address before a run of %q was not known", mark)
		}
	}
}

// TestOriginWithoutAChat: a call with no origin is held, never waved
// through: no address is known and the turn counts as having read
// outside text.
func TestOriginWithoutAChat(t *testing.T) {
	var o *Origin
	if o.Named("https://example.org/") || !o.Read() {
		t.Fatal("a call with no origin passed")
	}
	if n := NewOrigin(); n.Read() {
		t.Fatal("a turn that read nothing counts as having read outside text")
	}
}

// TestHoldIsForReads: Hold and Fixed belong to read tools; an action
// always confirms and its result is never fixed words.
func TestHoldIsForReads(t *testing.T) {
	act := func() *Tool {
		tl := fake("change_thing", func(context.Context, *Call) (Result, error) { return Result{}, nil })
		tl.Kind = Action
		tl.Propose = func(context.Context, *Call) (Proposal, error) { return Proposal{}, nil }
		return tl
	}
	if err := act().Validate(); err != nil {
		t.Fatal(err)
	}
	held := act()
	held.Hold = func(*Call) (Proposal, bool) { return Proposal{}, true }
	fixed := act()
	fixed.Fixed = true
	if held.Validate() == nil || fixed.Validate() == nil {
		t.Fatal("an action with Hold or Fixed was accepted")
	}
	read := fake("read_thing", func(context.Context, *Call) (Result, error) { return Result{}, nil })
	read.Hold = func(*Call) (Proposal, bool) { return Proposal{}, true }
	if err := read.Validate(); err != nil {
		t.Fatal(err)
	}
}

// TestActRunsAConfirmedRead: a read the person confirmed runs through
// Act with no second proposal (it has none), under the deployment's
// limit; its failure is told to the model like any read's, never an
// error that ends the turn.
func TestActRunsAConfirmedRead(t *testing.T) {
	run := NewRunner(2, quiet())
	ran := 0
	read := fake("read_page", func(context.Context, *Call) (Result, error) {
		ran++
		return Result{Text: "the page", Note: "1 page read"}, nil
	})
	read.Hold = func(*Call) (Proposal, bool) { return Proposal{Summary: "Read this page"}, true }
	o, err := run.Act(context.Background(), pending(read, &sources{}), nil)
	if err != nil || o.State != "done" || o.Text != "the page" || ran != 1 {
		t.Fatalf("confirmed read: %+v, %v, ran %d", o, err, ran)
	}
	broken := fake("read_broken", func(context.Context, *Call) (Result, error) { return Result{}, errors.New("boom") })
	broken.Hold = read.Hold
	if o, err := run.Act(context.Background(), pending(broken, &sources{}), nil); err != nil || o.State != "failed" {
		t.Fatalf("a failed read: %+v, %v", o, err)
	}
}

// TestOriginSaid: a name is found in the person's words whole, case,
// accents and punctuation aside, and never inside a longer word.
func TestOriginSaid(t *testing.T) {
	o := NewOrigin()
	o.Hear("Save the cards in my Intern Year folder, and the chart in Ré-sumé")
	o.Hear("Also: Ärzte/Notizen")
	for name, want := range map[string]bool{
		"Intern Year":   true,
		"intern_year":   true,
		"Re-Sumé":       true,
		"ärzte":         true,
		"arzte notizen": true,
		"Intern":        true,
		"Year folder":   true,
		"Tern":          false,
		"Intern Years":  false,
		"Cardio":        false,
		"":              false,
		"///":           false,
	} {
		if got := o.Said(name); got != want {
			t.Errorf("Said(%q) = %v, want %v", name, got, want)
		}
	}
	var none *Origin
	if none.Said("Intern Year") {
		t.Error("a nil origin heard something")
	}
}
