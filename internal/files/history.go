package files

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files/section"
	"hearth/internal/quota"
	"hearth/internal/storage"
)

// ------------------------------------------------------------- versions --

// versionPath is where one version's bytes are in the primary store.
func versionPath(fileID, versionID int64) string {
	return "versions/" + strconv.FormatInt(fileID, 10) + "/" + strconv.FormatInt(versionID, 10)
}

// lastVersionID is the last version id given out in this process.
var lastVersionID atomic.Int64

// versionID is the time in microseconds, or one more than the last id
// given out when that is not later.
func versionID() int64 {
	for {
		last, now := lastVersionID.Load(), time.Now().UnixMicro()
		next := max(now, last+1)
		if lastVersionID.CompareAndSwap(last, next) {
			return next
		}
	}
}

// Version is one kept content of a file.
type Version struct {
	ID         int64     `json:"id"`
	Size       int64     `json:"size"`
	MTime      time.Time `json:"mtime"`
	Author     string    `json:"author"`
	AuthorName string    `json:"authorName"`
	Label      string    `json:"label"`
}

// Versions lists a file's kept contents, newest first.
func (s *Service) Versions(ctx context.Context, u User, p string) ([]Version, error) {
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return nil, err
	}
	rows, err := store.New(s.pool).ListVersions(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Version, len(rows))
	for i, r := range rows {
		out[i] = Version{ID: r.VersionID, Size: r.Size, MTime: r.Mtime, Author: r.Author, AuthorName: r.AuthorName, Label: r.Label}
	}
	return out, nil
}

// ReadVersion opens a kept content.
func (s *Service) ReadVersion(ctx context.Context, u User, p string, vid int64) (Node, Version, interface {
	Read([]byte) (int, error)
	Close() error
}, error) {
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return Node{}, Version{}, nil, err
	}
	v, err := store.New(s.pool).GetVersion(ctx, store.GetVersionParams{FileID: n.ID, VersionID: vid})
	if db.NotFound(err) {
		return Node{}, Version{}, nil, ErrNotFound
	}
	if err != nil {
		return Node{}, Version{}, nil, err
	}
	r, err := s.primary.Read(ctx, versionPath(n.ID, vid), 0, -1)
	if err != nil {
		return Node{}, Version{}, nil, mapStorageErr(err)
	}
	return n, Version{ID: v.VersionID, Size: v.Size, MTime: v.Mtime, Label: v.Label}, r, nil
}

// LabelVersion names a version (named versions are never thinned out).
func (s *Service) LabelVersion(ctx context.Context, u User, p string, vid int64, label string) error {
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return err
	}
	if !n.Perm.Has(PermUpdate) {
		return ErrForbidden
	}
	c, err := store.New(s.pool).LabelVersion(ctx, store.LabelVersionParams{FileID: n.ID, VersionID: vid, Label: strings.TrimSpace(label)})
	if err == nil && c == 0 {
		return ErrNotFound
	}
	return err
}

