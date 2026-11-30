package photoimport

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"hearth/internal/db/store"
	"hearth/internal/importkit"
)

// People: names, birth dates and the face boxes on each copied photo,
// kept as rows (photo_import_people, photo_import_faces) for Photos'
// people, step 7. The source's face vectors are not taken (Immich does
// not give them out, and they are of a model Hearth does not use): when
// Hearth's own face stage finds a face that overlaps an imported box, it
// takes that box's person, so named people arrive named. A photo's boxes
// are read again only when the people on it changed at the source (the
// sorted list kept on its details row), so a rerun asks nothing for the
// rest.

func (r *run) people(ctx context.Context) error {
	pk, fk := r.rep.Kind("people"), r.rep.Kind("faces")
	defer pk.Done()
	defer fk.Done()
	as, persons, err := r.src.WithPeople(ctx)
	if err != nil {
		return err
	}
	facts, err := r.readFacts(ctx)
	if err != nil {
		return err
	}
	recs, err := r.led.All(ctx, kindPerson)
	if err != nil {
		return err
	}
	q := store.New(r.d.Pool)
	put := func(p Person) error {
		tag := p.Updated.UTC().Format(time.RFC3339Nano) + "|" + p.Name
		if rec, ok := recs[p.ID]; ok && rec.SourceTag == tag && !rec.Pending() {
			return nil
		}
		var birth pgtype.Date
		if p.Birth != nil {
			birth = pgtype.Date{Time: *p.Birth, Valid: true}
		}
		if err := q.PutPhotoImportPerson(ctx, store.PutPhotoImportPersonParams{UserID: r.acct.ID, Source: r.src.ID(), Person: p.ID,
			Name: p.Name, BirthDate: birth, Hidden: p.Hidden, Favourite: p.Favourite, UpdatedAt: p.Updated}); err != nil {
			return err
		}
		recs[p.ID] = importkit.Record{SourceID: p.ID, SourceTag: tag, Target: p.ID, TargetTag: "kept"}
		return r.led.Put(ctx, kindPerson, recs[p.ID])
	}
	ids := make([]string, 0, len(persons))
	for id := range persons {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		p := persons[id]
		_, had := recs[id]
		if r.opt.DryRun {
			pk.Count(importkit.Create, 0)
			continue
		}
		before := recs[id].SourceTag
		if err := put(p); err != nil {
			pk.Fail(kindPerson, p.Name, err)
			continue
		}
		switch {
		case !had:
			pk.Count(importkit.Create, 0)
		case recs[id].SourceTag != before:
			pk.Count(importkit.Update, 0)
		default:
			pk.Count(importkit.Unchanged, 0)
		}
	}
	// Faces, for the copied photos whose people changed, a few at a time.
	var mu sync.Mutex
	ch := make(chan Asset)
	var wg sync.WaitGroup
	notHere := 0
	for range Parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for a := range ch {
				f := facts[a.ID]
				faces, err := r.src.Faces(ctx, a.ID)
				if err == nil {
					mu.Lock()
					err = r.keepFaces(ctx, q, f, a.People, faces, persons, put)
					mu.Unlock()
				}
				if err != nil {
					fk.Fail("faces", a.Name, err)
					continue
				}
				if len(f.People) == 0 {
					fk.Count(importkit.Create, 0)
				} else {
					fk.Count(importkit.Update, 0)
				}
			}
		}()
	}
	for _, a := range as {
		if ctx.Err() != nil {
			break
		}
		f, ok := facts[a.ID]
		switch {
		case !ok:
			notHere++
		case slices.Equal(f.People, a.People):
			fk.Count(importkit.Unchanged, 0)
		case r.opt.DryRun:
			fk.Count(importkit.Create, 0)
		default:
			ch <- a
		}
	}
	close(ch)
	wg.Wait()
	if notHere > 0 {
		r.rep.Notes = append(r.rep.Notes, strconv.Itoa(notHere)+" photos with people on them are not in Hearth (not copied): their faces are not kept")
	}
	return ctx.Err()
}

// keepFaces replaces one file's imported boxes with the source's.
func (r *run) keepFaces(ctx context.Context, q *store.Queries, f factRow, people []string, faces []Face, persons map[string]Person, put func(Person) error) error {
	if err := q.ClearPhotoImportFaces(ctx, store.ClearPhotoImportFacesParams{UserID: r.acct.ID, FileID: f.FileID}); err != nil {
		return err
	}
	for _, fc := range faces {
		if fc.Person == "" {
			continue // a face Immich found and nobody named
		}
		p, ok := persons[fc.Person]
		if !ok {
			// A person not listed on any photo (a hidden one): known
			// from the face itself.
			p = fc.P
		}
		if err := put(p); err != nil {
			return err
		}
		if err := q.AddPhotoImportFace(ctx, store.AddPhotoImportFaceParams{UserID: r.acct.ID, FileID: f.FileID, Source: r.src.ID(),
			Face: fc.ID, Person: fc.Person, X1: int32(fc.X1), Y1: int32(fc.Y1), X2: int32(fc.X2), Y2: int32(fc.Y2),
			ImageWidth: int32(fc.W), ImageHeight: int32(fc.H)}); err != nil {
			return err
		}
	}
	// The source's list as it named it, so the next run compares like
	// with like.
	if people == nil {
		people = []string{}
	}
	return q.SetPhotoImportPeople(ctx, store.SetPhotoImportPeopleParams{UserID: r.acct.ID, FileID: f.FileID, People: people})
}
