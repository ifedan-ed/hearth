package notes_test

// A diary is a notebook whose settings file says kind "diary"
// (tree.go KindDiary): the file is the truth, so the kind survives the
// index being rebuilt from the files, and a settings file written from
// outside (a sync client, another device) makes a diary too.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/testenv/budget"
	"hearth/scripts/notes-gen/gen"
)

func TestDiaryKind(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 5, Standard: true})
	ctx := context.Background()

	if _, err := b.notes.CreateNotebookOf(ctx, b.u, "Scrapbook", "album"); err == nil {
		t.Fatal("an unknown kind of notebook was made")
	}
	d, err := b.notes.CreateNotebookOf(ctx, b.u, "Journal", notes.KindDiary)
	if err != nil {
		t.Fatal(err)
	}
	if d.Kind != notes.KindDiary || len(d.Sections) != 1 {
		t.Fatalf("new diary: %+v", d)
	}
	plain, err := b.notes.CreateNotebook(ctx, b.u, "Plain")
	if err != nil {
		t.Fatal(err)
	}
	if plain.Kind != "" {
		t.Fatalf("an ordinary notebook has a kind: %q", plain.Kind)
	}
	rc, _, err := b.files.Read(ctx, b.u, d.Path+"/"+notes.SettingsFile, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(rc)
	rc.Close()
	if !strings.Contains(string(raw), `"kind": "diary"`) {
		t.Fatalf("the settings file does not say the kind:\n%s", raw)
	}

	// A sync client's settings file makes another notebook a diary.
	body := "{\n  \"kind\": \"diary\"\n}\n"
	if _, _, err := b.files.Write(ctx, b.u, plain.Path+"/"+notes.SettingsFile, strings.NewReader(body), int64(len(body)), files.WriteOptions{IfNoneMatch: "*"}); err != nil {
		t.Fatal(err)
	}

	kinds := func() map[string]string {
		list, err := b.notes.Notebooks(ctx, b.u)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, nb := range list {
			out[nb.Name] = nb.Kind
		}
		return out
	}
	want := func(when string) {
		k := kinds()
		if k["Journal"] != notes.KindDiary || k["Plain"] != notes.KindDiary || k["Medicine"] != "" {
			t.Fatalf("%s: kinds %v", when, k)
		}
	}
	want("as written")
	if _, err := b.pool.Exec(ctx, "DELETE FROM note_notebooks"); err != nil {
		t.Fatal(err)
	}
	if rep, err := b.notes.Reindex(ctx, b.u); err != nil || len(rep.Failed) > 0 {
		t.Fatalf("reindex: %v %v", err, rep.Failed)
	}
	want("after reindex")

	// A colour change keeps the kind (keys it does not touch stay).
	c := "#2e7d32"
	if _, err := b.notes.UpdateFolder(ctx, b.u, d.ID, "notebook", notes.NoteStyle{Color: &c}); err != nil {
		t.Fatal(err)
	}
	want("after a colour change")
}

