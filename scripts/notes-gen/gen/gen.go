// Package gen makes notebooks for Notes' tests and benchmarks: generated
// content only, never anyone's real notes, and the same bytes every time
// for the same Spec.
//
// What it makes is what today's Notes holds (docs/notes-v2.md, B10: the
// migration of step N1 is proven against these): notebooks, sections and
// pages as Markdown files under /Notebooks, with pictures, ink, sketches
// and attachments in each notebook's _resources folder; links between
// pages in today's form ([text](note:<id>)), in rings, chains, a star and
// to a page that does not exist; pages filed in a second section
// ("Also file in"), colours on notebooks and sections, a page order that
// differs from the order of making; OneNote-style subpage levels
// (onenote-level in the front matter, as the importer writes it); names
// with Unicode and awkward characters; pages written by other tools (CRLF
// line endings, a byte-order mark, no front matter, footnotes, reference
// links, raw HTML, setext headings, tabs); and, on request, a notebook of
// many pages and pages of many blocks.
//
// Two kinds of page, because the migration must treat both right: an
// "editor" page is in the exact form Hearth's converter writes (its
// Markdown passed through internal/notes/doc), as if typed in Notes; an
// "outside" page keeps the bytes another tool wrote, which today's first
// keystroke would reformat and v2 must keep.
//
// Determinism: every choice comes from one PCG stream seeded from
// Spec.Seed (math/rand/v2's PCG is specified, so the stream is the same
// on every Go version and machine), dates are counted from a fixed day,
// and nothing reads the clock or the environment. gen_test.go pins the
// hash of the standard world, so a change that alters the output is seen;
// such a change bumps Version, which goes into the manifest.
//
// Putting a world into a Hearth is Apply's job (apply.go), through a
// Target: the HTTP API (scripts/notes-gen's load command, the browser
// specs) or the services in-process (servicetarget, the Go tests).
package gen

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"path"
	"time"
)

// Version names the generator's output: raised whenever the same Spec
// would make different bytes, so a manifest says which generator made it.
// 3: editor pages in the writer's form of syntax v2 (step N1 escapes
// only what would read as syntax: "#tag" at a line's start stays).
const Version = 3

// Spec says what to make. The zero Spec makes nothing; Presets name the
// usual ones.
type Spec struct {
	Seed int64 `json:"seed"`
	// Standard: three notebooks with every kind of block, link,
	// placement, colour, order, subpage level, name and file shape.
	Standard bool `json:"standard"`
	// LongBlocks: one page per number, in the notebook "Long pages", of
	// that many top-level blocks (paragraphs, headings, lists, tables,
	// code, quotes, pictures, ink).
	LongBlocks []int `json:"longBlocks,omitempty"`
	// BigPages: a notebook "Archive" of this many pages over BigSections
	// sections, each section half the size of the one before (so listings
	// are measured at several sizes at once). 0 makes none.
	BigPages    int `json:"bigPages,omitempty"`
	BigSections int `json:"bigSections,omitempty"`
	// IDSalt changes the pages' ids and nothing else. Hearth's page ids
	// are unique across the server (a second file claiming an id is given
	// a new one), so a world loaded into several accounts of one test
	// server needs a salt per account (the browser specs use the
	// username); empty keeps the ids of the seed alone.
	IDSalt string `json:"idSalt,omitempty"`
}

// Presets are the Specs the tools and docs name. "all" is what step N1's
// migration tests start from.
var Presets = map[string]Spec{
	"standard": {Standard: true},
	"long":     {LongBlocks: []int{50, 300, 5000}},
	"big":      {BigPages: 10000, BigSections: 6},
	"all":      {Standard: true, LongBlocks: []int{50, 300, 5000}, BigPages: 10000, BigSections: 6},
}

// World is everything made: notebooks with their sections and pages, and
// each notebook's resource files.
type World struct {
	Spec      Spec       `json:"spec"`
	Version   int        `json:"version"`
	Notebooks []Notebook `json:"notebooks"`
}

// Notebook is a folder /Notebooks/<Name>. Its first section is always
// "General", as Notes makes one with every notebook.
type Notebook struct {
	Name      string     `json:"name"`
	Color     string     `json:"color,omitempty"`
	Sections  []Section  `json:"sections"`
	Resources []Resource `json:"resources,omitempty"`
}

// Section is a folder of pages in a notebook.
type Section struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	Pages []Page `json:"pages"`
}