// expireVersions thins a file's versions: one per 2
// seconds in the first 10 seconds, per 10 seconds in the first minute, per
// minute in the first hour, per hour in
// the first day, per day in the first month, per week after; named ones
// always stay, and so does the last state before another person's change
// (beforeOthers); at most MaxVersions unnamed. A version's age is its
// content's (its time), not when it was put aside: a
// history written in one go (the server importer writes a file's old
// contents oldest first, each with its own date) keeps its dates apart.
func (s *Service) expireVersions(ctx context.Context, file store.FsEntry) error {
	fileID := file.ID
	q := store.New(s.pool)
	rows, err := q.ListVersions(ctx, fileID)
	if err != nil {
		return err
	}
	owner, _ := HomeOwner(file.StorageKey)
	others := beforeOthers(rows, owner)
	now := time.Now()
	var drop []int64
	lastSlot := map[string]bool{}
	kept := 0
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].Mtime.Equal(rows[j].Mtime) {
			return rows[i].Mtime.After(rows[j].Mtime)
		}
		return rows[i].VersionID > rows[j].VersionID
	})
	for _, r := range rows {
		if r.Label != "" {
			continue
		}
		age := now.Sub(r.Mtime)
		var step time.Duration
		switch {
		case age < 10*time.Second:
			step = 2 * time.Second
		case age < time.Minute:
			step = 10 * time.Second
		case age < time.Hour:
			step = time.Minute
		case age < 24*time.Hour:
			step = time.Hour
		case age < 30*24*time.Hour:
			step = 24 * time.Hour
		default:
			step = 7 * 24 * time.Hour
		}
		slot := step.String() + ":" + strconv.FormatInt(r.Mtime.UnixMicro()/step.Microseconds(), 10)
		if lastSlot[slot] && !others[r.VersionID] || kept >= s.opt.MaxVersions {
			drop = append(drop, r.VersionID)
			continue
		}
		lastSlot[slot] = true
		kept++
	}
	// Retention may keep some (retention.go): asked only when some would go.
	if len(drop) > 0 {
		if drop, err = s.versionsKept(ctx, fileID, drop); err != nil {
			return err
		}
	}
	for _, vid := range drop {
		_ = s.primary.Remove(ctx, versionPath(fileID, vid))
		if err := q.DeleteVersion(ctx, store.DeleteVersionParams{FileID: fileID, VersionID: vid}); err != nil {
			return err
		}
	}
	return nil
}

// beforeOthers picks the versions somebody else's save set aside. A
// version's author is who made the save after it, so in the order they were
// set aside (rows: the newest first) these are the ones whose author is not
// the author of the version before. Who wrote the oldest one is not
// recorded: in a person's own files it counts as theirs (owner), elsewhere
// it stays.
func beforeOthers(rows []store.ListVersionsRow, owner int64) map[int64]bool {
	out := map[int64]bool{}
	for i, r := range rows {
		writer := owner
		if i+1 < len(rows) {
			writer = by(rows[i+1])
		} else if owner == 0 {
			writer = -1
		}
		if by(r) != writer {
			out[r.VersionID] = true
		}
	}
	return out
}

// by is who set a version aside; 0 when not recorded, or their account is
// gone.
func by(r store.ListVersionsRow) int64 {
	if r.AuthorID == nil {
		return 0
	}
	return *r.AuthorID
}

// ---------------------------------------------------------------- trash --

func trashPath(id int64) string { return "trash/" + strconv.FormatInt(id, 10) }

// trashKey is the storage key a trashed item's cache rows live under while
// it is in the trash, its path there "".
func trashKey(id int64) string { return "trash:" + strconv.FormatInt(id, 10) }

// TrashItem is one deleted item.
type TrashItem struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	OriginalPath string    `json:"originalPath"` // where it was, in one's own tree
	IsDir        bool      `json:"isDir"`
	Size         int64     `json:"size"`
	DeletedAt    time.Time `json:"deletedAt"`
	Mime         string    `json:"mime"`
	// Virus: the virus scan found something in it (findings.go).
	Virus bool `json:"virus,omitempty"`
}

// trashMounts are the storages whose trash one may see: one's own, and
// spaces' libraries where one may delete.
func (s *Service) trashMounts(ctx context.Context, u User) (map[string]*mount, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	out := map[string]*mount{}
	for _, m := range ms {
		if m.versioned && m.root == "" && (m.perm.Has(PermDelete) || m.sawTrash) && (m.kind == MountHome || m.kind == MountLibrary) {
			out[m.key] = m
		}
	}
	return out, nil
}

