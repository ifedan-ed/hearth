package photoimport

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"hearth/internal/db/store"
	"hearth/internal/importkit"
)

// Details: what the source says of each file beyond its bytes, kept in
// photo_import_assets (one row per file, gone with it) and laid by Photos
// over what the file says (internal/photos, ApplyImported). The source's
// own corrections (a date, a place, a description changed in Immich are
// kept beside the original there, never in it) so arrive in Hearth too.
//
// Favourite and archive are the person's to change in Hearth as well, so
// they are set once and then compared on every run: what the import last
// set (fav_applied, arch_applied) against what Hearth has now. Different:
// the person changed it here, and it is kept (and reported). The same,
// and the source changed: the source's new value is followed. A
// favourite is only ever added by a first copy, never taken away from a
// file the person had starred.

type factRow = store.PhotoImportAsset

// readFacts reads the details kept so far, by the source's asset id.
func (r *run) readFacts(ctx context.Context) (map[string]factRow, error) {
	rows, err := store.New(r.d.Pool).PhotoImportFacts(ctx, store.PhotoImportFactsParams{UserID: r.acct.ID, Source: r.src.ID()})
	if err != nil {
		return nil, err
	}
	out := make(map[string]factRow, len(rows))
	for _, f := range rows {
		out[f.SourceAsset] = f
	}
	return out, nil
}

// factsParams is what is kept of an asset.
func (r *run) factsParams(a Asset, file int64) store.PutPhotoImportFactsParams {
	p := store.PutPhotoImportFactsParams{UserID: r.acct.ID, FileID: file, Source: r.src.ID(), SourceAsset: a.ID,
		Latitude: a.Lat, Longitude: a.Lon, Description: a.Description, Rating: int16(max(0, min(5, a.Rating))),
		Favourite: a.Favourite, Archived: a.Archived, Stack: a.Stack, StackPrimary: a.StackPrimary}
	if a.HasDate {
		t := a.Taken.UTC()
		p.TakenAt, p.TakenLocal, p.TzOffset = &t, pgtype.Timestamp{Time: a.Local, Valid: true}, a.Offset
	}
	return p
}

// sameFacts says whether the kept row already says what the source says.
func sameFacts(f factRow, p store.PutPhotoImportFactsParams) bool {
	eqTime := func(a, b *time.Time) bool { return (a == nil) == (b == nil) && (a == nil || a.Equal(*b)) }
	eqF := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	eqI := func(a, b *int16) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	return f.FileID == p.FileID && eqTime(f.TakenAt, p.TakenAt) && f.TakenLocal.Valid == p.TakenLocal.Valid &&
		(!f.TakenLocal.Valid || f.TakenLocal.Time.Equal(p.TakenLocal.Time)) && eqI(f.TzOffset, p.TzOffset) &&
		eqF(f.Latitude, p.Latitude) && eqF(f.Longitude, p.Longitude) && f.Description == p.Description && f.Rating == p.Rating &&
		f.Favourite == p.Favourite && f.Archived == p.Archived && f.Stack == p.Stack && f.StackPrimary == p.StackPrimary
}

// details keeps the details of every copied, unchanged and present asset
// of this run, puts the new files in the index with them, and applies
// favourites and archive.
func (r *run) details(ctx context.Context, us []*unit) error {
	dk := r.rep.Kind("details")
	defer dk.Done()
	q := store.New(r.d.Pool)
	fileOf := map[string]int64{}
	var done []*member
	var touched []int64
	for _, u := range us {
		for _, m := range u.members {
			if m.file == 0 || m.step == stepSkip {
				continue
			}
			fileOf[m.a.ID] = m.file
			done = append(done, m)
			p := r.factsParams(m.a, m.file)
			old, had := r.facts[m.a.ID]
			if had && sameFacts(old, p) {
				dk.Count(importkit.Unchanged, 0)
				continue
			}
			if err := q.PutPhotoImportFacts(ctx, p); err != nil {
				dk.Fail("details", m.a.Name, err)
				continue
			}
			if had && old.FileID == m.file {
				dk.Count(importkit.Update, 0)
			} else {
				dk.Count(importkit.Create, 0)
			}
			touched = append(touched, m.file)
		}
	}
	// Live Photos: the still's row names its video's file.
	for _, m := range done {
		if m.a.LiveVideo == "" {
			continue
		}
		vid, ok := fileOf[m.a.LiveVideo]
		if !ok {
			if f, kept := r.facts[m.a.LiveVideo]; kept {
				vid, ok = f.FileID, true
			}
		}
		if old := r.facts[m.a.ID]; ok && (old.LiveVideo == nil || *old.LiveVideo != vid || old.FileID != m.file) {
			if err := q.SetPhotoImportLive(ctx, store.SetPhotoImportLiveParams{UserID: r.acct.ID, FileID: m.file, Video: &vid}); err != nil {
				return err
			}
			touched = append(touched, m.file, vid)
		}
	}
	slices.Sort(touched)
	touched = slices.Compact(touched)
	for i := 0; i < len(touched); i += 500 {
		if err := r.d.Photos.IndexNow(ctx, r.acct.files(), touched[i:min(i+500, len(touched))]); err != nil {
			return err
		}
	}
	return r.marks(ctx, done, dk)
}

