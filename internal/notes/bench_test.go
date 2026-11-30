package notes_test

// Notes' speed budgets on the server (docs/notes-v2.md, B6), as checks
// that fail, on notebooks made by the generator (scripts/notes-gen):
//
//   - the converter reads and writes a 5,000-block page under 40 ms each;
//   - the server opens a page (Page) and saves one (SavePage) of 5,000
//     blocks under 40 ms each, and one of 300 blocks well inside the
//     200 ms the browser has for opening it;
//   - a page written through Files is in the index under 2 s;
//   - with HEARTH_NOTES_BIG=1, on a notebook of 10,000 pages: a section's
//     list (a branch of the tree) under 50 ms, half the 100 ms a branch
//     has to open in the browser; search under 150 ms; and, reported
//     only, today's nearest thing to rebuilding the index.
//
// Timing follows internal/testenv/budget: medians of a series, a second
// series only when the first is over, nothing held on time under the race
// detector. Beside the times sit checks that do not depend on load: the
// statements each call runs, held to exactly today's counts (one more
// statement on opening a page is a decision for docs/performance.md, not
// a drift).
//
// A budget that today's Notes already misses is marked known, with the
// reason and the step that will meet it; the test then holds it to
// today's figure with a margin, so it cannot get worse unseen.
//
//	scripts/test.sh -run 'TestNotesBudgets' -v ./internal/notes
//	HEARTH_NOTES_BIG=1 scripts/test.sh -run 'TestNotesBigNotebook' -v -timeout 30m ./internal/notes
//	scripts/test.sh -run '^$' -bench . ./internal/notes

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/notes/doc"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
	"hearth/internal/testenv/budget"
	"hearth/scripts/notes-gen/gen"
	"hearth/scripts/notes-gen/servicetarget"
)

// Today's statement counts (2026-11-25, step N1): opening a page,
// saving a changed one, listing a section of the standard notebook,
// searching. They were 10, 22, 9 and 3 at N0 (main at 1128019), 8, 18, 8
// and 2 on main at 3da6b90; Files has since begun reading a file's holds
// with every look-up by id (HoldsOf) and recording a version's scan. A
// save went from 22 to 31 with the sync API's write path (2026-11-25,
// merge 2): every write of Files takes the critical section of its place
// and keeps an intent while it changes the store (docs/performance.md,
// "The sync API's writes"). Re-pinned in step N1, with the reasons
// (performance.md, "Notes v2, step N1"): opening reads the parsed file
// from the cache (one fewer); saving indexes in one transaction under the
// file's lock (begin, lock, commit: the fix of the index race), checks
// the editor's co-editing state is not older than the file (one), and
// writes tags and anchors (one statement, with their replacing); listing
// reads the pages other sections file here by their also-in (one).
const (
	openStatements   = 9
	saveStatements   = 37
	listStatements   = 10
	searchStatements = 3
)

// The known misses of 2026-11-25 (load 45 to 100 on the build server),
// each held to about twice today's median so it cannot grow unseen.
const (
	// parseKnown: reading builds goldmark's whole tree, then the
	// document and its source map (32 MB allocated for an 891 KB page;
	// syntax v2 and the map cost a third more than the reader before
	// N1: 104 to 128 ms against 76 to 93 ms side by side). Opening and
	// saving no longer pay it: the server keeps pages parsed by etag, and
	// a save's output is its next base.
	parseKnown = "the reader builds goldmark's whole tree and the source map (32 MB for 891 KB); opening and saving no longer read a page whole"
	// saveKnown: the save waits for Files' durable write of the page
	// with its old content kept as a version (Files alone takes as long
	// as the whole save for the 5,000-block page). From step N2 the
	// server writes the file off every person's path, a pause after
	// typing, so this is never waited for.
	saveKnown = "the save waits for Files' durable write with a version (Files alone takes as long for 891 KB); step N2 writes off the person's path"
)

// saveDocKnown: the source-preserving save fingerprints every block of
// the new document and maps every block it writes (31 to 38 ms at load
// 60, 47 ms at load 90 to 100: met only on a quieter machine).
const saveDocKnown = "every block of the new document is fingerprinted and mapped (31 to 38 ms at load 60, 47 at 90 to 100)"