// Trash lists one's deleted items.
func (s *Service) Trash(ctx context.Context, u User) ([]TrashItem, error) {
	ms, err := s.trashMounts(ctx, u)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(ms))
	for k := range ms {
		keys = append(keys, k)
	}
	rows, err := store.New(s.pool).ListTrash(ctx, keys)
	if err != nil {
		return nil, err
	}
	out := make([]TrashItem, len(rows))
	tkeys := make([]string, len(rows))
	for i, r := range rows {
		out[i] = TrashItem{ID: r.ID, Name: r.Name, OriginalPath: userPathOf(ms[r.OwnerKey], r.OriginalPath), IsDir: r.IsDir,
			Size: r.Size, DeletedAt: r.DeletedAt, Mime: mimeOf(r.Name, r.IsDir)}
		tkeys[i] = trashKey(r.ID)
		// Out of an end-to-end folder: its server name says nothing.
		if e2eeName.MatchString(r.Name) && s.InEndToEnd(ctx, r.OwnerKey, r.OriginalPath) {
			out[i].Name = "Encrypted file"
			if r.IsDir {
				out[i].Name = "Encrypted folder"
			}
		}
	}
	// The virus scan's mark, in one query for the whole list.
	marked, err := store.New(s.pool).TrashFindings(ctx, tkeys)
	if err != nil {
		return nil, err
	}
	for _, k := range marked {
		for i := range out {
			if tkeys[i] == k {
				out[i].Virus = true
			}
		}
	}
	return out, nil
}

// trashItem finds one of one's deleted items.
func (s *Service) trashItem(ctx context.Context, u User, id int64) (store.TrashItem, *mount, error) {
	ms, err := s.trashMounts(ctx, u)
	if err != nil {
		return store.TrashItem{}, nil, err
	}
	it, err := store.New(s.pool).GetTrash(ctx, id)
	if db.NotFound(err) || (err == nil && ms[it.OwnerKey] == nil) {
		return store.TrashItem{}, nil, ErrNotFound
	}
	return it, ms[it.OwnerKey], err
}

// DeleteTrash removes a deleted item for good; id 0 empties one's trash.
func (s *Service) DeleteTrash(ctx context.Context, u User, id int64) error {
	if id != 0 {
		it, _, err := s.trashItem(ctx, u, id)
		if err != nil {
			return err
		}
		if err := s.mayPurge(ctx, it); err != nil {
			return err
		}
		return s.purge(ctx, it)
	}
	items, err := s.Trash(ctx, u)
	if err != nil {
		return err
	}
	// What retention keeps stays; the rest goes, and the person is told
	// that some was kept.
	var kept error
	for _, it := range items {
		row, _, err := s.trashItem(ctx, u, it.ID)
		if err != nil {
			continue
		}
		if err := s.mayPurge(ctx, row); err != nil {
			kept = err
			continue
		}
		if err := s.purge(ctx, row); err != nil {
			return err
		}
	}
	return kept
}

// purge removes a trash item for good: its bytes, its rows and the kept
// versions of everything in it. It holds the item's place exclusively, as
// a restore does, and looks again under the hold: a restore that began
// first is finished before (hold), and then there is nothing left to
// purge; one that comes later finds the item gone. Without the hold a
// purge could run between a restore's rename and its record, leaving
// bytes without rows and an intent that could never be finished.
func (s *Service) purge(ctx context.Context, it store.TrashItem) error {
	return s.hold(ctx, section.Set{Excl: []section.Place{place(trashKey(it.ID), "")}}, func(h *held) error {
		if _, err := h.q.GetTrash(ctx, it.ID); db.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		return h.purgeHeld(ctx, it.ID)
	})
}

// purgeHeld is purge's work, under a hold of the item's place.
func (h *held) purgeHeld(ctx context.Context, id int64) error {
	// The kept versions of everything in it go too, bytes and rows.
	if err := h.s.removeFileData(ctx, trashKey(id)); err != nil {
		return err
	}
	if err := h.s.primary.Remove(ctx, trashPath(id)); err != nil && mapStorageErr(err) != ErrNotFound {
		return err
	}
	if err := h.q.DeleteStorageEntries(ctx, trashKey(id)); err != nil {
		return err
	}
	return h.q.DeleteTrash(ctx, id)
}

// ExpireTrash removes items deleted more than TrashDays ago (run daily),
// but those retention keeps (retention.go: judged in the query).
func (s *Service) ExpireTrash(ctx context.Context) (int, error) {
	rows, err := store.New(s.pool).ExpiredTrashFree(ctx, time.Now().AddDate(0, 0, -s.opt.TrashDays))
	if err != nil {
		return 0, err
	}
	n := 0
	var first error
	for _, it := range rows {
		if err := s.purge(ctx, it); err != nil {
			// One that cannot go does not keep the others.
			s.log.ErrorContext(ctx, "files: an old item in the trash was not removed", "item", it.ID, "err", err)
			if first == nil {
				first = err
			}
			continue
		}
		n++
	}
	return n, first
}