// Page is one page file.
type Page struct {
	// ID is the page's hearth-id; empty for a page written without front
	// matter (Hearth gives it one when it is first indexed).
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
	// Content is the file's bytes, exactly.
	Content []byte `json:"-"`
	// Origin is "editor" (Hearth's converter's form) or "outside".
	Origin string `json:"origin"`
	// Position, when not zero, is set through Notes after the page is
	// written (today's order lives in the database).
	Position float64 `json:"position,omitempty"`
	// AlsoIn are sections this page is also filed in, as
	// "Notebook/Section".
	AlsoIn []string `json:"alsoIn,omitempty"`
	// Blocks is the number of top-level blocks in the page's body.
	Blocks int `json:"blocks"`
	// Links are the page ids this page links to, in order, each once.
	Links []string `json:"links,omitempty"`
	// Level is the OneNote subpage level written in the front matter
	// (1 to 3); 0 when the page has none.
	Level int `json:"level,omitempty"`
	// Traits name the shapes of file this page exercises (crlf, bom,
	// no-front-matter, footnotes, html, ...), for tests that pick by them.
	Traits []string `json:"traits,omitempty"`
}

// Resource is a file in a notebook's _resources folder.
type Resource struct {
	Name string `json:"name"`
	Data []byte `json:"-"`
}

// PagePath is a page's path in its owner's Files.
func PagePath(nb, sec string, p Page) string {
	return path.Join("/Notebooks", nb, sec, p.Title+".md")
}

// Generate makes the world a Spec describes.
func Generate(spec Spec) World {
	g := newGen(spec.Seed, spec.IDSalt)
	w := World{Spec: spec, Version: Version}
	if spec.Standard {
		w.Notebooks = append(w.Notebooks, g.standard()...)
	}
	if len(spec.LongBlocks) > 0 {
		w.Notebooks = append(w.Notebooks, g.long(spec.LongBlocks))
	}
	if spec.BigPages > 0 {
		w.Notebooks = append(w.Notebooks, g.big(spec.BigPages, max(1, spec.BigSections)))
	}
	return w
}

// Hash is a digest of every file the world holds (paths and bytes), and
// of what lives outside the files (positions, placements, colours): two
// runs of the same Spec give the same hash.
func (w World) Hash() string {
	h := sha256.New()
	for _, nb := range w.Notebooks {
		fmt.Fprintf(h, "nb %q %q\n", nb.Name, nb.Color)
		for _, r := range nb.Resources {
			fmt.Fprintf(h, "res %q %d\n", r.Name, len(r.Data))
			h.Write(r.Data)
		}
		for _, s := range nb.Sections {
			fmt.Fprintf(h, "sec %q %q\n", s.Name, s.Color)
			for _, p := range s.Pages {
				fmt.Fprintf(h, "page %q %q %v %q %d\n", p.Title, p.ID, p.Position, p.AlsoIn, len(p.Content))
				h.Write(p.Content)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Count is how many pages and resource files the world holds.
func (w World) Count() (pages, resources int) {
	for _, nb := range w.Notebooks {
		resources += len(nb.Resources)
		for _, s := range nb.Sections {
			pages += len(s.Pages)
		}
	}
	return pages, resources
}

// Find returns the page of the given title in the named notebook, for
// tests that need one page by name.
func (w World) Find(notebook, title string) (Section, Page, bool) {
	for _, nb := range w.Notebooks {
		if nb.Name != notebook {
			continue
		}
		for _, s := range nb.Sections {
			for _, p := range s.Pages {
				if p.Title == title {
					return s, p, true
				}
			}
		}
	}
	return Section{}, Page{}, false
}

// gen is one generation run: the random stream and the day counter.
type gen struct {
	r *rand.Rand
	// ids is a stream of its own, so the salt changes the ids only.
	idr *rand.Rand
	day time.Time
	// ids already handed out (a 122-bit collision is not expected, but a
	// duplicate would make two files claim one page, so it is checked).
	ids map[string]bool
}

func newGen(seed int64, salt string) *gen {
	h := sha256.Sum256([]byte(salt))
	return &gen{
		r:   rand.New(rand.NewPCG(uint64(seed), 0x6e6f746573)),
		idr: rand.New(rand.NewPCG(uint64(seed), binary.BigEndian.Uint64(h[:8]))),
		day: time.Date(2025, 1, 6, 8, 0, 0, 0, time.UTC), ids: map[string]bool{},
	}
}

// id is a random (version 4 shaped) UUID from the stream.
func (g *gen) id() string {
	for {
		var b [16]byte
		for i := range b {
			b[i] = byte(g.idr.UintN(256))
		}
		b[6] = b[6]&0x0f | 0x40
		b[8] = b[8]&0x3f | 0x80
		h := hex.EncodeToString(b[:])
		s := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
		if !g.ids[s] {
			g.ids[s] = true
			return s
		}
	}
}

// created is the next page's creation time: a few hours after the last.
func (g *gen) created() time.Time {
	g.day = g.day.Add(time.Duration(1+g.r.IntN(300)) * time.Minute)
	return g.day
}

// pick is one of xs.
func pick[T any](g *gen, xs []T) T { return xs[g.r.IntN(len(xs))] }