// listKnown: a section's list misses its budget from about 1,000 pages
// (2026-11-24: 271 ms for 5,000, 146 ms for 2,500, 67 ms for 1,250, 40 ms
// for 625, at load 60): it lists the section's folder in Files and
// compares every file with the index on every call.
const listKnown = "the list walks the section's folder and reconciles every file on each call (271 ms at 5,000 pages); step N3 lists from the index"

// listCeiling is today's figure for listing a section of n pages (about
// 0.055 ms a page) with a margin: the known miss may not grow.
func listCeiling(n int) time.Duration {
	return 60*time.Millisecond + time.Duration(n)*120*time.Microsecond
}

// searchKnown: search over 10,000 pages misses 150 ms for most queries
// (2026-11-24, load 60: a rare word 146 ms, a common one 184 ms, two
// words 415 ms, a title's start 225 ms).
const searchKnown = "the title match (ILIKE) beside the words defeats the GIN index, so every page is read and ranked; step N10 (the content index, quick open on a trigram index)"

// searchCeiling is today's worst query with a margin.
const searchCeiling = time.Second

// bench is Notes and Files on the test database (its pool counted) with
// one person and a generated world loaded.
type bench struct {
	notes  *notes.Service
	files  *files.Service
	u      files.User
	pool   *pgxpool.Pool
	count  *budget.QueryCounter
	world  gen.World
	loaded gen.Loaded
	// loadTime is how long putting the world in took.
	loadTime time.Duration
}

func newBench(tb testing.TB, spec gen.Spec) *bench { return newBenchWith(tb, spec, false) }

