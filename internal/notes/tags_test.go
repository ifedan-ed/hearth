package notes_test

// Tags across notebooks: counted, searched, set on a page and renamed
// everywhere one may write.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/notes"
	"hearth/scripts/notes-gen/gen"
)

func TestTags(t *testing.T) {
	b := newBench(t, gen.Spec{Seed: 5, Standard: true})
	ctx := context.Background()
	one, err := b.notes.CreateNotebook(ctx, b.u, "One")
	if err != nil {
		t.Fatal(err)
	}
	two, err := b.notes.CreateNotebook(ctx, b.u, "Two")
	if err != nil {
		t.Fatal(err)
	}
	a, c, d := one.Path+"/General/Alpha.md", one.Path+"/General/Code.md", two.Path+"/General/Delta.md"
	put(t, b, a, "Buy pears #zwork and `#zwork` #zhome\n")
	put(t, b, c, "```\n#zwork\n```\n")
	put(t, b, d, "---\ntags: [Zwork/now, zhome]\nmine: 1\n---\nSell apples\n")

	list := func() string {
		t.Helper()
		all, err := b.notes.TagList(ctx, b.u)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range all {
			if strings.HasPrefix(strings.ToLower(x.Tag), "z") {
				out = append(out, fmt.Sprintf("%s:%d", x.Tag, x.Count))
			}
		}
		return strings.Join(out, " ")
	}
	find := func(q string) string {
		t.Helper()
		hits, err := b.notes.Search(ctx, b.u, q, 20)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		var out []string
		for _, h := range hits {
			out = append(out, h.Notebook+"/"+h.Title)
		}
		return strings.Join(out, " ")
	}
	if got := list(); got != "zhome:2 zwork:2 Zwork/now:1" {
		t.Fatalf("tags %s", got)
	}
	for q, want := range map[string]string{
		"tag:zwork":              "Two/Delta One/Alpha",
		"tag:#ZWORK pears":       "One/Alpha",
		"tag:zwork/now":          "Two/Delta",
		"tag:zhome tag:zwork/no": "",
		"tag:zwor":               "",
	} {
		if got := find(q); got != want {
			t.Errorf("%s finds %q, want %q", q, got, want)
		}
	}

	// A page's own list: read, set, and the file's other lines kept.
	hits, _ := b.notes.Search(ctx, b.u, "tag:zwork/now", 5)
	p, err := b.notes.Page(ctx, b.u, hits[0].ID)
	if err != nil || strings.Join(p.Tags, " ") != "Zwork/now zhome" {
		t.Fatalf("the page's tags: %v %v", p.Tags, err)
	}
	change := func(c notes.NotePageChange) error {
		p, err = b.notes.ChangePage(ctx, b.u, p.ID, c)
		return err
	}
	id := p.ID
	for _, c := range []notes.NotePageChange{{AddTag: "#two words"}, {AddTag: "ZHOME"}, {AddTag: "zgone"}, {RemoveTag: "zGone"}} {
		if err := change(c); err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
	}
	if got := read(t, b, d); !strings.Contains(got, "tags: [Zwork/now, zhome, two-words]\nmine: 1\n") || p.ID != id {
		t.Fatalf("the file:\n%s", got)
	}
	if _, err := b.notes.ChangePage(ctx, b.u, id, notes.NotePageChange{AddTag: "a,b"}); err == nil {
		t.Error("a tag that is none was kept")
	}

	// Renamed everywhere, with those under it, code left alone.
	r, err := b.notes.RenameTag(ctx, b.u, "zwork", "#zjob")
	if err != nil || r.Changed != 2 || r.Skipped != 0 || r.Tag != "zjob" {
		t.Fatalf("rename: %+v %v", r, err)
	}
	if got := read(t, b, a); !strings.HasSuffix(got, "Buy pears #zjob and `#zwork` #zhome\n") {
		t.Fatalf("the text:\n%s", got)
	}
	if got := read(t, b, c); got != "```\n#zwork\n```\n" {
		t.Fatalf("a page with the word in code was written:\n%s", got)
	}
	if got := list(); got != "zhome:2 zjob:2 zjob/now:1" {
		t.Fatalf("after the rename: %s", got)
	}
	// Into a tag already there: one tag, once on each page.
	if _, err := b.notes.RenameTag(ctx, b.u, "zhome", "zjob"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, b, d); !strings.Contains(got, "tags: [zjob/now, zjob, two-words]") {
		t.Fatalf("merged:\n%s", got)
	}
	if _, err := b.notes.RenameTag(ctx, b.u, "znone", "zsome"); err == nil {
		t.Error("a tag on no page was renamed")
	}
	// The index built again from the files says the same.
	before := list()
	if rep, err := b.notes.Reindex(ctx, b.u); err != nil || len(rep.Failed) > 0 {
		t.Fatalf("reindex: %v %v", err, rep.Failed)
	}
	if got := list(); got != before {
		t.Errorf("after a reindex %s, before %s", got, before)
	}
}