// ---------------------------------------------------------------- quota --

// Quota is how much space one uses and may use (-1: no limit).
type Quota struct {
	Used  int64 `json:"used"`
	Limit int64 `json:"limit"`
}

// QuotaOf is one's own files' use and limit.
func (s *Service) QuotaOf(ctx context.Context, u User) (Quota, error) {
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return Quota{}, err
	}
	for _, m := range ms {
		if m.kind == MountHome {
			return s.quotaOf(ctx, m)
		}
	}
	return Quota{Limit: -1}, nil
}

// RoomIn is how many bytes a new file in the folder dir may take before
// the quota refuses it (-1: no limit), or ErrForbidden when the person
// may not add files there. A door that receives a long body it did not
// announce (a download from a link) asks first and stops once it is
// passed, rather than receive it all and be refused at the end. The
// write itself still judges the quota under its hold.
func (s *Service) RoomIn(ctx context.Context, u User, dir string) (int64, error) {
	n, err := s.Stat(ctx, u, dir)
	if err != nil {
		return 0, err
	}
	if !n.IsDir {
		return 0, ErrNotDir
	}
	l, err := s.resolve(ctx, u, dir)
	if err != nil {
		return 0, err
	}
	if !l.m.perm.Has(PermCreate) {
		return 0, ErrForbidden
	}
	return s.read().room(ctx, l.m)
}

// room is how many bytes more the storage behind m may hold before its
// quota refuses a write (-1: no limit), as checkQuota judges it.
func (r rows) room(ctx context.Context, m *mount) (int64, error) {
	limit := m.limit
	if m.kind == MountShare {
		// A share counts against its owner's quota (or the library's).
		limit = r.limitOf(ctx, m.quotaKey)
	}
	if limit < 0 {
		return -1, nil
	}
	root, err := r.entry(ctx, m.key, "")
	if err != nil || root == nil {
		return limit, err
	}
	return max(limit-root.Size, 0), nil
}

func (s *Service) quotaOf(ctx context.Context, m *mount) (Quota, error) {
	root, err := s.ensure(ctx, m.key, s.rootBackend(ctx, m), "")
	if err != nil {
		return Quota{}, err
	}
	return Quota{Used: root.Size, Limit: m.limit}, nil
}

// rootBackend is the whole storage behind a mount (a share shows only part
// of one, but counts against all of it).
func (s *Service) rootBackend(ctx context.Context, m *mount) storage.Backend {
	if m.root == "" {
		return m.backend
	}
	b, _, _ := s.backendFor(ctx, m.key)
	return b
}

// checkQuota refuses growing a storage past its limit. Judged under the
// hold of the file written, not of the whole storage: writers of
// different files can together pass the limit by what they write at
// once (docs/sync-server.md section 9).
func (r rows) checkQuota(ctx context.Context, m *mount, grow int64) error {
	if grow <= 0 {
		return nil
	}
	limit := m.limit
	if m.kind == MountShare {
		// A share counts against its owner's quota (or the library's).
		limit = r.limitOf(ctx, m.quotaKey)
	}
	if limit < 0 {
		return nil
	}
	root, err := r.entry(ctx, m.key, "")
	if err != nil || root == nil {
		return err
	}
	if root.Size+grow > limit {
		return ErrQuota.With(QuotaShort{Needed: grow, Free: max(limit-root.Size, 0), Owner: m.ownerKey})
	}
	return nil
}

// QuotaShort is the detail of ErrQuota (docs/sync-api.md 14.2).
type QuotaShort struct {
	Needed int64  `json:"needed"`
	Free   int64  `json:"free"`
	Owner  string `json:"owner"`
}

