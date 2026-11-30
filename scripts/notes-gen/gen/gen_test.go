package gen

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"hearth/internal/notes/doc"
)

// standardHash pins the standard world of seed 1. A change to the
// generator that alters any byte changes it: raise Version, and update
// this (step N1's migration tests may hold results for the old one).
const standardHash = "705918d63d4b1c3ba1924c6022f0cc5d5ee12579332a3e90d9c6cb594668fff5"

func TestSameSeedSameWorld(t *testing.T) {
	spec := Spec{Seed: 1, Standard: true, LongBlocks: []int{50}, BigPages: 300, BigSections: 3}
	a, b := Generate(spec), Generate(spec)
	if a.Hash() != b.Hash() {
		t.Fatal("two runs of one Spec made different worlds")
	}
	spec.Seed = 2
	if Generate(spec).Hash() == a.Hash() {
		t.Fatal("another seed made the same world")
	}
}

func TestStandardHashPinned(t *testing.T) {
	if h := Generate(Spec{Seed: 1, Standard: true}).Hash(); h != standardHash {
		t.Fatalf("the standard world of seed 1 changed: %s (pinned %s); raise Version and update standardHash", h, standardHash)
	}
}

// resourceRef finds the resource files a page points at.
var resourceRef = regexp.MustCompile(`\.\./_resources/([^)\s]+)\)`)

// TestWorldIsSound: every page parses, names are ones Files and Notes
// accept, titles are unique in a section, ids unique, every link points
// at a page of the world (but the one deliberately broken link), every
// resource a page shows exists, and placements name real sections.
func TestWorldIsSound(t *testing.T) {
	w := Generate(Spec{Seed: 1, Standard: true, LongBlocks: []int{50, 300}, BigPages: 500, BigSections: 4})
	ids := map[string]bool{}
	sections := map[string]bool{}
	for _, nb := range w.Notebooks {
		for _, s := range nb.Sections {
			sections[nb.Name+"/"+s.Name] = true
			for _, p := range s.Pages {
				if p.ID != "" {
					if ids[p.ID] {
						t.Errorf("id %s twice", p.ID)
					}
					ids[p.ID] = true
				}
			}
		}
	}
	traits := map[string]bool{}
	for _, nb := range w.Notebooks {
		res := map[string]bool{}
		for _, r := range nb.Resources {
			res[r.Name] = true
		}
		for _, s := range nb.Sections {
			titles := map[string]bool{}
			for _, p := range s.Pages {
				for _, name := range []string{nb.Name, s.Name, p.Title + ".md"} {
					if name == "" || strings.ContainsAny(name, "/\\\x00\n\r") || len(name) > 250 || strings.HasPrefix(name, ".") || strings.TrimSpace(name) != name {
						t.Errorf("%q: a name Files or Notes would refuse", name)
					}
				}
				if titles[strings.ToLower(p.Title)] {
					t.Errorf("%s/%s: %q twice", nb.Name, s.Name, p.Title)
				}
				titles[strings.ToLower(p.Title)] = true
				m, d := doc.Parse(p.Content)
				if m.ID != p.ID {
					t.Errorf("%q: front matter id %q, world says %q", p.Title, m.ID, p.ID)
				}
				for _, l := range doc.NoteIDs(d) {
					if !ids[l] && p.Title != "Broken link" {
						t.Errorf("%q links to %s, not in the world", p.Title, l)
					}
				}
				for _, ref := range resourceRef.FindAllSubmatch(p.Content, -1) {
					if !res[string(ref[1])] {
						t.Errorf("%q shows %s, not in %s's resources", p.Title, ref[1], nb.Name)
					}
				}
				for _, where := range p.AlsoIn {
					if !sections[where] {
						t.Errorf("%q filed in %q, no such section", p.Title, where)
					}
				}
				for _, x := range p.Traits {
					traits[x] = true
				}
				if p.Origin == "editor" {
					// Hearth's own form: reading and writing again changes nothing.
					if again := doc.Render(m, d); !bytes.Equal(again, p.Content) {
						t.Errorf("%q is not in the converter's form", p.Title)
					}
				}
			}
		}
	}
	for _, want := range []string{"crlf", "bom", "no-front-matter", "footnotes", "reference-links", "html", "obsidian", "logseq", "tabs", "empty"} {
		if !traits[want] {
			t.Errorf("no page with the trait %q", want)
		}
	}
	if _, p, ok := w.Find("Long pages", "Long 300 blocks"); !ok || p.Blocks != 300 {
		t.Errorf("the 300-block page has %d blocks", p.Blocks)
	}
	if pages, _ := w.Count(); pages < 500 {
		t.Errorf("only %d pages", pages)
	}
}

// TestBigNotebookShape: the sections halve, the needles are where the
// package says.
func TestBigNotebookShape(t *testing.T) {
	w := Generate(Spec{Seed: 3, BigPages: 2000, BigSections: 4})
	nb := w.Notebooks[0]
	var sizes []int
	rare, common := 0, 0
	for _, s := range nb.Sections {
		sizes = append(sizes, len(s.Pages))
		for _, p := range s.Pages {
			rare += bytes.Count(p.Content, []byte(NeedleRare))
			common += bytes.Count(p.Content, []byte(NeedleCommon))
		}
	}
	if got := sizes; got[0] != 1000 || got[1] != 500 || got[2] != 250 || got[3] != 250 {
		t.Errorf("section sizes %v", got)
	}
	if rare != 2 || common != 2000/97 {
		t.Errorf("needles: %d rare, %d common", rare, common)
	}
}

// TestSaltChangesIDsOnly: a salt gives every page a new id and leaves
// the rest of the world as it was (titles, block counts, links' shape).
func TestSaltChangesIDsOnly(t *testing.T) {
	a := Generate(Spec{Seed: 1, Standard: true})
	b := Generate(Spec{Seed: 1, Standard: true, IDSalt: "nina"})
	for i, nb := range a.Notebooks {
		for j, s := range nb.Sections {
			for k, p := range s.Pages {
				q := b.Notebooks[i].Sections[j].Pages[k]
				if p.Title != q.Title || p.Blocks != q.Blocks || len(p.Links) != len(q.Links) {
					t.Fatalf("%q differs beyond its id", p.Title)
				}
				if p.ID != "" && p.ID == q.ID {
					t.Fatalf("%q kept its id under a salt", p.Title)
				}
				if p.ID != "" && string(bytesReplaceID(q.Content, q.ID, p.ID)) != string(p.Content) && len(p.Links) == 0 {
					t.Fatalf("%q: content differs beyond its id", p.Title)
				}
			}
		}
	}
}

func bytesReplaceID(b []byte, from, to string) []byte {
	return bytes.ReplaceAll(b, []byte(from), []byte(to))
}