// newBenchWith is newBench with the world put in as Notes kept it before
// syntax v2 (legacy: order, placements and colours in the database), the
// state `hearth notes migrate` starts from.
func newBenchWith(tb testing.TB, spec gen.Spec, legacy bool) *bench {
	tb.Helper()
	testenv.Postgres(tb) // migrates and empties the database
	kv := testenv.Valkey(tb)
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		tb.Fatal(err)
	}
	b := &bench{count: &budget.QueryCounter{}}
	cfg.ConnConfig.Tracer = b.count
	cfg.MaxConns = 10
	ctx := context.Background()
	if b.pool, err = pgxpool.NewWithConfig(ctx, cfg); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(b.pool.Close)
	store, err := local.New(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	hub := events.NewHub(kv, log)
	b.files = files.New(files.Deps{Pool: b.pool, Primary: store, Hub: hub, Log: log, Locks: files.NewLocks(kv), Options: files.Options{MaxVersions: 50}})
	b.notes = notes.New(notes.Deps{Pool: b.pool, Files: b.files, Hub: hub, KV: kv, Log: log})
	var id int64
	if err := b.pool.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, webauthn_handle)
		VALUES ('nina', 'Nina Notes', 'x', decode(repeat('cd', 32), 'hex')) RETURNING id`).Scan(&id); err != nil {
		tb.Fatal(err)
	}
	b.u = files.User{ID: id, Username: "nina"}
	b.world = gen.Generate(spec)
	t0 := time.Now()
	if b.loaded, err = gen.Apply(ctx, b.world, servicetarget.Target{Notes: b.notes, Files: b.files, User: b.u, Legacy: legacy, Pool: b.pool}, 4); err != nil {
		tb.Fatal(err)
	}
	b.loadTime = time.Since(t0)
	return b
}

// page is a generated page's id and file, by notebook and title.
func (b *bench) page(tb testing.TB, notebook, title string) gen.Page {
	tb.Helper()
	_, p, ok := b.world.Find(notebook, title)
	if !ok {
		tb.Fatalf("no page %q in %q", title, notebook)
	}
	return p
}

// section is a loaded section's id.
func (b *bench) section(tb testing.TB, notebook, name string) int64 {
	tb.Helper()
	id := b.loaded.Notebooks[notebook].Sections[name]
	if id == 0 {
		tb.Fatalf("no section %q in %q", name, notebook)
	}
	return id
}

// editedDoc is p's document with its first paragraph's text replaced by
// "edit <n>": a one-block change, as a person typing makes.
func editedDoc(p gen.Page, n int) *doc.Node {
	_, d := doc.Parse(p.Content)
	for _, c := range d.Content {
		if c.Type == "paragraph" {
			c.Content = []*doc.Node{{Type: "text", Text: fmt.Sprintf("edit %d", n)}}
			break
		}
	}
	return d
}

// TestNotesBudgets holds the page-level budgets on the standard world and
// the long pages (every CI run).
func TestNotesBudgets(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 1, Standard: true, LongBlocks: []int{300, 5000}})
	t.Logf("world loaded in %v", b.loadTime.Round(time.Millisecond))
	ctx := context.Background()
	long := b.page(t, "Long pages", "Long 5000 blocks")
	mid := b.page(t, "Long pages", "Long 300 blocks")
	t.Logf("the 5,000-block page is %d KB", len(long.Content)/1024)

	// The converter alone.
	var d *doc.Node
	var meta doc.Meta
	budget.Hold(t, "converter reads a 5,000-block page", 40*time.Millisecond, 15, parseKnown, 250*time.Millisecond, func() { meta, d = doc.Parse(long.Content) })
	budget.Hold(t, "converter writes a 5,000-block page", 40*time.Millisecond, 15, "", 0, func() { doc.Render(meta, d) })
	if !bytes.Equal(doc.Render(meta, d), long.Content) {
		t.Error("the 5,000-block page does not read back to its own bytes")
	}
	// The source-preserving save alone (B6: under 40 ms), one paragraph
	// changed, from a page read once.
	lf := doc.Read(long.Content)
	var edits []*doc.Node
	for i := range 20 {
		edits = append(edits, editedDoc(long, i))
	}
	ks := 0
	budget.Hold(t, "converter saves a 5,000-block page, one paragraph changed (source-preserving)", 40*time.Millisecond, 15, saveDocKnown, 100*time.Millisecond, func() {
		ks++
		if s := lf.Save(edits[ks%20], doc.SaveOptions{}); !s.Changed || s.Refused != nil {
			t.Fatalf("the save changed nothing or was refused (%v)", s.Refused)
		}
	})

	// The server: opening and saving.
	open := func(p gen.Page) func() {
		return func() {
			if _, err := b.notes.Page(ctx, b.u, p.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	budget.Hold(t, "server opens a 300-block page", 40*time.Millisecond, 15, "", 0, open(mid))
	budget.Hold(t, "server opens a 5,000-block page", 40*time.Millisecond, 15, "", 0, open(long))
	n := 0
	// The edited documents are made before the clock runs: making one
	// parses the page, which is the test's work, not the save's.
	docs := map[string][]*doc.Node{}
	for _, p := range []gen.Page{mid, long, b.page(t, "Medicine", "Ward round")} {
		for i := range 40 {
			docs[p.ID] = append(docs[p.ID], editedDoc(p, i))
		}
	}
	save := func(p gen.Page) func() {
		return func() {
			n++
			if _, err := b.notes.SavePage(ctx, b.u, p.ID, notes.NoteSave{Doc: docs[p.ID][n%40]}); err != nil {
				t.Fatal(err)
			}
		}
	}
	budget.Hold(t, "server saves a 300-block page (one paragraph changed)", 40*time.Millisecond, 15, saveKnown, 300*time.Millisecond, save(mid))
	budget.Hold(t, "server saves a 5,000-block page (one paragraph changed)", 40*time.Millisecond, 15, saveKnown, 2*time.Second, save(long))

	// What the save waits for that is Files' (reported, not held): the
	// page's file written durably with its old content kept as a version.
	wpath := "/Notebooks/Long pages/General/Long 5000 blocks.md"
	content := []byte(read(t, b, wpath))
	var ftimes []time.Duration
	for i := range 9 {
		body := append(append([]byte(nil), content...), fmt.Sprintf("\nfiles only %d\n", i)...)
		t0 := time.Now()
		if _, _, err := b.files.Write(ctx, b.u, wpath, bytes.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
		ftimes = append(ftimes, time.Since(t0))
	}
	sort.Slice(ftimes, func(i, j int) bool { return ftimes[i] < ftimes[j] })
	t.Logf("of which Files: writing the 5,000-block page's %d KB through Files alone: median %v", len(content)/1024, ftimes[len(ftimes)/2].Round(time.Millisecond))

	// Statements, which load does not change.
	ward := b.page(t, "Medicine", "Ward round")
	general := b.section(t, "Medicine", "General")
	// Each counted after one call untimed, so a first call's own work
	// (reindexing a file it has not seen) is not in the count.
	open(ward)()
	stOpen := budget.Statements(b.count, open(ward))
	save(ward)()
	stSave := budget.Statements(b.count, save(ward))
	stList := budget.Statements(b.count, func() {
		if _, err := b.notes.Pages(ctx, b.u, general); err != nil {
			t.Fatal(err)
		}
	})
	stSearch := budget.Statements(b.count, func() {
		if _, err := b.notes.Search(ctx, b.u, "murmurs", 20); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("statements: open a page %d, save a page %d, list a section %d, search %d", stOpen, stSave, stList, stSearch)
	for _, c := range []struct {
		what      string
		got, want int64
	}{{"opening a page", stOpen, openStatements}, {"saving a page", stSave, saveStatements}, {"listing a section", stList, listStatements}, {"searching", stSearch, searchStatements}} {
		if c.got > c.want {
			t.Errorf("%s runs %d statements, more than the %d of 2026-11-25 (a decision for docs/performance.md, not a drift)", c.what, c.got, c.want)
		}
	}

	// A page written outside Notes (a sync client) is indexed with the
	// write: the time from the write starting to the index holding it.
	k := 0
	budget.Hold(t, "a page written through Files is in the index", 2*time.Second, 9, "", 0, func() {
		k++
		body := fmt.Sprintf("---\nhearth-id: %s\n---\n\nWritten outside, round %d, word%dword.\n", ward.ID, k, k)
		if _, _, err := b.files.Write(ctx, b.u, "/Notebooks/Medicine/General/Ward round.md", strings.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
		hits, err := b.notes.Search(ctx, b.u, fmt.Sprintf("word%dword", k), 5)
		if err != nil || len(hits) != 1 {
			t.Fatalf("the written page is not found by its new word (%v, %d hits)", err, len(hits))
		}
	})
}

// TestNotesBigNotebookBudgets holds the budgets that need a notebook of
// 10,000 pages. Loading that takes minutes, so it runs only with
// HEARTH_NOTES_BIG=1 (the notes-bench workflow, and by hand).
func TestNotesBigNotebookBudgets(t *testing.T) {
	if os.Getenv("HEARTH_NOTES_BIG") == "" {
		t.Skip("the 10,000-page notebook runs with HEARTH_NOTES_BIG=1")
	}
	pages := 10000
	b := newBench(t, gen.Spec{Seed: 1, BigPages: pages, BigSections: 6})
	ctx := context.Background()
	t.Logf("%d pages loaded in %v", pages, b.loadTime.Round(time.Millisecond))

	// Each section's list: what opening a branch of the tree asks for.
	for _, s := range b.world.Notebooks[0].Sections {
		id := b.section(t, "Archive", s.Name)
		budget.Hold(t, fmt.Sprintf("server lists a section of %d pages", len(s.Pages)), 50*time.Millisecond, 7,
			listKnown, listCeiling(len(s.Pages)), func() {
				got, err := b.notes.Pages(ctx, b.u, id)
				if err != nil || len(got) != len(s.Pages) {
					t.Fatalf("listing: %v, %d pages", err, len(got))
				}
			})
	}

	// Search over all 10,000.
	for _, q := range []struct{ name, query string }{
		{"a rare word (10 pages)", gen.NeedleRare},
		{"a common word (103 pages)", gen.NeedleCommon},
		{"two everyday words", "ward fever"},
		{"a title's start (today's nearest to quick open)", "Journal cl"},
	} {
		budget.Hold(t, "search, "+q.name, 150*time.Millisecond, 9, searchKnown, searchCeiling, func() {
			if _, err := b.notes.Search(ctx, b.u, q.query, 20); err != nil {
				t.Fatal(err)
			}
		})
	}

	// Rebuilding the index from the files alone (`hearth notes
	// reindex`): the index's own rows gone, then rebuilt. B6: under two
	// minutes for 10,000 pages.
	for _, tbl := range []string{"note_links", "note_tags", "note_anchors", "note_notebooks", "note_pages"} {
		if _, err := b.pool.Exec(ctx, "DELETE FROM "+tbl); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := b.notes.Reindex(ctx, b.u)
	if err != nil || len(rep.Failed) > 0 {
		t.Fatalf("reindex: %v %v", err, rep.Failed)
	}
	t.Logf("reindex: %d pages of %d notebooks in %v (budget 2 min)", rep.Pages, rep.Notebooks, rep.Took.Round(time.Millisecond))
	if rep.Took > 2*time.Minute && !budget.RaceOn {
		t.Errorf("reindexing %d pages took %v, over the two minutes of B6", pages, rep.Took)
	}
	var got int
	if err := b.pool.QueryRow(ctx, `SELECT count(*) FROM note_pages`).Scan(&got); err != nil || got != pages {
		t.Errorf("after the rebuild the index holds %d pages (%v), want %d", got, err, pages)
	}
}

