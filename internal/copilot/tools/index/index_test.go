package index

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"hearth/internal/copilot/tool"
	indexsvc "hearth/internal/index"
)

// TestPageCite: a passage on a PDF's page is cited as that page, under
// the book tools' ref, opening the reader there with the words searched
// for; anything else is cited by its document.
func TestPageCite(t *testing.T) {
	pdf := indexsvc.Hit{Kind: "file", Cite: "42", Title: "Guide.pdf", Mime: "application/pdf"}
	ref, title, link, ok := pageCite(pdf, indexsvc.Passage{Page: 7}, " dose & route ")
	if !ok || ref != "42#p7" || title != "Page 7 · Guide.pdf" || link != "/reader/42?page=7&q=dose+%26+route" {
		t.Fatalf("pdf page: %q %q %q %v", ref, title, link, ok)
	}
	book := indexsvc.Passage{Chapter: 12, Title: "The Storm", Text: "all night the kestrels wheeled", Marks: [][2]int{{14, 22}}}
	ref, title, link, ok = pageCite(indexsvc.Hit{Kind: "file", Cite: "9", Title: "Sea.epub", Mime: "application/epub+zip"}, book, "kestrel")
	if !ok || ref != "9#c11" || title != "The Storm · Sea.epub" || link != "/reader/9?chapter=11&q=kestrels&near=all+night+the+kestrels+wheeled" {
		t.Fatalf("book chapter: %q %q %q %v", ref, title, link, ok)
	}
	for name, c := range map[string]struct {
		h indexsvc.Hit
		p indexsvc.Passage
	}{
		"not paged":   {pdf, indexsvc.Passage{Heading: "Intro"}},
		"not a pdf":   {indexsvc.Hit{Kind: "file", Cite: "42", Mime: "text/plain"}, indexsvc.Passage{Page: 2}},
		"mail":        {indexsvc.Hit{Kind: "mail", Cite: "3:abc", Mime: "application/pdf"}, indexsvc.Passage{Page: 2}},
		"odd ref":     {indexsvc.Hit{Kind: "file", Cite: "x/1", Mime: "application/pdf"}, indexsvc.Passage{Page: 2}},
		"missing ref": {indexsvc.Hit{Kind: "file", Mime: "application/pdf"}, indexsvc.Passage{Page: 2}},
	} {
		if _, _, _, ok := pageCite(c.h, c.p, "x"); ok {
			t.Errorf("%s: cited as a page", name)
		}
	}
}

// TestAllowedKinds: the search leaves out every area the person (or
// their organisation's policy) keeps the Copilot out of, mail and the
// calendar's events, tasks and contacts as well as files and notes;
// space pages and rows belong to no switch and stay; with nothing
// switched off the query stays "all".
func TestAllowedKinds(t *testing.T) {
	all := []string{"file", "note", "mail", "event", "task", "contact", "page", "row"}
	off := func(areas ...string) map[string]string {
		s := map[string]string{}
		for _, a := range areas {
			s[tool.PersonOff(a)] = "off"
		}
		return s
	}
	for _, c := range []struct {
		name   string
		kinds  []string
		set    map[string]string
		want   []string
		wantOK bool
	}{
		{"nothing off: all", nil, off(), nil, true},
		{"mail off", nil, off("mail"), []string{"file", "note", "event", "task", "contact", "page", "row"}, true},
		{"calendar off", nil, off("calendar"), []string{"file", "note", "mail", "page", "row"}, true},
		{"every area off: spaces stay", nil, off("files", "notes", "mail", "calendar"), []string{"page", "row"}, true},
		{"mail asked, mail off", []string{"mail"}, off("mail"), []string{}, false},
		{"event asked, files off", []string{"event"}, off("files"), []string{"event"}, true},
		{"contact asked, calendar off", []string{"contact"}, off("calendar"), []string{}, false},
	} {
		got, ok := allowedKinds(c.kinds, all, c.set)
		// nil is the query's own "all"; an empty list is "nothing left".
		if ok != c.wantOK || !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("%s: %v %v, want %v %v", c.name, got, ok, c.want, c.wantOK)
		}
	}
	// A kind nobody has placed yet (a source added later) is left out as
	// soon as any area is off, and searched while none is.
	withNew := append(slices.Clone(all), "widget")
	if got, _ := allowedKinds(nil, withNew, off("mail")); slices.Contains(got, "widget") || !slices.Contains(got, "page") {
		t.Errorf("an unplaced kind with mail off: %v", got)
	}
	if got, ok := allowedKinds(nil, withNew, off()); got != nil || !ok {
		t.Errorf("an unplaced kind with nothing off: %v %v", got, ok)
	}
	if got, ok := allowedKinds([]string{"widget"}, withNew, off("notes")); ok {
		t.Errorf("an unplaced kind asked with an area off: %v", got)
	}
	if l := leftOut(nil, all, off("mail")); !strings.Contains(l, "Not searched: their mail") {
		t.Errorf("left out: %q", l)
	}
	if l := leftOut([]string{"file"}, all, off("mail")); l != "" {
		t.Errorf("files asked, mail off, nothing was left out: %q", l)
	}
	if l := leftOut(nil, all, off()); l != "" {
		t.Errorf("nothing off: %q", l)
	}
	if w := offWords([]string{"mail", "event", "task"}, off("mail", "calendar")); w != "their mail and calendar" {
		t.Errorf("refusal words: %q", w)
	}
}

// TestClipBetweenCharacters: a passage with no spaces is cut between two
// characters, never inside one.
func TestClipBetweenCharacters(t *testing.T) {
	for _, start := range []string{"", "a", "ab"} {
		got := clip(start + strings.Repeat("\u8a9e", passageChars))
		if !utf8.ValidString(got) || len(got) > passageChars+len(" …") || len(got) < passageChars-3 {
			t.Errorf("%d bytes, valid %v", len(got), utf8.ValidString(got))
		}
	}
}