// marks applies favourites and archive (see the top of this file).
func (r *run) marks(ctx context.Context, ms []*member, dk *importkit.KindReport) error {
	q := store.New(r.d.Pool)
	u := r.acct.files()
	for i := 0; i < len(ms); i += 1000 {
		batch := ms[i:min(i+1000, len(ms))]
		ids := make([]int64, len(batch))
		for j, m := range batch {
			ids[j] = m.file
		}
		ex, err := r.d.Files.ExtrasOf(ctx, u, ids)
		if err != nil {
			return err
		}
		arch := map[int64]bool{}
		rows, err := q.ImportArchived(ctx, store.ImportArchivedParams{UserID: r.acct.ID, Ids: ids})
		if err != nil {
			return err
		}
		for _, row := range rows {
			arch[row.FileID] = row.Archived
		}
		for _, m := range batch {
			old := r.facts[m.a.ID]
			fresh := old.FileID != m.file // a new row: nothing applied yet
			favApplied, archApplied := old.FavApplied, old.ArchApplied
			if fresh {
				favApplied, archApplied = nil, nil
			}
			// Files' favourite (one value for Files and Photos), set on
			// the file wherever it is: a photo the account had already
			// may be outside Photos' folders.
			fav, err := r.mark(ctx, m, "favourite", favApplied, ex.Favourite[m.file], m.a.Favourite, true, dk, func(on bool) error {
				ns, err := r.d.Files.ByIDs(ctx, u, []int64{m.file})
				if err != nil || len(ns) != 1 {
					return fmt.Errorf("the file is gone (%v)", err)
				}
				_, err = r.d.Files.SetFavourite(ctx, u, ns[0].Path, on)
				return err
			})
			if err != nil {
				dk.Fail("favourite", m.a.Name, err)
				continue
			}
			cur, indexed := arch[m.file]
			ar := archApplied
			if indexed {
				ar, err = r.mark(ctx, m, "archive", archApplied, cur, m.a.Archived, false, dk, func(on bool) error {
					_, err := r.d.Photos.Mark(ctx, u, []int64{m.file}, &on, nil)
					return err
				})
				if err != nil {
					dk.Fail("archive", m.a.Name, err)
					continue
				}
			}
			if !eqBool(fav, favApplied) || !eqBool(ar, archApplied) {
				if err := q.SetPhotoImportMarks(ctx, store.SetPhotoImportMarksParams{UserID: r.acct.ID, FileID: m.file, Fav: fav, Arch: ar}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// mark decides one mark and sets it when it must: applied is what the
// import last set (nil: never), now what Hearth has, src what the source
// says. addOnly: a first copy only ever turns it on. It returns what the
// import has now set.
func (r *run) mark(ctx context.Context, m *member, what string, applied *bool, now, src, addOnly bool, dk *importkit.KindReport,
	set func(bool) error) (*bool, error) {
	switch {
	case applied == nil && (src == now || (addOnly && !src)):
		// Nothing to do now (a person's own star stays).
		return &src, nil
	case applied == nil:
	case now == src:
		// Hearth and the source agree (the person did what the source
		// did, or nothing changed).
		return &src, nil
	case now != *applied:
		// Changed in Hearth since the import set it: kept, and said.
		dk.Skip(what, m.a.Name, what+" changed in Hearth since it was copied; kept")
		return applied, nil
	case src == *applied:
		return applied, nil
	}
	if err := set(src); err != nil {
		return applied, err
	}
	return &src, nil
}

func eqBool(a, b *bool) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