// The benchmarks give the same figures for `go test -bench` (and
// profiles): reading and writing a page with the converter, the server
// opening and saving a page, listing a section, searching. Each on the
// standard world and the long pages.
//
//	scripts/test.sh -run '^$' -bench . -benchmem ./internal/notes

func benchWorld(bm *testing.B) *bench {
	return newBench(bm, gen.Spec{Seed: 1, Standard: true, LongBlocks: []int{300, 5000}})
}

// longPage is the generated 5,000-block page alone (the converter's
// benchmarks need no database).
func longPage() gen.Page {
	w := gen.Generate(gen.Spec{Seed: 1, LongBlocks: []int{5000}})
	return w.Notebooks[0].Sections[0].Pages[0]
}

func BenchmarkConvertRead5000(bm *testing.B) {
	long := longPage()
	for bm.Loop() {
		doc.Parse(long.Content)
	}
}

func BenchmarkConvertWrite5000(bm *testing.B) {
	long := longPage()
	m, d := doc.Parse(long.Content)
	for bm.Loop() {
		doc.Render(m, d)
	}
}

func BenchmarkPageOpen300(bm *testing.B) {
	b := benchWorld(bm)
	p := b.page(bm, "Long pages", "Long 300 blocks")
	for bm.Loop() {
		if _, err := b.notes.Page(context.Background(), b.u, p.ID); err != nil {
			bm.Fatal(err)
		}
	}
}

