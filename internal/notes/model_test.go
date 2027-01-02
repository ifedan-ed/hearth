package notes_test

// The data model's proofs at the service (docs/notes-v2.md, B3, B10):
//
//   - TestIndexRace: pages written through Files while their section is
//     listed over and over are all indexed and listed (the race of
//     todo.md: the listing's reindex and the observer once collided on
//     the file's unique key and left a page out).
//   - TestNotesP1P2: opening every page of a world writes nothing (P1);
//     saving each with the document it opened writes nothing (P2).
//   - TestNotesP5: a save racing an outside write never overwrites it,
//     and the content a save replaces is a version.
//   - TestReindexEqualsIndex (P8): after writes through every door, the
//     index equals the one `hearth notes reindex` builds from the files.
//   - TestMigrate: the migration's dry run writes nothing and reports;
//     the run keeps every page's document but its links' form, the same
//     links, order, placements and levels; a second run changes nothing;
//     a run stopped anywhere and run again ends as one run; --undo puts
//     the files back.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/notes/doc"
	"hearth/scripts/notes-gen/gen"
)

func TestIndexRace(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	sec := b.section(t, "Medicine", "General")
	before, err := b.notes.Pages(ctx, b.u, sec)
	if err != nil {
		t.Fatal(err)
	}
	const n = 120
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := b.notes.Pages(ctx, b.u, sec); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	var writers sync.WaitGroup
	for w := range 4 {
		writers.Go(func() {
			for i := w; i < n; i += 4 {
				body := fmt.Sprintf("Written by a sync client, number %d.\n", i)
				if i%2 == 0 {
					// Half with an id, as Hearth wrote them; half without, as
					// another tool makes them.
					body = fmt.Sprintf("---\nhearth-id: 00000000-0000-4000-8000-%012d\n---\n\n%s", i, body)
				}
				p := fmt.Sprintf("/Notebooks/Medicine/General/Race %03d.md", i)
				if _, _, err := b.files.Write(ctx, b.u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{IfNoneMatch: "*"}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	writers.Wait()
	close(stop)
	wg.Wait()
	after, err := b.notes.Pages(ctx, b.u, sec)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(after), len(before)+n; got != want {
		t.Fatalf("after %d pages written while listed, the section lists %d, want %d", n, got, want)
	}
	var rows int
	if err := b.pool.QueryRow(ctx, `SELECT count(*) FROM note_pages p JOIN fs_entries e ON e.id = p.file_id WHERE e.path LIKE 'Notebooks/Medicine/General/Race %'`).Scan(&rows); err != nil || rows != n {
		t.Fatalf("index holds %d of the %d pages (%v)", rows, n, err)
	}
}

// eachPage calls fn for every loaded page with a known id.
func eachPage(b *bench, fn func(nb, sec string, p gen.Page)) {
	for _, nb := range b.world.Notebooks {
		for _, s := range nb.Sections {
			for _, p := range s.Pages {
				if p.ID != "" {
					fn(nb.Name, s.Name, p)
				}
			}
		}
	}
}

func TestNotesP1P2(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 2, Standard: true, LongBlocks: []int{300}})
	ctx := context.Background()
	opened, saved := 0, 0
	eachPage(b, func(_, _ string, p gen.Page) {
		pg, err := b.notes.Page(ctx, b.u, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		again, err := b.notes.Page(ctx, b.u, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		opened++
		if again.ETag != pg.ETag {
			t.Errorf("%s: opening the page changed its file", p.Title)
		}
		out, err := b.notes.SavePage(ctx, b.u, p.ID, notes.NoteSave{Doc: viaJSON(t, pg.Doc)})
		if err != nil {
			t.Fatalf("%s: %v", p.Title, err)
		}
		saved++
		if out.Written || out.ETag != pg.ETag {
			t.Errorf("%s: saved with no edit, the file was written", p.Title)
		}
	})
	t.Logf("P1: %d pages opened twice, none written; P2: %d saved unedited, none written", opened, saved)
}

func TestNotesP5(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	ward := b.page(t, "Medicine", "Ward round")
	p := "/Notebooks/Medicine/General/Ward round.md"
	pg, err := b.notes.Page(ctx, b.u, ward.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The editor starts co-editing (its state is opaque to the server).
	ystate := []byte{0, 0}
	if err := b.notes.InitY(ctx, b.u, ward.ID, ystate, pg.ETag); err != nil {
		t.Fatal(err)
	}
	// A sync client writes between the editor's opening and its save.
	outside := fmt.Sprintf("---\nhearth-id: %s\n---\n\nWritten outside.\n", ward.ID)
	if _, _, err := b.files.Write(ctx, b.u, p, strings.NewReader(outside), int64(len(outside)), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	d := viaJSON(t, pg.Doc)
	d.Content[0].Content = []*doc.Node{{Type: "text", Text: "The editor's change"}}
	if _, err := b.notes.SavePage(ctx, b.u, ward.ID, notes.NoteSave{Doc: d, YState: ystate, YSeq: pg.YSeq}); !errors.Is(err, notes.ErrChanged) {
		t.Fatalf("a save after an outside write: %v, want ErrChanged", err)
	}
	if got := read(t, b, p); got != outside {
		t.Fatalf("the outside write was overwritten:\n%s", got)
	}
	// Saved after reloading: the outside content is kept as a version.
	pg, err = b.notes.Page(ctx, b.u, ward.ID)
	if err != nil {
		t.Fatal(err)
	}
	d = viaJSON(t, pg.Doc)
	d.Content[0].Content = []*doc.Node{{Type: "text", Text: "The editor's change"}}
	if out, err := b.notes.SavePage(ctx, b.u, ward.ID, notes.NoteSave{Doc: d}); err != nil || !out.Written {
		t.Fatalf("save: %v %+v", err, out)
	}
	vs, err := b.files.Versions(ctx, b.u, p)
	if err != nil || len(vs) == 0 {
		t.Fatalf("no versions (%v)", err)
	}
	_, _, r, err := b.files.ReadVersion(ctx, b.u, p, vs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := io.ReadAll(r)
	r.Close()
	if string(old) != outside {
		t.Fatalf("the replaced content is not the newest version:\n%s", old)
	}
}

// TestNotesSleepingTab: a tab that missed an outside change, and the new
// co-editing state another tab started after it, is told to load the page
// again, and its save does not overwrite what it has not seen.
func TestNotesSleepingTab(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	ward := b.page(t, "Medicine", "Ward round")
	p := "/Notebooks/Medicine/General/Ward round.md"
	open := func() notes.NotePage {
		t.Helper()
		pg, err := b.notes.Page(ctx, b.u, ward.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pg.YState) == 0 {
			if err := b.notes.InitY(ctx, b.u, ward.ID, []byte{0, 0}, pg.ETag); err != nil {
				t.Fatal(err)
			}
		}
		return pg
	}
	asleep := open()
	outside := fmt.Sprintf("---\nhearth-id: %s\n---\n\nWritten outside.\n", ward.ID)
	if _, _, err := b.files.Write(ctx, b.u, p, strings.NewReader(outside), int64(len(outside)), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	awake := open()

	if _, _, err := b.notes.UpdatesAfter(ctx, b.u, ward.ID, asleep.YSeq); !errors.Is(err, notes.ErrNotReady) {
		t.Fatalf("the sleeping tab asks for what it missed: %v, want ErrNotReady", err)
	}
	if _, _, err := b.notes.UpdatesAfter(ctx, b.u, ward.ID, awake.YSeq); err != nil {
		t.Fatalf("the other tab: %v", err)
	}
	save := func(pg notes.NotePage, seq int64, text string) error {
		d := viaJSON(t, pg.Doc)
		d.Content[0].Content = []*doc.Node{{Type: "text", Text: text}}
		_, err := b.notes.SavePage(ctx, b.u, ward.ID, notes.NoteSave{Doc: d, YState: []byte{0, 0}, YSeq: seq})
		return err
	}
	if err := save(asleep, asleep.YSeq, "From the sleeping tab"); !errors.Is(err, notes.ErrChanged) {
		t.Fatalf("the sleeping tab saves: %v, want ErrChanged", err)
	}
	if got := read(t, b, p); got != outside {
		t.Fatalf("the outside change was overwritten:\n%s", got)
	}

	// A program saves the text alone: the state is no longer the page's,
	// so the next editor starts from what the program wrote.
	pg := open()
	d := viaJSON(t, pg.Doc)
	d.Content[0].Content = []*doc.Node{{Type: "text", Text: "From a program"}}
	if out, err := b.notes.SavePage(ctx, b.u, ward.ID, notes.NoteSave{Doc: d}); err != nil || !out.Written {
		t.Fatalf("a program's save: %+v %v", out, err)
	}
	if pg, err := b.notes.Page(ctx, b.u, ward.ID); err != nil || len(pg.YState) != 0 {
		t.Fatalf("after a program's save the page opens with the state from before (%v)", err)
	}
	if err := save(awake, awake.YSeq, "From the other tab"); !errors.Is(err, notes.ErrChanged) {
		t.Fatalf("an editor saves over the program: %v, want ErrChanged", err)
	}
	awake = open()

	// Within one state: a save overtaken by a newer one changes nothing.
	seq, err := b.notes.PushUpdate(ctx, b.u, "tab", ward.ID, []byte{0, 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := save(awake, seq, "The newer save"); err != nil {
		t.Fatal(err)
	}
	if err := save(awake, seq-1, "The older save"); !errors.Is(err, notes.ErrChanged) {
		t.Fatalf("an older save: %v, want ErrChanged", err)
	}
	if got := read(t, b, p); !strings.Contains(got, "The newer save") {
		t.Fatalf("the newer save was overwritten:\n%s", got)
	}
}

// TestNotesUpdateWhole: an update that could not be stored leaves no number
// without one, which every tab would wait for.
func TestNotesUpdateWhole(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	ward := b.page(t, "Medicine", "Ward round")
	pg, err := b.notes.Page(ctx, b.u, ward.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.notes.InitY(ctx, b.u, ward.ID, []byte{0, 0}, pg.ETag); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := b.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE note_updates ADD CONSTRAINT refuse_all CHECK (false) NOT VALID`)
	_, failed := b.notes.PushUpdate(ctx, b.u, "tab", ward.ID, []byte{1})
	exec(`ALTER TABLE note_updates DROP CONSTRAINT refuse_all`)
	if failed == nil {
		t.Fatal("the update was stored")
	}
	seq, err := b.notes.PushUpdate(ctx, b.u, "tab", ward.ID, []byte{2})
	if err != nil || seq != pg.YSeq+1 {
		t.Fatalf("the next update has number %d after %d (%v)", seq, pg.YSeq, err)
	}
}

// TestNotesCreatedKept: the time of creation another program wrote stays in
// the file, readable to Hearth or not.
func TestNotesCreatedKept(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	for i, created := range []string{"2019-03-04 05:06", "2019-03-04", "last winter"} {
		p := fmt.Sprintf("/Notebooks/Medicine/General/From elsewhere %d.md", i)
		put(t, b, p, "---\ncreated: "+created+"\ntags: [home]\n---\n\nWords.\n")
		n, err := b.files.Stat(ctx, b.u, p)
		if err != nil {
			t.Fatal(err)
		}
		id, err := b.notes.PageByFile(ctx, b.u, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		pg, err := b.notes.Page(ctx, b.u, id)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(created, "2019") && pg.Created.Format(time.DateOnly) != "2019-03-04" {
			t.Errorf("%s is read as %v", created, pg.Created)
		}
		if _, err := b.notes.SavePage(ctx, b.u, id, notes.NoteSave{Doc: doc.ParseMarkdown([]byte("Other words.\n"))}); err != nil {
			t.Fatal(err)
		}
		got := read(t, b, p)
		if !strings.Contains(got, "Other words.") || !strings.Contains(got, "\ncreated: "+created+"\n") || strings.Count(got, "created:") != 1 {
			t.Errorf("after a save:\n%s", got)
		}
	}
}

// TestNotesLinkWithHash: a link to a name with a '#' in it waits for the
// page of that name, and for no other.
func TestNotesLinkWithHash(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	dir := "/Notebooks/Medicine/General/"
	put(t, b, dir+"Languages.md", "[[C\\# notes]]\n")
	to := func() string {
		t.Helper()
		var title string
		if err := b.pool.QueryRow(context.Background(), `SELECT coalesce(p.title, '') FROM note_links l JOIN note_pages f ON f.id = l.from_id
			LEFT JOIN note_pages p ON p.id = l.to_id WHERE f.title = 'Languages'`).Scan(&title); err != nil {
			t.Fatal(err)
		}
		return title
	}
	put(t, b, dir+"C.md", "Another.\n")
	if got := to(); got != "" {
		t.Errorf("the link counts for %q", got)
	}
	put(t, b, dir+"C# notes.md", "Sharp.\n")
	if got := to(); got != "C# notes" {
		t.Errorf("the link leads to %q", got)
	}
}

// TestNotesReindexKeepsDates: reading a file again that is as it was does
// not make its page one changed now.
func TestNotesReindexKeepsDates(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	if _, err := b.pool.Exec(ctx, `UPDATE note_pages SET updated_at = '2020-01-02'`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.notes.Reindex(ctx, b.u); err != nil {
		t.Fatal(err)
	}
	changed := func() (n int) {
		t.Helper()
		if err := b.pool.QueryRow(ctx, `SELECT count(*) FROM note_pages WHERE updated_at > '2020-01-03'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := changed(); n != 0 {
		t.Errorf("%d pages changed by a reindex", n)
	}
	put(t, b, "/Notebooks/Medicine/General/Ward round.md", "Other words.\n")
	if n := changed(); n != 1 {
		t.Errorf("%d pages changed by one change", n)
	}
}

// TestNotesTooLargeSave: a page Notes could not open again is not saved.
func TestNotesTooLargeSave(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	ward := b.page(t, "Medicine", "Ward round")
	p := "/Notebooks/Medicine/General/Ward round.md"
	before := read(t, b, p)
	d := &doc.Node{Type: "doc", Content: []*doc.Node{{Type: "paragraph", Content: []*doc.Node{{Type: "text", Text: strings.Repeat("words ", 1_500_000)}}}}}
	if _, err := b.notes.SavePage(ctx, b.u, ward.ID, notes.NoteSave{Doc: d}); !errors.Is(err, notes.ErrTooLarge) {
		t.Errorf("saved: %v", err)
	}
	if read(t, b, p) != before {
		t.Error("the file was changed")
	}
}

// TestMigrateKeepsOrder: an order set by hand after the migration stays when
// it is run again.
func TestMigrateKeepsOrder(t *testing.T) {
	b := newBenchWith(t, gen.Spec{Seed: 1, Standard: true}, true)
	ctx := context.Background()
	migrate := func(run string) {
		t.Helper()
		if _, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Apply: true, Run: run}); err != nil {
			t.Fatal(err)
		}
	}
	sec := b.section(t, "Medicine", "Ordered")
	titles := func() (out []string) {
		t.Helper()
		list, err := b.notes.Pages(ctx, b.u, sec)
		if err != nil || len(list) < 2 {
			t.Fatalf("%v %v", list, err)
		}
		for _, p := range list {
			out = append(out, p.Title)
		}
		return out
	}
	migrate("one")
	list, err := b.notes.Pages(ctx, b.u, sec)
	if err != nil {
		t.Fatal(err)
	}
	was, first := titles(), ""
	if _, err := b.notes.ChangePage(ctx, b.u, list[len(list)-1].ID, notes.NotePageChange{After: &first}); err != nil {
		t.Fatal(err)
	}
	now := titles()
	if strings.Join(now, "|") == strings.Join(was, "|") {
		t.Fatal("the page did not move")
	}
	migrate("two")
	if got := titles(); strings.Join(got, "|") != strings.Join(now, "|") {
		t.Errorf("run again: %v, want %v", got, now)
	}
}

// TestNotesRefusedSave: a change the save cannot write exactly (here a
// paragraph deleted between a list and an indented paragraph, which would
// then join the list) is refused: not_exact, the file byte for byte as it
// was, no version made.
func TestNotesRefusedSave(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true})
	ctx := context.Background()
	ward := b.page(t, "Medicine", "Ward round")
	p := "/Notebooks/Medicine/General/Ward round.md"
	src := fmt.Sprintf("---\nhearth-id: %s\n---\n\n* a\n\nb\n\n  c\n", ward.ID)
	if _, _, err := b.files.Write(ctx, b.u, p, strings.NewReader(src), int64(len(src)), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	pg, err := b.notes.Page(ctx, b.u, ward.ID)
	if err != nil {
		t.Fatal(err)
	}
	before, err := b.files.Versions(ctx, b.u, p)
	if err != nil {
		t.Fatal(err)
	}
	d := viaJSON(t, pg.Doc)
	if len(d.Content) != 3 || d.Content[1].Type != "paragraph" {
		t.Fatalf("unexpected document: %+v", d.Content)
	}
	d.Content = append(d.Content[:1], d.Content[2:]...)
	if _, err := b.notes.SavePage(ctx, b.u, ward.ID, notes.NoteSave{Doc: d}); !errors.Is(err, notes.ErrNotExact) {
		t.Fatalf("save: %v, want ErrNotExact", err)
	}
	if got := read(t, b, p); got != src {
		t.Fatalf("a refused save changed the file:\n%q\n%q", src, got)
	}
	if after, _ := b.files.Versions(ctx, b.u, p); len(after) != len(before) {
		t.Fatalf("a refused save made a version: %d, then %d", len(before), len(after))
	}
}

func read(t *testing.T, b *bench, p string) string {
	t.Helper()
	r, _, err := b.files.Read(context.Background(), b.u, p, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

// viaJSON is a document as the browser sends it back.
func viaJSON(t *testing.T, d *doc.Node) *doc.Node {
	t.Helper()
	var out doc.Node
	if err := jsonRoundTrip(d, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

// snapshot is the index's tables for one person, as text, in a fixed
// order, without what only time or the live state decides.
func snapshot(t *testing.T, b *bench) map[string][]string {
	t.Helper()
	ctx := context.Background()
	out := map[string][]string{}
	q := func(name, sql string) {
		rows, err := b.pool.Query(ctx, sql)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				t.Fatal(err)
			}
			out[name] = append(out[name], fmt.Sprint(vals...))
		}
		rows.Close()
		sort.Strings(out[name])
	}
	q("pages", `SELECT id, file_id, title, body, etag, order_key, also_in, created_at FROM note_pages`)
	q("links", `SELECT from_id, seq, target, anchor, embed, coalesce(to_id, '') FROM note_links`)
	q("tags", `SELECT page_id, tag FROM note_tags`)
	q("anchors", `SELECT page_id, seq, key, level FROM note_anchors`)
	q("notebooks", `SELECT folder_id, file_id, settings::text, etag FROM note_notebooks`)
	return out
}

func TestReindexEqualsIndex(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 3, Standard: true})
	ctx := context.Background()
	r := rand.New(rand.NewPCG(3, 4))
	var ids []string
	eachPage(b, func(_, _ string, p gen.Page) { ids = append(ids, p.ID) })
	ops := map[string]int{}
	cardio := b.section(t, "Medicine", "Cardiology")
	ordered := b.section(t, "Medicine", "Ordered")
	for i := range 120 {
		id := ids[r.IntN(len(ids))]
		pg, err := b.notes.Page(ctx, b.u, id)
		if err != nil {
			continue // deleted by an earlier step
		}
		switch k := r.IntN(7); k {
		case 0: // the editor
			d := viaJSON(t, pg.Doc)
			d.Content = append(d.Content, &doc.Node{Type: "paragraph", Content: []*doc.Node{{Type: "text", Text: fmt.Sprintf("Edit %d with #tag%d and [[Murmurs]].", i, i%3)}}})
			if _, err := b.notes.SavePage(ctx, b.u, id, notes.NoteSave{Doc: d}); err != nil {
				t.Fatal(err)
			}
			ops["save"]++
		case 1: // a sync client (WebDAV and the Files API end in this call)
			body := fmt.Sprintf("---\nhearth-id: %s\n---\n\nOutside %d. See [[Ring %d]].\n", id, i, 1+i%5)
			if _, _, err := b.files.Write(ctx, b.u, pg.Path, strings.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
				t.Fatal(err)
			}
			ops["outside write"]++
		case 2: // order
			after := ""
			if _, err := b.notes.ChangePage(ctx, b.u, id, notes.NotePageChange{After: &after}); err != nil {
				t.Fatal(err)
			}
			ops["order"]++
		case 3: // placements
			if err := b.notes.Place(ctx, b.u, id, cardio); err != nil && !errors.Is(err, notes.ErrPlaceElsewhere) {
				t.Fatal(err)
			}
			ops["place"]++
		case 4: // a move to another section
			if _, err := b.notes.ChangePage(ctx, b.u, id, notes.NotePageChange{SectionID: ordered}); err != nil {
				t.Fatal(err)
			}
			ops["move"]++
		case 5: // the trash and back
			if err := b.notes.DeletePage(ctx, b.u, id); err != nil {
				t.Fatal(err)
			}
			ops["delete"]++
		case 6: // a colour
			c := "#123456"
			if _, err := b.notes.UpdateFolder(ctx, b.u, cardio, "section", notes.NoteStyle{Color: &c}); err != nil {
				t.Fatal(err)
			}
			ops["colour"]++
		}
	}
	before := snapshot(t, b)
	for _, tbl := range []string{"note_links", "note_tags", "note_anchors", "note_notebooks", "note_pages"} {
		if _, err := b.pool.Exec(ctx, "DELETE FROM "+tbl); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := b.notes.Reindex(ctx, b.u)
	if err != nil || len(rep.Failed) > 0 {
		t.Fatalf("reindex: %v %v", err, rep.Failed)
	}
	after := snapshot(t, b)
	for name, rows := range before {
		if strings.Join(rows, "\n") != strings.Join(after[name], "\n") {
			t.Errorf("table %s differs after reindex:\n--- before\n%s\n--- after\n%s", name, strings.Join(diffRows(rows, after[name]), "\n"), strings.Join(diffRows(after[name], rows), "\n"))
		}
	}
	t.Logf("P8: %v operations, then the index rebuilt from the files (%d pages, %d notebooks): every table equal", ops, rep.Pages, rep.Notebooks)
}

// diffRows are the rows of a not in b.
func diffRows(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	var out []string
	for _, x := range a {
		if !in[x] {
			out = append(out, x)
		}
	}
	return out
}

// state is what a person sees of their notebooks: every section's pages
// in order with their levels, each page's document (links written as the
// ids they resolve to), backlinks and placements.
func state(t *testing.T, b *bench) string {
	t.Helper()
	ctx := context.Background()
	books, err := b.notes.Notebooks(ctx, b.u)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, nb := range books {
		fmt.Fprintf(&sb, "notebook %s %s\n", nb.Name, nb.Color)
		for _, sec := range nb.Sections {
			fmt.Fprintf(&sb, " section %s %s\n", sec.Name, sec.Color)
			pages, err := b.notes.Pages(ctx, b.u, sec.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range pages {
				if p.Placed {
					fmt.Fprintf(&sb, "  placed %q\n", p.Title)
					continue
				}
				pg, err := b.notes.Page(ctx, b.u, p.ID)
				if err != nil {
					t.Fatal(err)
				}
				// A subpage's level: its place under its page, or before
				// the migration the OneNote level its front matter says.
				level := p.Level
				if m, _ := doc.Parse([]byte(read(t, b, pg.Path))); level == 0 && m.Level > 1 {
					level = m.Level - 1
				}
				fmt.Fprintf(&sb, "  page %s %q\n", strings.Repeat(">", level), p.Title)
				fmt.Fprintf(&sb, "   doc %s\n", hashDoc(t, b, pg))
				for _, l := range pg.Backlinks {
					fmt.Fprintf(&sb, "   from %s\n", l.ID)
				}
				var pl []string
				for _, x := range pg.Placements {
					pl = append(pl, x.Name)
				}
				sort.Strings(pl)
				fmt.Fprintf(&sb, "   in %v\n", pl)
			}
		}
	}
	return sb.String()
}

// hashDoc is a digest of a page's document with its links made ids (a
// link by name, the page it resolves to; in the old form, its id).
func hashDoc(t *testing.T, b *bench, pg notes.NotePage) string {
	t.Helper()
	d := doc.MapLinks(pg.Doc, func(href string) string {
		if raw, ok := strings.CutPrefix(href, doc.WikiScheme); ok {
			target, _ := doc.Target(raw)
			if id, err := b.notes.ResolveFrom(context.Background(), b.u, pg.ID, target); err == nil && id != "" {
				return doc.NoteScheme + id
			}
		}
		return href
	})
	var buf bytes.Buffer
	if err := jsonEncode(&buf, d); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:8])
}

// files hashes every file under /Notebooks (paths and bytes).
func fileHash(t *testing.T, b *bench) (string, map[string]string) {
	t.Helper()
	ctx := context.Background()
	all := map[string]string{}
	var walk func(dir string)
	walk = func(dir string) {
		_, kids, err := b.files.List(ctx, b.u, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range kids {
			if k.IsDir {
				walk(k.Path)
				continue
			}
			if strings.HasSuffix(k.Name, ".md") || k.Name == notes.SettingsFile {
				sum := sha256.Sum256([]byte(read(t, b, k.Path)))
				all[k.Path] = hex.EncodeToString(sum[:8])
			}
		}
	}
	walk("/Notebooks")
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintln(h, k, all[k])
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), all
}

func TestMigrate(t *testing.T) {
	spec := gen.Spec{Seed: 1, Standard: true}
	b := newBenchWith(t, spec, true)
	ctx := context.Background()
	stateBefore := state(t, b)
	filesBefore, perFile := fileHash(t, b)

	// The dry run: a report, nothing written.
	dry, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Run: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := fileHash(t, b); h != filesBefore {
		t.Fatal("the dry run wrote files")
	}
	t.Logf("dry run: %d notebooks, %d pages: %d to write, %d to move, %d untouched; %d settings files; links %d (broken %d), orders %d, placements %d",
		dry.Notebooks, dry.Pages, dry.Written, dry.Moved, dry.Untouched, dry.Settings, dry.Links, dry.Broken, dry.Orders, dry.Placed)
	if dry.Written == 0 || dry.Moved == 0 || dry.Settings == 0 || dry.Links == 0 {
		t.Fatalf("the dry run found nothing to do: %+v", dry)
	}

	// The run.
	run, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Apply: true, Run: "t1"})
	if err != nil || len(run.Failed) > 0 {
		t.Fatalf("migrate: %v %v", err, run.Failed)
	}
	if run.Written != dry.Written || run.Moved != dry.Moved || run.Settings != dry.Settings {
		t.Errorf("the run did not do what the dry run said: dry %+v, run %+v", dry, run)
	}
	if got := state(t, b); got != stateBefore {
		t.Errorf("after the migration the notebooks read differently:\n%s", lineDiff(stateBefore, got))
	}
	_, perAfter := fileHash(t, b)
	untouched := 0
	for p, h := range perFile {
		if perAfter[p] == h {
			untouched++
		}
	}
	t.Logf("after the run: same pages, order, levels, links, backlinks and placements; %d of %d files untouched", untouched, len(perFile))
	// The old forms are gone from the files.
	for p := range perAfter {
		if strings.HasSuffix(p, ".md") && strings.Contains(read(t, b, p), "](note:00000000-0000-4000-8000-000000000000)") == false &&
			strings.Contains(read(t, b, p), "](note:") {
			t.Errorf("%s still has a link in the old form", p)
		}
	}

	// Again: nothing to do.
	again, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Apply: true, Run: "t2"})
	if err != nil || again.Written != 0 || again.Moved != 0 || again.Settings != 0 {
		t.Fatalf("a second run changed things: %v %+v", err, again)
	}
	migrated, _ := fileHash(t, b)

	// Undo: the files as they were.
	undo, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Undo: true})
	if err != nil || len(undo.Failed) > 0 || len(undo.Left) > 0 {
		t.Fatalf("undo: %v %+v", err, undo)
	}
	if h, after := fileHash(t, b); h != filesBefore {
		t.Fatalf("after the undo the files differ:\n%s", mapDiff(perFile, after))
	}
	if got := state(t, b); got != stateBefore {
		t.Errorf("after the undo the notebooks read differently:\n%s", lineDiff(stateBefore, got))
	}
	t.Logf("undo: %d changes put back; files and notebooks as before", undo.Undone)

	// Migrate, edit a page, undo: the edited page is kept and listed.
	if _, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Apply: true, Run: "t3"}); err != nil {
		t.Fatal(err)
	}
	ward := b.page(t, "Medicine", "Ward round")
	pg, err := b.notes.Page(ctx, b.u, ward.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := viaJSON(t, pg.Doc)
	d.Content = append(d.Content, &doc.Node{Type: "paragraph", Content: []*doc.Node{{Type: "text", Text: "Edited after the migration."}}})
	if _, err := b.notes.SavePage(ctx, b.u, ward.ID, notes.NoteSave{Doc: d}); err != nil {
		t.Fatal(err)
	}
	undo, err = b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Undo: true, Run: "t3"})
	if err != nil || len(undo.Left) != 1 || !strings.Contains(undo.Left[0], "Ward round") {
		t.Fatalf("undo after an edit: %v %+v", err, undo)
	}
	if !strings.Contains(read(t, b, pg.Path), "Edited after the migration.") {
		t.Fatal("the undo threw away an edit")
	}
	_ = migrated
}

