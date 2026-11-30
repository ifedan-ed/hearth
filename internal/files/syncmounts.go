package files

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// SyncMount is one mount of a person's tree as the sync feed needs it
// (docs/sync-api.md section 4): which storage, from which entry, where it
// sits, what the person may do there. internal/changes reads feeds and
// listings by it; the HTTP layer shows it as GET /sync/mounts.
type SyncMount struct {
	// ID names the mount for this person, stable while it exists: "home",
	// "library:<id>", "team:<id>" (a space's library kept on what was a
	// team folder's storage, under the id that folder had), "external:<id>",
	// "remote:<id>", "share:<share id>". Opaque to clients.
	ID   string
	Kind string // MountHome, MountShare, MountLibrary, MountExternal, MountRemote
	// Key is the storage's key ("home:5"): sequence numbers are per storage.
	Key string
	// RootPath is the mount's top inside the storage ("" for a whole
	// storage) and RootID its entry; RootIsDir is false for a shared file.
	RootPath  string
	RootID    int64
	RootIsDir bool
	// Point is where it sits in the person's tree, without a leading
	// slash ("" for home).
	Point string
	Perm  Perm
	// Owner and OwnerName are the API's `owner` (a key, compared only)
	// and `ownerName` (for showing): docs/sync-api.md section 4, R35.
	Owner, OwnerName string
	// Trash: a delete here goes to Hearth's trash; Versions: a replaced
	// content is kept. Both true exactly on the primary store.
	Trash, Versions bool
	// QuotaUsed and QuotaTotal are the bytes of whoever a write here counts
	// against (QuotaTotal -1: no limit; both -1 where not known, as on
	// external storage).
	QuotaUsed, QuotaTotal int64
}

// SyncMounts lists a person's mounts with their root entries, built afresh
// from the database: never the cached mount table, which another instance
// (or a change committed a moment ago) may have left stale (the sync
// feed's ruling R30; internal/changes settle.go checks it again inside
// each answer's snapshot).
//
// A mount is listed because the database says the person has it, never
// because its storage answered just now (R31): nothing here asks a
// storage, and a mount whose far side is down is listed as it was. What
// cannot be read (the database) fails the whole list, never one mount:
// absent means gone to a client. Only a share whose shared entry no longer
// exists is left out; it is gone.
//
// quota says whether QuotaUsed and QuotaTotal are read (a statement or two
// per mount that only the mounts answer shows); without it both are -1.
func (s *Service) SyncMounts(ctx context.Context, u User, quota bool) ([]SyncMount, error) {
	ms := []*mount{u.scope}
	if u.scope == nil {
		var err error
		if ms, err = s.buildMounts(ctx, u, true); err != nil {
			return nil, err
		}
	}
	out := make([]SyncMount, 0, len(ms))
	for _, m := range ms {
		if m.pending {
			// Not in the person's files: nothing a sync client holds.
			continue
		}
		sm, err := s.syncMount(ctx, m, quota)
		if m.kind == MountShare && errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, sm)
	}
	return out, nil
}

func (s *Service) syncMount(ctx context.Context, m *mount, quota bool) (SyncMount, error) {
	if err := s.failRows("mount root"); err != nil {
		return SyncMount{}, err
	}
	// A share's root is its shared entry, by id: its path may have
	// changed since the table was read, and another entry may have taken
	// that path meanwhile. Every other mount's root is its storage's top.
	var root store.FsEntry
	var err error
	if m.kind == MountShare {
		if root, err = store.New(s.pool).GetEntryByID(ctx, m.itemID); db.NotFound(err) {
			return SyncMount{}, ErrNotFound
		} else if err != nil {
			return SyncMount{}, err
		}
	} else if root, err = s.storageTop(ctx, m.key); err != nil {
		return SyncMount{}, err
	}
	sm := SyncMount{ID: mountID(m), Kind: m.kind, Key: m.key, RootPath: m.root, RootID: root.ID, RootIsDir: root.IsDir, Point: m.point,
		Perm: m.perm, Owner: m.ownerKey, OwnerName: m.ownerName, Trash: m.versioned, Versions: m.versioned, QuotaUsed: -1, QuotaTotal: -1}
	if m.versioned && quota {
		limit := m.limit
		if m.kind == MountShare {
			limit = s.read().limitOf(ctx, m.quotaKey)
		}
		if top, err := s.entry(ctx, m.key, ""); err == nil && top != nil {
			sm.QuotaUsed, sm.QuotaTotal = top.Size, limit
		}
	}
	return sm, nil
}

