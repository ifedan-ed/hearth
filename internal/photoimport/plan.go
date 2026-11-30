package photoimport

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/importkit"
	"hearth/internal/photos"
	"hearth/internal/photos/place"
)

// Planning: what to do with each asset, decided before anything is
// downloaded, from the source's listing, the ledger and what the account
// has. Everything here reads; nothing is written until copy.go.

// Margin is how far before the last complete run's start an incremental
// rerun asks the source for changes, so a clock a little off between the
// two servers loses nothing.
const Margin = 10 * time.Minute

// What happens to one asset (importkit's actions, and one of its own).
type step int

const (
	stepCreate    step = iota // download and write
	stepUpdate                // download and write over the earlier copy
	stepUnchanged             // nothing to read or write
	stepPresent               // the account has the same bytes: recorded against that file
	stepSkip                  // left, for the reason given
)

// member is one asset of a unit, with what to do.
type member struct {
	a    Asset
	step step
	// rec is the ledger's record (nil: never copied).
	rec *importkit.Record
	// reason says why it is skipped.
	reason string
	// file is the Hearth file it is (unchanged, present, update) or will
	// be; path its path now, or where it goes (base: before a clash).
	file int64
	etag string
	path string
	// clash: path is taken by other content; the copy takes the clash
	// name (place.Clash) once its hash is known.
	clash bool
	// overwrite: the place written holds this import's own unfinished
	// copy.
	overwrite bool
	// clashed: the copy took its clash name (its pair's partner then
	// takes the same).
	clashed bool
}

// unit is what is placed together: one asset, or a pair (a Live Photo's
// still and video; a RAW and its JPEG), the still first, so its hash is
// known when its partner is placed (a pair's files take the still's
// clash name).
type unit struct {
	members []*member
}

func (u *unit) bytes() int64 {
	var n int64
	for _, m := range u.members {
		if m.step == stepCreate || m.step == stepUpdate {
			n += m.a.Size
		}
	}
	return n
}

// sourceTag is what the ledger keeps of an asset's content: its checksum
// and size; a new checksum is new content (a replaced original).
func sourceTag(a Asset) string {
	return hex.EncodeToString(a.SHA1) + "|" + strconv.FormatInt(a.Size, 10)
}

// units groups the assets: a Live Photo's video goes with its still; a
// RAW goes with the one JPEG (or HEIC) of the same name taken at the same
// second; everything else alone. The order is by placing time, then id,
// so a run places the same way each time (the first of two same names in
// a month keeps the name).
func units(as []Asset, mimeOf func(name string) string) []*unit {
	byID := make(map[string]Asset, len(as))
	for _, a := range as {
		byID[a.ID] = a
	}
	taken := map[string]bool{} // ids already in a unit
	var out []*unit
	add := func(ms ...Asset) {
		u := &unit{}
		for _, a := range ms {
			taken[a.ID] = true
			u.members = append(u.members, &member{a: a})
		}
		out = append(out, u)
	}
	sorted := append([]Asset(nil), as...)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].Placed.Equal(sorted[j].Placed) {
			return sorted[i].Placed.Before(sorted[j].Placed)
		}
		return sorted[i].ID < sorted[j].ID
	})
	// RAW pairs: one RAW and one still of the same stem at the same second.
	type shot struct {
		stem string
		at   int64
	}
	raws, stills := map[shot][]Asset{}, map[shot][]Asset{}
	for _, a := range sorted {
		s := shot{strings.ToLower(strings.TrimSuffix(a.Name, path.Ext(a.Name))), a.Placed.Unix()}
		switch t := mimeOf(a.Name); {
		case photos.IsRAW(t):
			raws[s] = append(raws[s], a)
		case photos.IsStill(t):
			stills[s] = append(stills[s], a)
		}
	}
	liveVideos := map[string]bool{}
	for _, a := range as {
		if a.LiveVideo != "" {
			liveVideos[a.LiveVideo] = true
		}
	}
	rawOf := map[string]Asset{}
	for s, rs := range raws {
		if len(rs) == 1 && len(stills[s]) == 1 {
			rawOf[stills[s][0].ID] = rs[0]
		}
	}
	for _, a := range sorted {
		if taken[a.ID] {
			continue
		}
		if v, ok := byID[a.LiveVideo]; ok && a.LiveVideo != "" && !taken[v.ID] {
			add(a, v)
			continue
		}
		if r, ok := rawOf[a.ID]; ok && !taken[r.ID] {
			add(a, r)
			continue
		}
		if !liveVideos[a.ID] { // a Live Photo's video is placed with its still
			add(a)
		}
	}
	// A video whose still is not in the listing (an incremental run that
	// lists only the video) goes alone.
	for _, a := range sorted {
		if !taken[a.ID] {
			add(a)
		}
	}
	return out
}

// planner holds what planning reads once per run.
type planner struct {
	r *run
	// recs are the ledger's asset records.
	recs map[string]importkit.Record
	// here are the account's files the records point at, by id.
	here map[int64]store.ImportEntriesRow
	// have are files the account already holds, by SHA-1 (hex).
	have map[string]store.ImportEntriesRow
	// folders are the names in each month folder (listed once), and
	// reserved the places this run has given out.
	folders  map[string]map[string]bool
	reserved map[string]bool
}