// TestMigrateResumes stops the migration at many points and runs it
// again: the files end exactly as after one run without a stop.
func TestMigrateResumes(t *testing.T) {
	spec := gen.Spec{Seed: 1, Standard: true}
	ctx := context.Background()
	b := newBenchWith(t, spec, true)
	if _, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Apply: true, Run: "whole"}); err != nil {
		t.Fatal(err)
	}
	want, wantFiles := fileHash(t, b)
	for _, stopAfter := range []int{1, 7, 23, 60} {
		b := newBenchWith(t, spec, true)
		stopped, cancel := context.WithCancel(ctx)
		// Stopped as a deploy or a kill stops it: its context ends after
		// the stopAfter-th file change, wherever the run is then.
		w := &stopper{after: stopAfter, cancel: cancel}
		b.files.AddWatcher(w)
		_, _ = b.notes.Migrate(stopped, b.u, notes.MigrateOptions{Apply: true, Run: "part"})
		w.off()
		cancel()
		if _, err := b.notes.Migrate(ctx, b.u, notes.MigrateOptions{Apply: true, Run: "rest"}); err != nil {
			t.Fatal(err)
		}
		if got, gotFiles := fileHash(t, b); got != want {
			t.Fatalf("stopped after %d writes and run again, the files differ from one run:\n%s", stopAfter, mapDiff(wantFiles, gotFiles))
		}
		t.Logf("stopped after %d of the writes, run again: the same files as one run", stopAfter)
	}
}

// stopper ends a context after a number of file changes.
type stopper struct {
	mu     sync.Mutex
	n      int
	after  int
	cancel func()
	done   bool
}

func (s *stopper) Changed(ctx context.Context, u files.User, key, inner, action string, e *store.FsEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	if s.n++; s.n == s.after {
		s.cancel()
	}
}

func (s *stopper) off() {
	s.mu.Lock()
	s.done = true
	s.mu.Unlock()
}

func jsonRoundTrip(in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func jsonEncode(w io.Writer, v any) error { return json.NewEncoder(w).Encode(v) }

func lineDiff(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	return "--- only before\n" + strings.Join(diffRows(x, y), "\n") + "\n--- only after\n" + strings.Join(diffRows(y, x), "\n")
}

func mapDiff(a, b map[string]string) string {
	var out []string
	for k, v := range a {
		if b[k] != v {
			out = append(out, "changed or gone: "+k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, "new: "+k)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}