// limitOf reads a quota by key ("user:5", or a library's storage key:
// "lib:3", "tf:2"); -1 for none.
func (r rows) limitOf(ctx context.Context, key string) int64 {
	kind, idText, _ := strings.Cut(key, ":")
	id, _ := strconv.ParseInt(idText, 10, 64)
	switch kind {
	case "user":
		// The owner's effective quota (internal/quota), as their home
		// mount holds it.
		if eff, err := quota.Of(ctx, r.q, id); err == nil {
			return eff.Limit
		}
	case "lib", "tf":
		if l, err := r.q.LibraryByKey(ctx, key); err == nil && l.QuotaBytes != nil {
			return *l.QuotaBytes
		}
	}
	return -1
}

// ------------------------------------------------------------- activity --

// audience is everyone a change at l concerns: the storage's people (its
// owner, the people a space's library is open to) and whoever it, or a
// folder above it, is shared with. Of a file in a library under content
// approval only the editors hear until its content is approved: its name
// and what is said of it are as unapproved as the file.
func (s *Service) audience(ctx context.Context, u User, l loc, e *store.FsEntry) []int64 {
	q := store.New(s.pool)
	set := map[int64]bool{u.ID: true}
	kind, idText, _ := strings.Cut(l.m.key, ":")
	id, _ := strconv.ParseInt(idText, 10, 64)
	switch kind {
	case "home":
		set[id] = true
	case "lib", "tf":
		if lib, err := q.LibraryByKey(ctx, l.m.key); err == nil {
			scope := lib.SpaceScopeID
			if lib.ScopeID != nil {
				scope = *lib.ScopeID
			}
			least := acl.Read
			if lib.ContentApproval && (e == nil || !e.IsDir) {
				least = acl.Edit
				if e != nil {
					if shown, err := q.DocShownToReaders(ctx, store.DocShownToReadersParams{FileID: e.ID, LibraryID: lib.ID}); err == nil && shown {
						least = acl.Read
					}
				}
			}
			if ids, err := q.LibraryAudience(ctx, store.LibraryAudienceParams{ScopeID: scope, MinLevel: int16(least)}); err == nil {
				for _, x := range ids {
					set[x] = true
				}
			}
		}
	}
	paths := append([]string{l.inner}, ancestors(l.inner)...)
	if ids, err := q.EntryIDsAt(ctx, store.EntryIDsAtParams{StorageKey: l.m.key, Paths: paths}); err == nil && len(ids) > 0 {
		if who, err := q.ShareAudience(ctx, ids); err == nil {
			var on []int64
			for _, x := range who {
				if x.RestsOn != 0 {
					on = append(on, x.RestsOn)
				}
			}
			now, _ := s.Standing(ctx, q, on)
			for _, x := range who {
				if x.RestsOn == 0 || now[x.RestsOn] != 0 {
					set[x.XUid] = true
				}
			}
		}
	}
	out := make([]int64, 0, len(set))
	for x := range set {
		out = append(out, x)
	}
	return out
}

// FileEvent is what a tab hears when files change.
type FileEvent struct {
	Action string `json:"action"`
	FileID int64  `json:"fileId"`
	Name   string `json:"name"`
	// The version written, so an editor can identify its own save.
	ETag string `json:"etag,omitempty"`
}

// activity records a change for the feed and tells the open tabs of
// everyone it concerns. Failures here are logged, never fail the change.
func (s *Service) activity(ctx context.Context, u User, l loc, action string, e *store.FsEntry, details map[string]any) {
	ctx = context.WithoutCancel(ctx)
	// The storage's observer first: it settles whether the change is
	// approved, which decides who hears of it.
	s.observe(ctx, u, l, action, e)
	who := s.audience(ctx, u, l, e)
	var fileID *int64
	name := storage.Name(l.inner)
	if e != nil {
		fileID = &e.ID
		name = e.Name
	}
	raw := []byte("{}")
	if len(details) > 0 {
		raw, _ = json.Marshal(details)
	}
	actor := u.ID
	if err := store.New(s.pool).AddActivity(ctx, store.AddActivityParams{ActorID: &actor, Action: action, FileID: fileID,
		Name: name, Path: l.shown(), Details: raw, UserIds: who}); err != nil {
		s.log.ErrorContext(ctx, "activity not recorded", "err", err)
	}
	ev := FileEvent{Action: action, Name: name}
	if e != nil {
		ev.FileID = e.ID
		if action == "changed" && !e.IsDir {
			ev.ETag = e.Etag
		}
	}
	if s.hub != nil {
		if err := s.hub.Publish(ctx, who, nil, events.Files, ev); err != nil {
			s.log.WarnContext(ctx, "file event not sent", "err", err)
		}
	}
}

