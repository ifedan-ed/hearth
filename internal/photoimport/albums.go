package photoimport

import (
	"context"
	"fmt"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/importkit"
)

// Albums: kept as rows (photo_import_albums and their members by file)
// for Photos' albums, step 4, to make into its own; that step does not
// exist yet, so nothing is shown from them now. An album's members are
// the files its assets became: one the import did not copy (in the
// trash, someone else's, left by --max-bytes) is missing from it, said in
// the report, and the album is read again on the next run until it is
// whole. Who an album is shared with goes in the report only: sharing in
// Hearth is set up by hand, never copied.

// albumWhole is the ledger's mark of an album all of whose members are in
// Hearth.
const albumWhole = "whole"

func (r *run) albums(ctx context.Context) error {
	ak := r.rep.Kind("albums")
	defer ak.Done()
	as, left, err := r.src.Albums(ctx)
	if err != nil {
		return err
	}
	for _, l := range left {
		ak.Skip(l.Kind, l.Name, l.Reason)
	}
	recs, err := r.led.All(ctx, kindAlbum)
	if err != nil {
		return err
	}
	// The files copied so far, this run's included.
	facts, err := r.readFacts(ctx)
	if err != nil {
		return err
	}
	q := store.New(r.d.Pool)
	for _, a := range as {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(a.SharedWith) > 0 {
			r.rep.Shared = append(r.rep.Shared, SharedAlbum{Album: a.Name, With: a.SharedWith})
		}
		rec, had := recs[a.ID]
		if had && !rec.Pending() && rec.SourceTag == a.Tag && rec.TargetTag == albumWhole {
			ak.Count(importkit.Unchanged, 0)
			continue
		}
		action := importkit.Create
		if had {
			action = importkit.Update
		}
		if r.opt.DryRun {
			ak.Count(action, 0)
			continue
		}
		if err := r.album(ctx, q, a, facts); err != nil {
			ak.Fail(kindAlbum, a.Name, err)
			continue
		}
		ak.Count(action, 0)
	}
	return nil
}

// album keeps one album and its members.
func (r *run) album(ctx context.Context, q *store.Queries, a Album, facts map[string]factRow) error {
	ids, err := r.src.Members(ctx, a)
	if err != nil {
		return err
	}
	if err := r.led.Put(ctx, kindAlbum, importkit.Record{SourceID: a.ID, SourceTag: a.Tag, Target: a.ID}); err != nil {
		return err
	}
	var fs []int64
	seen := map[int64]bool{}
	for _, id := range ids {
		if f, ok := facts[id]; ok && !seen[f.FileID] {
			seen[f.FileID] = true
			fs = append(fs, f.FileID)
		}
	}
	var cover *int64
	if f, ok := facts[a.Cover]; ok {
		cover = &f.FileID
	}
	order := a.Order
	if order != "asc" {
		order = "desc"
	}
	if err := q.PutPhotoImportAlbum(ctx, store.PutPhotoImportAlbumParams{UserID: r.acct.ID, Source: r.src.ID(), Album: a.ID,
		Name: a.Name, Description: a.Description, SortOrder: order, Cover: cover, CreatedAt: a.Created, UpdatedAt: a.Updated}); err != nil {
		return err
	}
	if err := q.ClearPhotoImportAlbumAssets(ctx, store.ClearPhotoImportAlbumAssetsParams{UserID: r.acct.ID, Source: r.src.ID(), Album: a.ID}); err != nil {
		return err
	}
	if err := q.AddPhotoImportAlbumAssets(ctx, store.AddPhotoImportAlbumAssetsParams{UserID: r.acct.ID, Source: r.src.ID(), Album: a.ID, Files: fs}); err != nil {
		return err
	}
	mark := albumWhole
	if missing := len(ids) - len(fs); missing > 0 {
		mark = fmt.Sprintf("%d missing", missing)
		r.rep.Notes = append(r.rep.Notes, fmt.Sprintf("album %q: %d of its %d photos are not in Hearth (not copied); kept without them", a.Name, missing, len(ids)))
	}
	return r.led.Put(ctx, kindAlbum, importkit.Record{SourceID: a.ID, SourceTag: a.Tag, Target: a.ID, TargetTag: mark})
}

// listAlbums counts the albums for the listing.
func (r *run) listAlbums(ctx context.Context) error {
	as, left, err := r.src.Albums(ctx)
	if err != nil {
		return err
	}
	n := 0
	var names []string
	for _, a := range as {
		n++
		if len(names) < 5 {
			names = append(names, a.Name)
		}
	}
	r.rep.Available = append(r.rep.Available, importkit.Listed{Kind: "albums", Name: strings.Join(names, ", "), Items: n})
	r.rep.Left = append(r.rep.Left, left...)
	return nil
}