// MountDown is the detail of a 503 `unavailable` whose cause is one
// mount's storage (docs/sync-api.md 14.1).
type MountDown struct {
	Mount string `json:"mount"`
}

// storageTop is a storage's top entry, from its row. One that has none yet
// (a storage never listed) is recorded as a folder without asking the
// storage, which may be down: a storage's top is a folder by definition,
// and its time is informational; the first listing that reaches the
// storage puts it right.
func (s *Service) storageTop(ctx context.Context, key string) (store.FsEntry, error) {
	if e, err := s.entry(ctx, key, ""); err != nil || e != nil {
		if err != nil {
			return store.FsEntry{}, err
		}
		return *e, nil
	}
	var e store.FsEntry
	err := s.hold(ctx, section.Set{Shared: []section.Place{place(key, "")}}, func(h *held) error {
		if row, err := h.entry(ctx, key, ""); err != nil || row != nil {
			if row != nil {
				e = *row
			}
			return err
		}
		var err error
		e, err = h.found(ctx, key, "", nil, storage.Info{IsDir: true, ModTime: time.Now()})
		return err
	})
	return e, err
}

// mountID is the sync API's name for a mount (SyncMount.ID).
func mountID(m *mount) string {
	switch m.kind {
	case MountHome:
		return "home"
	case MountShare:
		return "share:" + strconv.FormatInt(m.shareID, 10)
	}
	kind, idText, _ := strings.Cut(m.key, ":")
	if m.kind == MountLibrary && kind == "tf" {
		// A team folder turned into a space's library (sharing step S5)
		// keeps the mount id it had, so a sync client sees the same mount
		// and never collides with the library numbered like the folder.
		return "team:" + idText
	}
	return m.kind + ":" + idText
}

// downIn turns a failure of a far side (an external or remote mount's
// storage: a network error, a refused sign-in) into 503 `unavailable`
// naming the mount (docs/sync-api.md section 4, R31), so a client holds
// back that mount's transfers and reads nothing into it. Hearth's own
// refusals (fault errors, the storage's not-found and the like, already
// mapped), a request that ended, and a failure of the primary store pass
// unchanged. So does any failure while the far side answers: the cause is
// then Hearth's (its database, say), not the mount's. Whether it answers
// is asked once, briefly, on this failing path only.
func (s *Service) downIn(ctx context.Context, m *mount, err error) error {
	var fe *fault.Error
	// A far side's own timeout (a request or a dial that hung, the
	// commonest way to be down) wraps context.DeadlineExceeded too: only the
	// request's own end (ctx.Err) passes unchanged; for the rest the probe
	// decides.
	if err == nil || errors.As(err, &fe) || errors.Is(err, errElsewhere) || m.versioned || ctx.Err() != nil {
		return err
	}
	if s.farSideAnswers(ctx, m) {
		return err
	}
	return ErrUnavailable.With(MountDown{Mount: mountID(m)})
}

// farProbe bounds the look at whether a far side answers.
const farProbe = 5 * time.Second

// farSideAnswers reports whether mount m's storage can be opened and its
// top read.
func (s *Service) farSideAnswers(ctx context.Context, m *mount) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), farProbe)
	defer cancel()
	b, _, err := s.backendFor(ctx, m.key)
	if err != nil {
		return false
	}
	_, err = b.Stat(ctx, m.root)
	return err == nil || errors.Is(err, storage.ErrNotFound)
}
