package files

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// A mount's name (docs/sync-api.md section 4, changelog (o); the sync
// simulator's C2). A mount sits in a person's tree at a name of a folder
// of their home, and that name is then taken in that folder: a home entry
// and a mount at one path are something no device can show.
//
// Invariants:
//
//   - A write never takes a name a mount holds. Every operation that puts
//     an entry at a name of a home storage (mkdir, a file's write, a move
//     or rename, a copy, a restore) asks mountNamed under its own hold of
//     that name, together with its other conditions, and reads what it
//     judges from the database, never from the cached mount table.
//   - A mount never arrives at a name a home entry holds. A mount is
//     placed only by placeMount, which judges the name and records the
//     mount's place under a hold of that same name. So of a write and a
//     mount arriving at one name at one moment exactly one wins: the
//     holds put one after the other, and the second sees the first.
//   - Names are compared as section 13 compares them: exactly, after the
//     door's own normalisation to NFC. A mount's name is kept in NFC. Among
//     mounts the table also keeps names apart regardless of case, as it
//     always has (share_mounts' unique index).

// maxNumbered bounds the search for a free numbered name: past it the
// folder is full of one name, which only a fault makes.
const maxNumbered = 1000

// numberedName is name with " (i)" before its extension: "Team (2)",
// "Notes (3).txt". i 1 is the name itself.
func numberedName(name string, i int) string {
	if i <= 1 {
		return name
	}
	ext := path.Ext(name)
	if ext == name {
		// ".profile" has no stem to number.
		ext = ""
	}
	return strings.TrimSuffix(name, ext) + " (" + strconv.Itoa(i) + ")" + ext
}

// mountName is the name a mount is placed under: the name it comes with,
// in NFC (so the doors' own normalisation meets it), with nothing that
// would make it a path.
func mountName(name string) string {
	name = norm.NFC.String(name)
	name = strings.NewReplacer("/", "-", `\`, "-").Replace(name)
	if !validName(name) {
		return "Mounted folder"
	}
	return name
}

// placeMount places a mount of u in the home folder dir ("" for the top)
// under name, or with numbered under the first free " (2)", " (3)"...
// name. A name is free when no other mount of u has it (taken, lower
// case) and no home entry has it. The place is recorded by save inside a
// hold of the name, after the entry is judged absent there, so no write
// can take the name between the two. Without numbered a taken name is
// ErrExists, carrying the home entry when one has it.
//
// now, when given, reads where this very mount is recorded at the moment:
// two tables of u built at once (a request and the jobs process) both
// find the mount unplaced, and the second, waiting on the first's hold
// of the name, then finds that name held. Without now it went on to the
// next numbered name and recorded the mount there, so the mount moved
// under the first's feet (a write to its first place answered 404). With
// it, a record made since known (what the table read) is the mount's
// place, taken as it is.
func (s *Service) placeMount(ctx context.Context, u User, dir, name string, numbered bool, taken map[string]bool,
	save func(ctx context.Context, q *store.Queries, point string) error, now ...placedNow) (string, error) {
	key := homeKey(u.ID)
	home := storage.NewSub(s.primary, homePrefix(u.ID))
	for i := 1; i <= maxNumbered; i++ {
		point := joinPath(dir, numberedName(name, i))
		if taken[strings.ToLower(point)] {
			if !numbered {
				return "", ErrExists
			}
			continue
		}
		free, already := false, ""
		err := s.hold(ctx, section.Set{Excl: []section.Place{place(key, point)}}, func(h *held) error {
			if len(now) > 0 {
				p, err := now[0].read(ctx, h.q)
				if err != nil {
					return err
				}
				if p = strings.Trim(p, "/"); p != "" && p != now[0].known {
					already = p
					return nil
				}
			}
			switch e, err := h.adopt(ctx, key, home, point); {
			case err == nil:
				if !numbered {
					return ErrExists.With(Refused{Entry: &e})
				}
				return nil
			case !errors.Is(err, ErrNotFound):
				return err
			}
			// Nor a mount recorded there since taken was read (two reads
			// of the table placing at once): holds of one name follow one
			// another, so the second sees the first's record.
			if held, err := h.q.MountNameHeld(ctx, store.MountNameHeldParams{UserID: u.ID, Path: point}); err != nil || held {
				if err == nil && !numbered {
					err = ErrExists
				}
				return err
			}
			free = true
			return save(ctx, h.q, point)
		})
		if err != nil {
			return "", err
		}
		if already != "" {
			taken[strings.ToLower(already)] = true
			return already, nil
		}
		if free {
			taken[strings.ToLower(point)] = true
			return point, nil
		}
	}
	return "", ErrExists
}

// placedNow is how placeMount reads a mount's recorded place in its hold,
// and the place the table had read (known, "" for none).
type placedNow struct {
	read  func(ctx context.Context, q *store.Queries) (string, error)
	known string
}

// mountNamed refuses putting an entry at inner of storage key when a mount
// sits there (the first invariant above): ErrExists carrying the mount's
// root entry. It runs inside the write's hold of that place. Mounts sit
// only in home storages, so any other storage answers at once; in a home
// one indexed statement answers for nearly every write, and only a name
// some mount is recorded at is looked up in the owner's mount table,
// built afresh (a recorded place can outlive its mount).
func (h *held) mountNamed(ctx context.Context, key, inner string) error {
	uid, ok := homeOwner(key)
	if !ok || inner == "" {
		return nil
	}
	held, err := h.q.MountNameHeld(ctx, store.MountNameHeldParams{UserID: uid, Path: inner})
	if err != nil || !held {
		return err
	}
	// Built through the pool, without placing anything: a hold may read
	// other tables through it, and must start no hold of its own.
	ms, err := h.s.buildMounts(ctx, User{ID: uid}, false)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.point != inner || m.pending || m.kind == MountHome {
			continue
		}
		root, err := h.rows.mountRoot(ctx, m)
		if err != nil {
			return err
		}
		return ErrExists.With(Refused{Entry: root})
	}
	return nil
}

// mountTaken is the refusal of a name that a mount the caller's own table
// shows has: ErrExists carrying the mount's root, read as it is now.
func (s *Service) mountTaken(ctx context.Context, m *mount) error {
	root, err := s.read().mountRoot(ctx, m)
	if err != nil {
		return err
	}
	return ErrExists.With(Refused{Entry: root})
}

// mountRoot is the entry at the top of mount m, as a refusal shows it: a
// share's shared entry by id, any other mount's storage top. That top
// has a row once anyone listed the storage or a sync client read the
// mounts (storageTop); before that the refusal carries no entry, and no
// client can hold the mount yet.
func (h rows) mountRoot(ctx context.Context, m *mount) (*store.FsEntry, error) {
	if m.kind == MountShare {
		switch e, err := h.q.GetEntryByID(ctx, m.itemID); {
		case db.NotFound(err):
			return nil, nil
		case err != nil:
			return nil, err
		default:
			return &e, nil
		}
	}
	return h.entry(ctx, m.key, "")
}