func BenchmarkPageSave300(bm *testing.B) {
	b := benchWorld(bm)
	p := b.page(bm, "Long pages", "Long 300 blocks")
	n := 0
	for bm.Loop() {
		n++
		if _, err := b.notes.SavePage(context.Background(), b.u, p.ID, notes.NoteSave{Doc: editedDoc(p, n)}); err != nil {
			bm.Fatal(err)
		}
	}
}

func BenchmarkSectionList(bm *testing.B) {
	b := benchWorld(bm)
	id := b.section(bm, "Medicine", "Cardiology")
	for bm.Loop() {
		if _, err := b.notes.Pages(context.Background(), b.u, id); err != nil {
			bm.Fatal(err)
		}
	}
}

func BenchmarkSearch(bm *testing.B) {
	b := benchWorld(bm)
	for bm.Loop() {
		if _, err := b.notes.Search(context.Background(), b.u, "fever ward", 20); err != nil {
			bm.Fatal(err)
		}
	}
}

func BenchmarkPageSave5000(bm *testing.B) {
	b := benchWorld(bm)
	p := b.page(bm, "Long pages", "Long 5000 blocks")
	n := 0
	for bm.Loop() {
		n++
		if _, err := b.notes.SavePage(context.Background(), b.u, p.ID, notes.NoteSave{Doc: editedDoc(p, n)}); err != nil {
			bm.Fatal(err)
		}
	}
}
