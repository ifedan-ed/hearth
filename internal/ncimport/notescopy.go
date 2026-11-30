package ncimport

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/importkit"
	"hearth/internal/notes"
	"hearth/internal/notes/importer"
)

// Nextcloud's notes become pages of one notebook, "Nextcloud Notes": each
// category a section, each note a page with its pictures, its date, and
// its star as a favourite on the page's file (Hearth's one kind of
// favourite). The conversion is Notes' own Nextcloud importer
// (internal/notes/importer); the notebook is made by the first run and
// recorded, and each page is recorded by the note's id, so a rerun
// updates changed notes in place.

// NotebookName is the notebook the notes go in.
const NotebookName = "Nextcloud Notes"

func (r *run) notes(ctx context.Context) error {
	k := r.rep.Kind("notes")
	defer k.Done()
	rd := r.src.Notes()
	list, err := rd.Notes(ctx)
	if errors.Is(err, ErrNoNotesApp) {
		k.Skip(kindNote, "notes", err.Error())
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing notes: %w", err)
	}
	u := r.acct.files()
	book := "/" + notes.Root + "/" + NotebookName
	books, err := r.led.All(ctx, kindNotebook)
	if err != nil {
		return err
	}
	recs, err := r.led.All(ctx, kindNote)
	if err != nil {
		return err
	}
	// The notebook first: never one the account made itself.
	var brec *importkit.Record
	if x, ok := books[NotebookName]; ok {
		brec = &x
	}
	_, statErr := r.d.Files.Stat(ctx, u, book)
	exists := statErr == nil
	if statErr != nil && !isNotFound(statErr) {
		return statErr
	}
	// A folder's own etag changes with every page in it, so the notebook
	// counts as the importer left it as long as it is there.
	dest := importkit.Dest{Exists: exists}
	if brec != nil {
		dest.Tag = brec.TargetTag
	}
	bd := importkit.Decide("", brec, dest)
	if bd.Action == importkit.Skip {
		k.Skip(kindNotebook, NotebookName, bd.Reason)
		return nil
	}
	if !r.opt.DryRun && bd.Action == importkit.Create {
		if err := r.makeNotebook(ctx, u, book); err != nil {
			return err
		}
	}
	for _, n := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.note(ctx, u, book, n, recs, k)
	}
	return nil
}

// makeNotebook makes the notebook's folder and records it.
func (r *run) makeNotebook(ctx context.Context, u files.User, book string) error {
	if err := r.led.Put(ctx, kindNotebook, importkit.Record{SourceID: NotebookName, Target: book}); err != nil {
		return err
	}
	if _, err := r.d.Files.Mkdir(ctx, u, "/"+notes.Root); err != nil && !errors.Is(err, files.ErrExists) {
		return err
	}
	if _, err := r.d.Files.Mkdir(ctx, u, book); err != nil && !errors.Is(err, files.ErrExists) {
		return err
	}
	return r.led.Put(ctx, kindNotebook, importkit.Record{SourceID: NotebookName, Target: book, TargetTag: "made"})
}

// note copies one note.
func (r *run) note(ctx context.Context, u files.User, book string, n Note, recs map[string]importkit.Record, k *importkit.KindReport) {
	id := strconv.FormatInt(n.ID, 10)
	if n.ReadOnly {
		k.Skip(kindNote, n.Title, "shared with the account")
		return
	}
	var rec *importkit.Record
	var dest importkit.Dest
	if x, ok := recs[id]; ok {
		rec = &x
		now, err := r.d.Notes.ImportedPageNow(ctx, u, x.Target)
		switch {
		case err == nil:
			dest = importkit.Dest{Exists: true, Tag: now.ETag}
		case !isNotFound(err):
			k.Fail(kindNote, n.Title, err)
			return
		}
	}
	d := importkit.Decide(n.ETag, rec, dest)
	switch {
	case d.Action == importkit.Skip:
		k.Skip(kindNote, n.Title, d.Reason)
		return
	case d.Action == importkit.Unchanged || r.opt.DryRun:
		k.Count(d.Action, int64(len(n.Content)))
		return
	}
	pageID := uuid.NewString()
	var prev *notes.ImportedPage
	if rec != nil {
		pageID = rec.Target
		if d.Action == importkit.Update || d.Overwrite {
			if now, err := r.d.Notes.ImportedPageNow(ctx, u, rec.Target); err == nil {
				prev = &now
				if d.Action == importkit.Update {
					prev.ETag = rec.TargetTag
				}
			}
		}
	}
	if err := r.led.Put(ctx, kindNote, importkit.Record{SourceID: id, SourceTag: n.ETag, Target: pageID}); err != nil {
		k.Fail(kindNote, n.Title, err)
		return
	}
	var size int64
	read := func(rel string) ([]byte, bool) {
		b, err := r.src.Notes().Attachment(ctx, n, rel)
		if err != nil {
			return nil, false
		}
		size += int64(len(b))
		return b, true
	}
	p := importer.Nextcloud(importer.NextcloudNote{Title: n.Title, Category: n.Category, Content: n.Content, Modified: n.Modified},
		NotebookName, pageID, read)
	put, err := r.d.Notes.PutImportedPage(ctx, u, book, p, n.Modified, prev)
	if errors.Is(err, notes.ErrChanged) {
		k.Skip(kindNote, n.Title, importkit.ReasonChangedHere)
		return
	}
	if err != nil {
		k.Fail(kindNote, n.Title, err)
		return
	}
	if n.Favorite {
		if _, err := r.d.Files.SetFavourite(ctx, u, put.Path, true); err != nil {
			k.Fail(kindNote, n.Title, fmt.Errorf("copied, but not starred: %w", err))
		}
	}
	if err := r.led.Put(ctx, kindNote, importkit.Record{SourceID: id, SourceTag: n.ETag, Target: put.ID, TargetTag: put.ETag}); err != nil {
		k.Fail(kindNote, n.Title, err)
		return
	}
	k.Count(d.Action, int64(len(n.Content))+size)
}

// isNotFound says whether a Hearth service answered "not found" (each
// package has its own refusal value; all carry 404).
func isNotFound(err error) bool {
	f, ok := fault.As(err)
	return ok && f.Status == 404
}
