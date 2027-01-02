package notes_test

// Sections moved to another notebook and merged: files, pictures, colour,
// order, pages filed elsewhere, and above all the links by name.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/notes/doc"
	"hearth/scripts/notes-gen/gen"
)

type sectionsBench struct {
	*bench
	t *testing.T
}

func (b sectionsBench) mk(p string) files.Node {
	b.t.Helper()
	n, err := b.files.Mkdir(context.Background(), b.u, p)
	if err != nil {
		b.t.Fatalf("%s: %v", p, err)
	}
	return n
}

// lands is where the first link of the page at p leads: the page's title
// and section, by the index and by its name alone (as a reindex or
// another tool reads the file).
func (b sectionsBench) lands(p, target string) string {
	b.t.Helper()
	ctx := context.Background()
	n, err := b.files.Stat(ctx, b.u, p)
	if err != nil {
		b.t.Fatalf("%s: %v", p, err)
	}
	from, err := b.notes.PageByFile(ctx, b.u, n.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	id, err := b.notes.ResolveFrom(ctx, b.u, from, target)
	if err != nil || id == "" {
		return "nowhere"
	}
	to, err := b.notes.Page(ctx, b.u, id)
	if err != nil {
		b.t.Fatal(err)
	}
	return to.Notebook.Name + "/" + to.Section.Name + "/" + to.Title
}

func (b sectionsBench) has(p, want string) {
	b.t.Helper()
	if got := read(b.t, b.bench, p); !strings.Contains(got, want) {
		b.t.Errorf("%s has not %q:\n%s", p, want, got)
	}
}

func TestMoveSection(t *testing.T) {
	b := sectionsBench{newBench(t, gen.Spec{Seed: 5, Standard: true}), t}
	ctx := context.Background()
	b.mk("/Notebooks/Aa")
	bb := b.mk("/Notebooks/Bb")
	trips := b.mk("/Notebooks/Aa/Trips")
	b.mk("/Notebooks/Aa/Rest")
	b.mk("/Notebooks/Aa/_resources")
	b.mk("/Notebooks/Bb/Trips")
	put(t, b.bench, "/Notebooks/Aa/_resources/1234-map.png", "picture")
	put(t, b.bench, "/Notebooks/Aa/_notebook.json", `{"sections":{"Trips":{"color":"#c62828"},"Rest":{"color":"#2e7d32"}},"mine":1}`)
	put(t, b.bench, "/Notebooks/Aa/Trips/Zlagos.md", "See [[Zpacking]], [[Trips/Zoslo|the north]] and [[Rest/Zhome#Door]].\n\n![](../_resources/1234-map.png)\n")
	put(t, b.bench, "/Notebooks/Aa/Trips/Zoslo.md", "Cold.\n")
	put(t, b.bench, "/Notebooks/Aa/Rest/Zpacking.md", "Socks for [[Zoslo]] and ![[Trips/Zlagos|small]].\n")
	put(t, b.bench, "/Notebooks/Aa/Rest/Zhome.md", "---\nalso-in: [\"Aa/Trips\"]\n---\nNo links, `[[Zoslo]]` in code.\n")
	// The other notebook has a Zoslo of its own, linked by its name, and a
	// section of the moved one's name.
	put(t, b.bench, "/Notebooks/Bb/Trips/Zoslo.md", "The other.\n")
	put(t, b.bench, "/Notebooks/Bb/Trips/Zlist.md", "To [[Zoslo]].\n")
	home := read(t, b.bench, "/Notebooks/Aa/Rest/Zhome.md")

	sec, err := b.notes.MoveSection(ctx, b.u, trips.ID, bb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sec.Name != "Trips (2)" || sec.ID != trips.ID {
		t.Fatalf("moved as %+v", sec)
	}
	dir := "/Notebooks/Bb/Trips (2)/"
	// In the page that moved: to a page left behind, as written while its
	// name is the only one of its kind; to one that came along but whose
	// name is another's here; and by a path, its anchor kept.
	b.has(dir+"Zlagos.md", "[[Zpacking]]")
	b.has(dir+"Zlagos.md", "[[Trips (2)/Zoslo|the north]]")
	b.has(dir+"Zlagos.md", "[[Aa/Rest/Zhome#Door|")
	// In pages elsewhere, to pages that moved; an embed keeps its words.
	b.has("/Notebooks/Aa/Rest/Zpacking.md", "[[Bb/Trips (2)/Zoslo|Zoslo]]")
	b.has("/Notebooks/Aa/Rest/Zpacking.md", "![[Bb/Trips (2)/Zlagos|small]]")
	// A name that was the only one of its kind there is so no longer.
	b.has("/Notebooks/Bb/Trips/Zlist.md", "[[Trips/Zoslo|Zoslo]]")
	for _, c := range [][3]string{
		{dir + "Zlagos.md", "Trips (2)/Zoslo", "Bb/Trips (2)/Zoslo"},
		{dir + "Zlagos.md", "Zpacking", "Aa/Rest/Zpacking"},
		{"/Notebooks/Aa/Rest/Zpacking.md", "Bb/Trips (2)/Zoslo", "Bb/Trips (2)/Zoslo"},
		{"/Notebooks/Bb/Trips/Zlist.md", "Trips/Zoslo", "Bb/Trips/Zoslo"},
	} {
		if got := b.lands(c[0], c[1]); got != c[2] {
			t.Errorf("%s in %s leads to %s, want %s", c[1], c[0], got, c[2])
		}
	}
	// The picture, the colours, and the page filed in the section.
	if got := read(t, b.bench, "/Notebooks/Bb/_resources/1234-map.png"); got != "picture" {
		t.Errorf("the picture: %q", got)
	}
	b.has("/Notebooks/Bb/_notebook.json", "#c62828")
	if got := read(t, b.bench, "/Notebooks/Aa/_notebook.json"); strings.Contains(got, "Trips") || !strings.Contains(got, "#2e7d32") || !strings.Contains(got, `"mine": 1`) {
		t.Errorf("the settings left behind:\n%s", got)
	}
	want := strings.Replace(home, "Aa/Trips", "Bb/Trips (2)", 1)
	if got := read(t, b.bench, "/Notebooks/Aa/Rest/Zhome.md"); !strings.HasSuffix(got, "No links, `[[Zoslo]]` in code.\n") || !strings.Contains(got, `also-in: ["Bb/Trips (2)"]`) {
		t.Errorf("the page filed there:\n%s\nwant\n%s", got, want)
	}
	// The index built from the files alone says the same.
	if rep, err := b.notes.Reindex(ctx, b.u); err != nil || len(rep.Failed) > 0 {
		t.Fatalf("reindex: %v %v", err, rep.Failed)
	}
	if got := b.lands("/Notebooks/Aa/Rest/Zpacking.md", "Bb/Trips (2)/Zoslo"); got != "Bb/Trips (2)/Zoslo" {
		t.Errorf("after a reindex the link leads to %s", got)
	}

	// Refused: into a diary, and the default folder.
	d, err := b.notes.CreateNotebookOf(ctx, b.u, "Diary", notes.KindDiary)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.notes.MoveSection(ctx, b.u, sec.ID, d.ID); err == nil {
		t.Error("a section went into a diary")
	}
	def, err := b.notes.DefaultFolder(ctx, b.u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.notes.MoveSection(ctx, b.u, def.SectionID, bb.ID); err == nil {
		t.Error("the default folder was moved")
	}
}

// A subpage's pictures are kept by its section: moved to another section of
// the same notebook, or to the top of its own, it still shows them.
func TestMoveSubpageKeepsPictures(t *testing.T) {
	b := sectionsBench{newBench(t, gen.Spec{Seed: 5, Standard: true}), t}
	ctx := context.Background()
	b.mk("/Notebooks/Aa")
	one, two := b.mk("/Notebooks/Aa/One"), b.mk("/Notebooks/Aa/Two")
	b.mk("/Notebooks/Aa/One/Zplan")
	put(t, b.bench, "/Notebooks/Aa/One/Zplan.md", "The plan.\n")
	for i, to := range []int64{two.ID, one.ID} {
		name := fmt.Sprintf("Zdose %d", i)
		p := "/Notebooks/Aa/One/Zplan/" + name + ".md"
		put(t, b.bench, p, "Under it.\n")
		n, err := b.files.Stat(ctx, b.u, p)
		if err != nil {
			t.Fatal(err)
		}
		id, err := b.notes.PageByFile(ctx, b.u, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		pic, err := b.notes.AddResource(ctx, b.u, id, "x.png", strings.NewReader("picture"), 7)
		if err != nil {
			t.Fatal(err)
		}
		pg, err := b.notes.Page(ctx, b.u, id)
		if err != nil {
			t.Fatal(err)
		}
		pg.Doc.Content = append(pg.Doc.Content, &doc.Node{Type: "image", Attrs: map[string]any{"src": pic.Src}})
		if _, err := b.notes.SavePage(ctx, b.u, id, notes.NoteSave{Doc: pg.Doc}); err != nil {
			t.Fatal(err)
		}
		pg, err = b.notes.ChangePage(ctx, b.u, id, notes.NotePageChange{SectionID: to})
		if err != nil {
			t.Fatal(err)
		}
		if got := read(t, b.bench, path.Join(path.Dir(pg.Path), pic.Src)); got != "picture" {
			t.Errorf("%s moved to %s: the picture is %q", name, pg.Path, got)
		}
	}
}

// A page that gets another name, or goes to another section, takes its
// subpages along: they stay under it and show their pictures.
func TestPageTakesSubpages(t *testing.T) {
	b := sectionsBench{newBench(t, gen.Spec{Seed: 5, Standard: true}), t}
	ctx := context.Background()
	b.mk("/Notebooks/Aa")
	home := b.mk("/Notebooks/Aa/Home")
	b.mk("/Notebooks/Aa/Home/Zasthma")
	b.mk("/Notebooks/Aa/Home/Zasthma/Zacute")
	b.mk("/Notebooks/Aa/Home/Zgroup") // a folder with no page of its name
	b.mk("/Notebooks/B_")
	away := b.mk("/Notebooks/B_/Away")
	put(t, b.bench, "/Notebooks/Aa/Home/Zasthma.md", "The page.\n")
	put(t, b.bench, "/Notebooks/Aa/Home/Zasthma/Zacute.md", "Under it.\n")
	put(t, b.bench, "/Notebooks/Aa/Home/Zasthma/Zacute/Zdose.md", "Under that.\n")
	put(t, b.bench, "/Notebooks/Aa/Home/Zgroup/Zother.md", "Elsewhere.\n")
	id := func(p string) string {
		t.Helper()
		n, err := b.files.Stat(ctx, b.u, p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		id, err := b.notes.PageByFile(ctx, b.u, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	page := id("/Notebooks/Aa/Home/Zasthma.md")
	pics := map[string]string{}
	for _, p := range []string{"/Notebooks/Aa/Home/Zasthma/Zacute.md", "/Notebooks/Aa/Home/Zasthma/Zacute/Zdose.md"} {
		kid := id(p)
		pic, err := b.notes.AddResource(ctx, b.u, kid, "x.png", strings.NewReader("picture"), 7)
		if err != nil {
			t.Fatal(err)
		}
		pg, err := b.notes.Page(ctx, b.u, kid)
		if err != nil {
			t.Fatal(err)
		}
		pg.Doc.Content = append(pg.Doc.Content, &doc.Node{Type: "image", Attrs: map[string]any{"src": pic.Src}})
		if _, err := b.notes.SavePage(ctx, b.u, kid, notes.NoteSave{Doc: pg.Doc}); err != nil {
			t.Fatal(err)
		}
		pics[kid] = pic.Src
	}
	shown := func(section int64, want string) {
		t.Helper()
		list, err := b.notes.Pages(ctx, b.u, section)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range list {
			if src, ok := pics[p.ID]; ok {
				pg, err := b.notes.Page(ctx, b.u, p.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got := read(t, b.bench, path.Join(path.Dir(pg.Path), src)); got != "picture" {
					t.Errorf("%s: the picture is %q", pg.Path, got)
				}
			}
			if p.Title != "Zother" {
				out = append(out, fmt.Sprint(p.Title, " ", p.Level))
			}
		}
		if got := strings.Join(out, ", "); got != want {
			t.Errorf("the section lists %q, want %q", got, want)
		}
	}
	shown(home.ID, "Zasthma 0, Zacute 1, Zdose 2")
	recent, err := b.notes.Recent(ctx, b.u, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recent {
		if _, ok := pics[r.ID]; ok && (r.Notebook != "Aa" || r.Section != "Home") {
			t.Errorf("%s is listed in %s › %s", r.Title, r.Notebook, r.Section)
		}
	}
	for _, step := range []struct {
		change notes.NotePageChange
		in     int64
		want   string
	}{
		{notes.NotePageChange{Title: "Zallergy"}, home.ID, "Zallergy 0, Zacute 1, Zdose 2"},
		{notes.NotePageChange{Title: "Zgroup"}, home.ID, "Zgroup (2) 0, Zacute 1, Zdose 2"},
		{notes.NotePageChange{SectionID: away.ID}, away.ID, "Zgroup (2) 0, Zacute 1, Zdose 2"},
	} {
		if _, err := b.notes.ChangePage(ctx, b.u, page, step.change); err != nil {
			t.Fatal(err)
		}
		shown(step.in, step.want)
	}
	shown(home.ID, "")
}

// A page filed in a section of another place stays filed there when the
// section, and when its notebook, gets another name.
func TestRenameKeepsPagesFiled(t *testing.T) {
	b := sectionsBench{newBench(t, gen.Spec{Seed: 5, Standard: true}), t}
	ctx := context.Background()
	b.mk("/Notebooks/Aa")
	home := b.mk("/Notebooks/Aa/Home")
	nb := b.mk("/Notebooks/B_")
	sec := b.mk("/Notebooks/B_/Trips")
	b.mk("/Notebooks/Bx")
	b.mk("/Notebooks/Bx/Trips")
	put(t, b.bench, "/Notebooks/Aa/Home/Zlist.md", "---\nalso-in: [\"B_/Trips\", \"Bx/Trips\"]\n---\nSocks.\n")
	if _, err := b.notes.Pages(ctx, b.u, home.ID); err != nil {
		t.Fatal(err)
	}
	filed := func(want string) {
		t.Helper()
		b.has("/Notebooks/Aa/Home/Zlist.md", `also-in: [`+want+`, "Bx/Trips"]`)
		list, err := b.notes.Pages(ctx, b.u, sec.ID)
		if err != nil || len(list) != 1 || !list[0].Placed {
			t.Errorf("the section lists %+v (%v)", list, err)
		}
	}
	filed(`"B_/Trips"`)
	if _, err := b.notes.UpdateFolder(ctx, b.u, sec.ID, "section", notes.NoteStyle{Name: "Journeys"}); err != nil {
		t.Fatal(err)
	}
	filed(`"B_/Journeys"`)
	if _, err := b.notes.UpdateFolder(ctx, b.u, nb.ID, "notebook", notes.NoteStyle{Name: "Cc"}); err != nil {
		t.Fatal(err)
	}
	filed(`"Cc/Journeys"`)
}

func TestMergeSections(t *testing.T) {
	b := sectionsBench{newBench(t, gen.Spec{Seed: 5, Standard: true}), t}
	ctx := context.Background()
	b.mk("/Notebooks/Aa")
	b.mk("/Notebooks/Bb")
	one, two := b.mk("/Notebooks/Aa/One"), b.mk("/Notebooks/Bb/Two")
	b.mk("/Notebooks/Aa/One/Zplan")
	b.mk("/Notebooks/Aa/One/_resources")
	put(t, b.bench, "/Notebooks/Aa/One/_resources/77-x.png", "deep")
	put(t, b.bench, "/Notebooks/Aa/One/loose.txt", "kept")
	put(t, b.bench, "/Notebooks/Aa/One/Zplan.md", "---\norder: \"1\"\n---\nMine, see [[Zother]].\n")
	put(t, b.bench, "/Notebooks/Aa/One/Zplan/Zdetail.md", "Under it.\n")
	put(t, b.bench, "/Notebooks/Aa/One/Zother.md", "---\norder: \"2\"\n---\nTo [[Zplan]] and [[Zdetail]].\n")
	put(t, b.bench, "/Notebooks/Bb/Two/Zplan.md", "Theirs.\n")
	put(t, b.bench, "/Notebooks/Bb/Two/Zlast.md", "---\nalso-in: [\"Aa/One\"]\n---\n[[Zplan]]\n")

	sec, err := b.notes.MergeSection(ctx, b.u, one.ID, two.ID)
	if err != nil || sec.ID != two.ID {
		t.Fatalf("merged into %+v: %v", sec, err)
	}
	if _, err := b.files.Stat(ctx, b.u, one.Path); err == nil {
		t.Error("the empty section is still there")
	}
	dir := "/Notebooks/Bb/Two/"
	b.has(dir+"Zplan.md", "Theirs.")
	b.has(dir+"Zplan (2).md", "Mine, see [[Zother]].")
	b.has(dir+"Zplan (2)/Zdetail.md", "Under it.")
	b.has(dir+"loose.txt", "kept")
	b.has(dir+"_resources/77-x.png", "deep")
	b.has(dir+"Zother.md", "To [[Zplan (2)|Zplan]] and [[Zdetail]].")
	b.has(dir+"Zlast.md", "[[Zplan]]")
	if got := b.lands(dir+"Zlast.md", "Zplan"); got != "Bb/Two/Zplan" {
		t.Errorf("the plan already there is now %s", got)
	}
	if got := read(t, b.bench, dir+"Zlast.md"); strings.Contains(got, "Aa/One") || strings.Contains(got, "Bb/Two") {
		t.Errorf("a page filed in the section it lives in:\n%s", got)
	}
	// The pages there, then the others in their order.
	list, err := b.notes.Pages(ctx, b.u, two.ID)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, p := range list {
		titles = append(titles, p.Title)
	}
	if got := strings.Join(titles[2:], "|"); len(titles) != 5 || got != "Zplan (2)|Zdetail|Zother" {
		t.Errorf("the merged list: %v", titles)
	}
	if _, err := b.notes.MergeSection(ctx, b.u, two.ID, two.ID); err == nil {
		t.Error("a section was merged with itself")
	}
}

// tree is every file and folder under dir, each file with its text.
func (b sectionsBench) tree(dir string) string {
	b.t.Helper()
	var out []string
	var walk func(p string)
	walk = func(p string) {
		_, children, err := b.files.List(context.Background(), b.u, p)
		if err != nil {
			b.t.Fatalf("%s: %v", p, err)
		}
		for _, c := range children {
			if c.IsDir {
				out = append(out, c.Path+"/")
				walk(c.Path)
			} else {
				out = append(out, c.Path+" "+strconv.Quote(read(b.t, b.bench, c.Path)))
			}
		}
	}
	walk(dir)
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// TestMergeSectionsWhole: a merge that one file stops leaves both sections
// as they were, and works once the file is free; names that clash, by
// case too, are numbered past every other name.
func TestMergeSectionsWhole(t *testing.T) {
	b := sectionsBench{newBench(t, gen.Spec{Seed: 5, Standard: true}), t}
	ctx := context.Background()
	b.mk("/Notebooks/Aa")
	one, two := b.mk("/Notebooks/Aa/One"), b.mk("/Notebooks/Aa/Two")
	b.mk("/Notebooks/Aa/One/Zb")
	// One's pages first: [[Zb]] names one page when it is written, and
	// only the index knows which once the other section has a zB.
	for _, f := range [][2]string{
		{"One/Zb.md", "mine\n"}, {"One/Zb/Zsub.md", "under mine\n"}, {"One/Zb (2).md", "second of mine\n"}, {"One/Zz.md", "last\n"},
		{"One/Za.md", "---\norder: \"5\"\n---\nTo [[Zb]].\n"},
		{"Two/zB.md", "theirs\n"}, {"Two/Zc.md", "---\norder: \"7\"\n---\nTo [[Two/zB]].\n"},
	} {
		put(t, b.bench, "/Notebooks/Aa/"+f[0], f[1])
	}
	if _, err := b.notes.Pages(ctx, b.u, one.ID); err != nil {
		t.Fatal(err)
	}
	before := b.tree("/Notebooks/Aa")
	// The last file is locked, as by an app that has it open.
	lk, err := b.files.Locks().Acquire(ctx, b.u.ID, fmt.Sprintf("home:%d", b.u.ID), "Notebooks/Aa/One/Zz.md", false, false, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.notes.MergeSection(ctx, b.u, one.ID, two.ID); !errors.Is(err, files.ErrLocked) {
		t.Fatalf("a merge with a locked file: %v", err)
	}
	if after := b.tree("/Notebooks/Aa"); after != before {
		t.Fatalf("a merge that failed left\n%s\nwhere there was\n%s", after, before)
	}
	if err := b.files.Locks().Release(ctx, lk.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := b.notes.MergeSection(ctx, b.u, one.ID, two.ID); err != nil {
		t.Fatal(err)
	}
	dir := "/Notebooks/Aa/Two/"
	b.has(dir+"zB.md", "theirs")
	b.has(dir+"Zb (2).md", "second of mine")
	b.has(dir+"Zb (3).md", "mine")
	b.has(dir+"Zb (3)/Zsub.md", "under mine")
	b.has(dir+"Zz.md", "last")
	b.has(dir+"Za.md", "[[Zb (3)|Zb]]")
	b.has(dir+"Zc.md", "[[Two/zB]]")
	if _, err := b.files.Stat(ctx, b.u, one.Path); err == nil {
		t.Error("the merged section is still there")
	}
}

// TestMergeSectionsOrder: with no order of anyone's making, the pages put
// into a section still come after those there, though they are older; and
// when they are newer nothing is written.
func TestMergeSectionsOrder(t *testing.T) {
	b := sectionsBench{newBench(t, gen.Spec{Seed: 5, Standard: true}), t}
	ctx := context.Background()
	b.mk("/Notebooks/Aa")
	into := b.mk("/Notebooks/Aa/Into")
	page := func(section, title, created string) {
		put(t, b.bench, "/Notebooks/Aa/"+section+"/"+title+".md", "---\ncreated: "+created+"\n---\n"+title+"\n")
	}
	page("Into", "Z2", "2026-06-02T00:00:00Z")
	page("Into", "Z1", "2026-06-03T00:00:00Z")
	merge := func(name string) string {
		t.Helper()
		n, err := b.files.Stat(ctx, b.u, "/Notebooks/Aa/"+name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.notes.MergeSection(ctx, b.u, n.ID, into.ID); err != nil {
			t.Fatal(err)
		}
		list, err := b.notes.Pages(ctx, b.u, into.ID)
		if err != nil {
			t.Fatal(err)
		}
		var titles []string
		for _, p := range list {
			titles = append(titles, p.Title)
		}
		return strings.Join(titles, " ")
	}
	b.mk("/Notebooks/Aa/Newer")
	page("Newer", "Z4", "2026-06-04T00:00:00Z")
	if got := merge("Newer"); got != "Z2 Z1 Z4" {
		t.Errorf("newer pages: %s", got)
	}
	if got := read(t, b.bench, "/Notebooks/Aa/Into/Z2.md"); strings.Contains(got, "order:") {
		t.Errorf("written for nothing:\n%s", got)
	}
	b.mk("/Notebooks/Aa/Older")
	page("Older", "Z5", "2026-01-01T00:00:00Z")
	page("Older", "Z6", "2026-01-02T00:00:00Z")
	if got := merge("Older"); got != "Z2 Z1 Z4 Z5 Z6" {
		t.Errorf("older pages: %s", got)
	}
}