// plan decides every member of every unit.
func (r *run) plan(ctx context.Context, us []*unit) error {
	recs, err := r.led.All(ctx, kindAsset)
	if err != nil {
		return err
	}
	p := &planner{r: r, recs: recs, here: map[int64]store.ImportEntriesRow{}, have: map[string]store.ImportEntriesRow{},
		folders: map[string]map[string]bool{}, reserved: map[string]bool{}}
	if err := p.readHere(ctx, us); err != nil {
		return err
	}
	if err := p.readHave(ctx, us); err != nil {
		return err
	}
	for _, u := range us {
		for _, m := range u.members {
			if err := p.decide(ctx, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// readHere reads, in one query, the files earlier runs made.
func (p *planner) readHere(ctx context.Context, us []*unit) error {
	var ids []int64
	for _, u := range us {
		for _, m := range u.members {
			if rec, ok := p.recs[m.a.ID]; ok && !rec.Pending() {
				if id, err := strconv.ParseInt(rec.Target, 10, 64); err == nil {
					ids = append(ids, id)
				}
			}
		}
	}
	rows, err := store.New(p.r.d.Pool).ImportEntries(ctx, store.ImportEntriesParams{StorageKey: p.r.acct.home(), Ids: ids})
	if err != nil {
		return err
	}
	for _, e := range rows {
		p.here[e.ID] = e
	}
	return nil
}

// readHave finds the assets never copied whose bytes the account already
// holds: by the SHA-1 Photos keeps for every picture it has read, and,
// for files Photos has not read (outside its folders, or not yet), by
// hashing the account's files of the same size on the spot, which costs
// a local read, never a download.
func (p *planner) readHave(ctx context.Context, us []*unit) error {
	var sums [][]byte
	sizes := map[int64]bool{}
	for _, u := range us {
		for _, m := range u.members {
			if _, ok := p.recs[m.a.ID]; !ok && len(m.a.SHA1) == 20 {
				sums = append(sums, m.a.SHA1)
				sizes[m.a.Size] = true
			}
		}
	}
	if len(sums) == 0 {
		return nil
	}
	q := store.New(p.r.d.Pool)
	rows, err := q.ImportFilesBySha1(ctx, store.ImportFilesBySha1Params{StorageKey: p.r.acct.home(), Sums: sums})
	if err != nil {
		return err
	}
	for _, r := range rows {
		p.have[hex.EncodeToString(r.Sha1)] = store.ImportEntriesRow{ID: r.ID, Etag: r.Etag, Size: r.Size}
	}
	list := make([]int64, 0, len(sizes))
	for s := range sizes {
		list = append(list, s)
	}
	cands, err := q.ImportUnhashedOfSizes(ctx, store.ImportUnhashedOfSizesParams{StorageKey: p.r.acct.home(), Sizes: list})
	if err != nil {
		return err
	}
	for _, c := range cands {
		sum, err := p.hashLocal(ctx, c.ID)
		if errors.Is(err, files.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("hashing a file of the account's: %w", err)
		}
		if _, ok := p.have[sum]; !ok {
			p.have[sum] = store.ImportEntriesRow{ID: c.ID, Etag: c.Etag, Size: c.Size}
		}
	}
	return nil
}

// hashLocal is the SHA-1 of one of the account's files, read through
// Files.
func (p *planner) hashLocal(ctx context.Context, id int64) (string, error) {
	src, _, err := p.r.d.Files.OpenEntry(ctx, id)
	if err != nil {
		return "", err
	}
	rc, err := src.Open(ctx)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	h := sha1.New()
	if _, err := io.Copy(h, rc); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// decide decides one member.
func (p *planner) decide(ctx context.Context, m *member) error {
	if rec, ok := p.recs[m.a.ID]; ok {
		m.rec = &rec
		if rec.Pending() {
			// Begun and not finished: written again where it was going
			// (to its temporary name, if its place was taken).
			m.step, m.path = stepCreate, rec.Target
			if isTemp(rec.Target) {
				m.path, m.clash = place.Path(photos.PhotosFolder, m.a.Placed, m.a.Name), true
			}
			_, err := p.r.d.Files.Stat(ctx, p.r.acct.files(), rec.Target)
			switch {
			case err == nil:
				m.overwrite = true
			case !errors.Is(err, files.ErrNotFound):
				return err
			}
			p.reserved[rec.Target] = true
			return nil
		}
		id, _ := strconv.ParseInt(rec.Target, 10, 64)
		e, exists := p.here[id]
		d := importkit.Decide(sourceTag(m.a), &rec, importkit.Dest{Exists: exists, Tag: e.Etag})
		m.file, m.etag, m.path = id, e.Etag, e.Path
		switch d.Action {
		case importkit.Unchanged:
			m.step = stepUnchanged
		case importkit.Update:
			m.step = stepUpdate
		default:
			m.step, m.reason = stepSkip, d.Reason
		}
		return nil
	}
	if e, ok := p.have[hex.EncodeToString(m.a.SHA1)]; ok && len(m.a.SHA1) == 20 {
		m.step, m.file, m.etag = stepPresent, e.ID, e.Etag
		return nil
	}
	m.step = stepCreate
	m.path = place.Path(photos.PhotosFolder, m.a.Placed, m.a.Name)
	taken, err := p.taken(ctx, m.path)
	if err != nil {
		return err
	}
	m.clash = taken
	if !taken {
		p.reserved[m.path] = true
	}
	return nil
}

// taken says whether a place is used: by a file in the account (each
// month folder listed once per run) or by an earlier unit of this run.
func (p *planner) taken(ctx context.Context, at string) (bool, error) {
	if p.reserved[at] {
		return true, nil
	}
	dir := path.Dir(at)
	names, ok := p.folders[dir]
	if !ok {
		names = map[string]bool{}
		_, kids, err := p.r.d.Files.List(ctx, p.r.acct.files(), dir)
		if err != nil && !errors.Is(err, files.ErrNotFound) {
			return false, err
		}
		for _, k := range kids {
			names[k.Name] = true
		}
		p.folders[dir] = names
	}
	return names[path.Base(at)], nil
}