// ShareChanged has the people a share was for see it as it is now: changed
// ("shared") or ended ("unshared"). After its end they are no longer among
// those activity tells.
func (s *Service) ShareChanged(ctx context.Context, action string, fileID int64, who []int64) {
	if len(who) == 0 {
		return
	}
	s.Invalidate(who...)
	if s.hub == nil {
		return
	}
	if err := s.hub.Publish(context.WithoutCancel(ctx), who, nil, events.Files, FileEvent{Action: action, FileID: fileID}); err != nil {
		s.log.WarnContext(ctx, "file event not sent", "err", err)
	}
}

// Activity is one entry of the feed.
type Activity struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Actor     string    `json:"actor"`
	ActorName string    `json:"actorName"`
	Action    string    `json:"action"`
	FileID    int64     `json:"fileId,omitempty"`
	Name      string    `json:"name"`
	// Path is where the reader finds the item now; for the reader's own
	// changes, where it was then; else the name alone.
	Path    string         `json:"path"`
	Details map[string]any `json:"details,omitempty"`
}

// Activities is one's feed, newest first (before: an id to page from;
// fileID 0: everything). An entry is recorded once for everyone it
// concerns, with the actor's path: what somebody else did is given with
// the reader's own path, as folders above a shared item are not theirs to
// know.
func (s *Service) Activities(ctx context.Context, u User, before, fileID int64, limit int32) ([]Activity, error) {
	var fid *int64
	if fileID != 0 {
		fid = &fileID
	}
	rows, err := store.New(s.pool).ListActivity(ctx, store.ListActivityParams{UserID: u.ID, BeforeID: before, FileID: fid, Lim: limit})
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, r := range rows {
		if (r.ActorID == nil || *r.ActorID != u.ID) && r.FileID != nil && !slices.Contains(ids, *r.FileID) {
			ids = append(ids, *r.FileID)
		}
	}
	nodes, err := s.ByIDs(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	at := make(map[int64]string, len(nodes))
	for _, n := range nodes {
		at[n.ID] = n.Path
		if _, _, ok := SpacePlace(n.Path); ok {
			m, p, inner, err := s.mountAt(ctx, u, n.Path)
			if err != nil {
				delete(at, n.ID)
				continue
			}
			at[n.ID] = loc{m: m, inner: inner, user: p}.shown()
		}
	}
	out := make([]Activity, len(rows))
	for i, r := range rows {
		a := Activity{ID: r.ID, At: r.At, Actor: r.Actor, ActorName: r.ActorName, Action: r.Action, Name: r.Name, Path: r.Path}
		if r.FileID != nil {
			a.FileID = *r.FileID
		}
		_ = json.Unmarshal(r.Details, &a.Details)
		// Within its folder a move is a new name.
		if from, ok := a.Details["from"].(string); ok && a.Action == "moved" && path.Dir(from) == path.Dir(a.Path) {
			a.Action = "renamed"
		}
		if r.ActorID == nil || *r.ActorID != u.ID {
			if a.Path = at[a.FileID]; a.Path == "" {
				a.Path = r.Name
			}
			// Where it was moved or copied from, in the actor's tree.
			delete(a.Details, "from")
		}
		out[i] = a
	}
	return out, nil
}

// Record notes something done to a file for the activity feed (and the
// open tabs), for changes made outside this package: sharing.
func (s *Service) Record(ctx context.Context, u User, p, action string, details map[string]any) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return
	}
	e, _ := s.entry(ctx, l.m.key, l.inner)
	s.activity(ctx, u, l, action, e, details)
}
