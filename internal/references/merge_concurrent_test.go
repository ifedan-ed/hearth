package references

import (
	"archive/zip"
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/csl"
)

// meanwhile runs change while a colleague holds record id, and adds the
// tag "late" to the record before letting go: change must wait for it.
func meanwhile(t *testing.T, w *world, id int64, change ...func(ctx context.Context) error) []error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := w.s.q.WithTx(tx).LockRefItem(ctx, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, len(change))
	for _, c := range change {
		go func() { done <- c(ctx) }()
	}
	select {
	case err := <-done:
		t.Fatalf("it did not wait for the record: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := tx.Exec(ctx, `UPDATE ref_items SET tags = tags || '{late}'::text[], updated_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var errs []error
	for range change {
		errs = append(errs, <-done)
	}
	return errs
}

// TestMergeTwiceAtOnce: of two merges of the same records at once one
// happens, the notes are copied once, and a tag added to the kept record
// just before is not lost. What the person chose stays: the record no
// longer waits to be filled from its source, and with another DOI it is
// checked again.
func TestMergeTwiceAtOnce(t *testing.T) {
	f := newFolderWorld(t)
	ctx, g := t.Context(), f.personal
	a := f.add(t, csl.Item{Type: "article-journal", Title: "Penicillin for latent disease", PMID: "34767324"}, 0)
	b := f.add(t, csl.Item{Type: "article-journal", Title: "Penicillin for latent disease", DOI: "10.1000/other"}, 0)
	if a.ID == b.ID {
		t.Fatal("one record for both")
	}
	if _, err := f.s.AddNote(ctx, f.dan, g, b.ID, 0, "Read twice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE ref_items SET check_fill = true, check_state = 'mismatch' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	merge := func(ctx context.Context) error {
		_, err := f.s.Merge(ctx, f.dan, g, MergeRequest{IDs: []int64{b.ID, a.ID}, Keep: a.ID})
		return err
	}
	errs := meanwhile(t, f.world, a.ID, merge, merge)
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("two merges at once: %v", errs)
	}
	r, err := f.s.Get(ctx, f.dan, g, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Notes) != 1 || !slices.Contains(r.Tags, "late") || r.CSL.DOI != "10.1000/other" {
		t.Errorf("merged: %d notes, tags %v, DOI %q", len(r.Notes), r.Tags, r.CSL.DOI)
	}
	var fill bool
	if err := f.pool.QueryRow(ctx, `SELECT check_fill FROM ref_items WHERE id = $1`, a.ID).Scan(&fill); err != nil || fill || r.Check.State != checkPending {
		t.Errorf("fill %v, state %q, %v", fill, r.Check.State, err)
	}
}

// TestTagsForManyKeepOthers: a tag added to one record while tags are
// given to many stays.
func TestTagsForManyKeepOthers(t *testing.T) {
	f := newFolderWorld(t)
	g := f.personal
	a := f.add(t, csl.Item{Type: "book", Title: "The first book"}, 0)
	b := f.add(t, csl.Item{Type: "book", Title: "The second book"}, 0)
	errs := meanwhile(t, f.world, b.ID, func(ctx context.Context) error {
		return f.s.Apply(ctx, g, Batch{IDs: []int64{a.ID, b.ID}, AddTags: []string{"all"}})
	})
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	r, err := f.s.Get(t.Context(), f.dan, g, b.ID)
	if err != nil || !slices.Contains(r.Tags, "late") || !slices.Contains(r.Tags, "all") {
		t.Fatalf("tags %v, %v", r.Tags, err)
	}
}

// TestFilesOfKnownRecordsAreNamed: an export with files whose records the
// library has says how many files it left out.
func TestFilesOfKnownRecordsAreNamed(t *testing.T) {
	f := newFolderWorld(t)
	f.add(t, csl.Item{Type: "article-journal", Title: "A paper with a file", DOI: "10.1000/file"}, 0)
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, body := range map[string]string{
		"export.ris":  "TY  - JOUR\nTI  - A paper with a file\nDO  - 10.1000/file\nL1  - files/1.pdf\nER  - \n",
		"files/1.pdf": "%PDF-1.4",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.ImportFile(t.Context(), f.dan, f.personal, "export.zip", b.Bytes(), ImportOptions{})
	if err != nil || got.Duplicates != 1 || got.Files != 0 || len(got.Problems) == 0 || !strings.HasPrefix(got.Problems[0], "Attached files left out") {
		t.Fatalf("%+v, %v", got, err)
	}
}
