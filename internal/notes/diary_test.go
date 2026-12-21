package notes_test

// A diary is a notebook whose settings file says kind "diary"
// (tree.go KindDiary): the file is the truth, so the kind survives the
// index being rebuilt from the files, and a settings file written from
// outside (a sync client, another device) makes a diary too.

import (
	"context"
	"io"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/notes"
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