// put writes a page file as a sync client or a file manager would.
func put(t testing.TB, b *bench, p, body string) {
	t.Helper()
	if _, _, err := b.files.Write(context.Background(), b.u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
}

// TestDiaryDays: a day's page is the file named by its date, found again
// by it whatever wrote it and whatever language an older title is in,
// and made once however many ask at the same time.
func TestDiaryDays(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 5, Standard: true})
	ctx := context.Background()
	d, err := b.notes.CreateNotebookOf(ctx, b.u, "Diary", notes.KindDiary)
	if err != nil {
		t.Fatal(err)
	}
	sec := d.Sections[0]
	if sec.Name != notes.DaysSection {
		t.Fatalf("a new diary's section is %q", sec.Name)
	}
	dir := d.Path + "/" + sec.Name + "/"

	open := func(day string) notes.NoteDay {
		t.Helper()
		x, err := b.notes.OpenDay(ctx, b.u, sec.ID, day)
		if err != nil {
			t.Fatalf("%s: %v", day, err)
		}
		return x
	}
	first := open("2026-12-23")
	if !first.Made {
		t.Fatal("the first page of a day was not made")
	}
	if again := open("2026-12-23"); again.Made || again.ID != first.ID {
		t.Fatalf("the day opened twice: %+v, then %+v", first, again)
	}
	read(t, b, dir+"2026-12-23.md") // The file is named by the date.
	open("2026-12-25")
	open("2026-12-22") // Yesterday, made later.
	open("2025-02-28")

	// Lists that go by order (the phones', a public link's) have the
	// newest day first, whatever order the days were made in.
	list, err := b.notes.Pages(ctx, b.u, sec.ID)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, p := range list {
		titles = append(titles, p.Title)
	}
	if got := strings.Join(titles, " "); got != "2026-12-25 2026-12-23 2026-12-22 2025-02-28" {
		t.Fatalf("by order: %s", got)
	}

	// From outside: a day with words after it, one in a folder of its
	// month, a subpage, titles written out before 2026-12-23 in several
	// languages, and pages that are no day's.
	for _, f := range []string{"2026", "2026/11", "2026-12-23"} {
		if _, err := b.files.Mkdir(ctx, b.u, dir+f); err != nil {
			t.Fatal(err)
		}
	}
	put(t, b, dir+"2026-12-20 Lagos.md", "Arrived.\n")
	put(t, b, dir+"2026/11/2026-11-03.md", "In a folder.\n")
	put(t, b, dir+"2026-12-23/Photos.md", "Under the day.\n")
	written := func(title, created string) {
		put(t, b, dir+title+".md", "---\ncreated: "+created+"\n---\n\n"+title+"\n")
	}
	written("Monday, December 21, 2026", "2026-12-21T09:00:00Z")
	written("samedi 19 décembre 2026", "2026-12-19T09:00:00Z")
	written("2026年12月18日金曜日", "2026-12-17T20:00:00Z") // The 18th in Tokyo.
	written("الخميس، ١٧ ديسمبر ٢٠٢٦", "2026-12-17T09:00:00Z")
	written("Ideas", "2026-12-17T09:00:00Z")
	written("Budget 2026", "2026-12-16T09:00:00Z")
	written("Trip of 4 May 2026", "2026-12-16T09:00:00Z") // No day it was made on.
	written("2026-12-231", "2026-12-16T09:00:00Z")

	days, err := b.notes.Days(ctx, b.u, sec.ID, []string{"2026-12"})
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(days.Months); got != "[{2026-12 [25 23 22 21 20 19 18 17]} {2026-11 [3]} {2025-02 [28]}]" {
		t.Fatalf("months %s", got)
	}
	var got, others []string
	for _, p := range days.Pages {
		got = append(got, fmt.Sprintf("%s:%d", p.Day[8:], p.Level))
	}
	if s := strings.Join(got, " "); s != "25:0 23:0 23:1 22:0 21:0 20:0 19:0 18:0 17:0" {
		t.Fatalf("December's pages %s", s)
	}
	for _, p := range days.Others {
		others = append(others, p.Title)
	}
	slices.Sort(others)
	if s := strings.Join(others, "|"); s != "2026-12-231|Budget 2026|Ideas|Trip of 4 May 2026" {
		t.Fatalf("other pages %s", s)
	}
	// A day found in each way opens its page instead of making one.
	for _, day := range []string{"2026-12-21", "2026-12-20", "2026-12-19", "2026-12-18", "2026-12-17", "2026-11-03"} {
		if open(day).Made {
			t.Errorf("%s had a page, and another was made", day)
		}
	}

	for _, bad := range []string{"2026-02-30", "yesterday0", "2026/12/23"} {
		if _, err := b.notes.OpenDay(ctx, b.u, sec.ID, bad); err == nil {
			t.Errorf("a page was made for %q", bad)
		}
	}
	if _, err := b.notes.Days(ctx, b.u, sec.ID, []string{"December"}); err == nil {
		t.Error("a month that is none was answered")
	}

	// Several devices opening a new day at once make one page.
	var wg sync.WaitGroup
	ids := make([]string, 6)
	for i := range ids {
		wg.Go(func() {
			x, err := b.notes.OpenDay(ctx, b.u, sec.ID, "2026-12-26")
			if err != nil {
				t.Error(err)
			}
			ids[i] = x.ID
		})
	}
	wg.Wait()
	if slices.Sort(ids); ids[0] != ids[5] {
		t.Errorf("one day, several pages: %v", ids)
	}
}

// TestDiaryDaysStatements: the list by days runs as many statements for a
// long diary as for a short one, and the ten years of
// HEARTH_NOTES_BIG=1 print their time beside the whole section's list.
func TestDiaryDaysStatements(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 5, Standard: true})
	ctx := context.Background()
	d, err := b.notes.CreateNotebookOf(ctx, b.u, "Diary", notes.KindDiary)
	if err != nil {
		t.Fatal(err)
	}
	sec := d.Sections[0]
	last := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	fill := func(from, to int) {
		var wg sync.WaitGroup
		slot := make(chan struct{}, 8)
		for i := from; i < to; i++ {
			slot <- struct{}{}
			wg.Go(func() {
				defer func() { <-slot }()
				day := last.AddDate(0, 0, -i).Format("2006-01-02")
				body := "Slept well. " + strings.Repeat("Walked to the market and back, "+day+". ", 8) + "\n"
				if _, _, err := b.files.Write(ctx, b.u, d.Path+"/"+sec.Name+"/"+day+".md", strings.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	list := func() {
		if _, err := b.notes.Days(ctx, b.u, sec.ID, []string{"2026-12"}); err != nil {
			t.Fatal(err)
		}
	}
	// The fewest of five: Files' own caches run out now and then.
	statements := func() int64 {
		least := budget.Statements(b.count, list)
		for range 5 {
			least = min(least, budget.Statements(b.count, list))
		}
		return least
	}
	fill(0, 5)
	short := statements()
	n := 60
	if os.Getenv("HEARTH_NOTES_BIG") != "" {
		n = 3650
	}
	fill(5, n)
	if long := statements(); long != short {
		t.Errorf("a diary of %d days takes %d statements, one of 5 days %d", n, long, short)
	}
	took := func(f func()) time.Duration {
		var all []time.Duration
		for range 9 {
			t0 := time.Now()
			f()
			all = append(all, time.Since(t0))
		}
		slices.Sort(all)
		return all[4].Round(100 * time.Microsecond)
	}
	size := func(v any) int {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return len(raw) / 1024
	}
	days, _ := b.notes.Days(ctx, b.u, sec.ID, []string{"2026-12"})
	pages, _ := b.notes.Pages(ctx, b.u, sec.ID)
	t.Logf("%d days: by days %v (%d KB, %d statements), every page %v (%d KB)", n, took(list), size(days), short,
		took(func() { _, _ = b.notes.Pages(ctx, b.u, sec.ID) }), size(pages))
	if len(days.Pages) != 23 || len(pages) != n {
		t.Errorf("%d pages in December, %d in all", len(days.Pages), len(pages))
	}
}
