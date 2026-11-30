package files

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files/intent"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Changing a file's time or execute bit and nothing else
// (docs/sync-api.md 9.3; docs/sync-server.md 5.2).
//
// Invariants:
//
//   - The conditions are judged under the hold of the file's place (S6).
//   - Values equal to the present ones change nothing: no number, the etag
//     kept (S9, S10).
//   - The row's time is always the time the backend holds for the file
//     (the scanner compares the two): the time is set on the backend
//     first, under an intent, and the row then records what the backend
//     reports. A backend that keeps its own times (S3) cannot be told one:
//     there a change of time is not made (docs/sync-server.md section 9).

// MetaOptions say what to change and under which conditions.
type MetaOptions struct {
	// MTime and Exec are the new values; nil leaves one as it is.
	MTime *time.Time
	Exec  *bool
	Cond  Cond
	// LockTokens are the WebDAV lock tokens the request holds.
	LockTokens []string
}

// SetExec sets a file's execute bit: a new etag and a number when it
// changes, nothing when it is already so.
func (s *Service) SetExec(ctx context.Context, u User, p string, exec bool, lockTokens []string) (Node, error) {
	d, err := s.SetMeta(ctx, u, p, MetaOptions{Exec: &exec, LockTokens: lockTokens})
	return d.Node, err
}

// SetMeta changes a file's time, execute bit or both.
func (s *Service) SetMeta(ctx context.Context, u User, p string, opt MetaOptions) (Done, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Done{}, err
	}
	if !l.m.perm.Has(PermUpdate) {
		return Done{}, noPerm("update")
	}
	var done Done
	err = s.holdChange(ctx, section.Set{Excl: []section.Place{place(l.m.key, l.inner)}}, func(h *held) error {
		e, err := h.adopt(ctx, l.m.key, l.m.backend, l.inner)
		if err != nil {
			if opt.Cond.ID != 0 && errors.Is(err, ErrNotFound) {
				return errElsewhere
			}
			return err
		}
		if err := opt.Cond.judgeFile(&e); err != nil {
			return err
		}
		if e.IsDir {
			return ErrIsDir.With(Refused{Entry: &e})
		}
		op := &metaOp{FileID: e.ID, ETag: newETag(), Exec: e.Exec}
		if opt.Exec != nil {
			op.Exec = *opt.Exec
		}
		sub, primary := l.m.backend.(*storage.Sub)
		if opt.MTime != nil && storage.SetsTimes(l.m.backend) && !e.Mtime.Equal(opt.MTime.Truncate(time.Microsecond)) {
			t := opt.MTime.Truncate(time.Microsecond)
			op.MTime = &t
		}
		if op.MTime == nil && op.Exec == e.Exec {
			done = Done{Node: node(l.m, e), Row: e, Unchanged: true}
			return nil
		}
		if err := s.locks.Check(ctx, l.m.key, l.inner, opt.LockTokens); err != nil {
			return lockedBy(err, &e)
		}
		if err := s.guard(ctx, u, l, e.ID, OpWrite); err != nil {
			return err
		}
		if primary && l.m.versioned {
			op.Full = sub.Full(l.inner)
			if err := h.begin(ctx, intent.Meta, place(l.m.key, l.inner), nil, op); err != nil {
				return err
			}
		} else {
			// Storage without intents: the time set and the row recorded
			// under the hold; a kill between the two is a change behind
			// Hearth's back, which the scanner records.
			op.at = place(l.m.key, l.inner)
			if op.MTime != nil {
				if err := l.m.backend.(storage.ModTimeSetter).SetModTime(ctx, l.inner, *op.MTime); err != nil {
					return mapStorageErr(err)
				}
			}
			if err := h.recordNow(ctx, op); err != nil {
				return err
			}
		}
		done = Done{Node: node(l.m, op.row), Row: op.row}
		return nil
	})
	if err != nil || done.Unchanged {
		return done, err
	}
	s.activity(ctx, u, l, "changed", &done.Row, nil)
	return done, nil
}

// metaOp is the intent of a change of time or execute bit (intent.Meta).
type metaOp struct {
	// Full is the place in the primary store; FileID the entry.
	Full   string `json:"full"`
	FileID int64  `json:"fileId"`
	// MTime is the time to set (nil: keep); Exec the execute bit the file
	// shall have; ETag its new etag.
	MTime *time.Time `json:"mtime,omitempty"`
	Exec  bool       `json:"exec"`
	ETag  string     `json:"etag"`

	at  section.Place
	row store.FsEntry
}

func (o *metaOp) load(it intent.Intent) error {
	o.at = it.A
	return json.Unmarshal(it.Body, o)
}

// steps: the time set on the backend. Setting it again is harmless, so
// the step is simply done again by whoever finishes the intent. Once it
// is set, the backend differs from the row: that is this operation's
// "shown".
func (o *metaOp) steps(ctx context.Context, h *held) (bool, error) {
	if o.MTime == nil {
		return true, nil
	}
	if err := h.s.store.(storage.ModTimeSetter).SetModTime(ctx, o.Full, *o.MTime); err != nil {
		return false, err
	}
	return true, nil
}

func (o *metaOp) undo(context.Context, *held) {}

func (o *metaOp) record(ctx context.Context, h *held, tx rows, t *numbers, intentID int64) error {
	e, err := tx.entry(ctx, o.at.Key, o.at.Path)
	if err != nil {
		return err
	}
	if e == nil || e.ID != o.FileID {
		// Gone from the cache behind this operation's back (only the
		// scanner, finding the file gone from the backend, does that):
		// nothing left to record.
		if intentID != 0 {
			_, err = intent.Delete(ctx, tx.db, intentID)
		}
		return err
	}
	mtime := e.Mtime
	if o.MTime != nil {
		b, _, err := h.s.backendFor(ctx, o.at.Key)
		if err != nil {
			return err
		}
		info, err := b.Stat(ctx, o.at.Path)
		if err != nil {
			return err
		}
		mtime = mtimeOf(info)
	}
	if err := tx.propagate(ctx, o.at.Key, o.at.Path, 0); err != nil {
		return err
	}
	if intentID != 0 {
		if _, err := intent.Delete(ctx, tx.db, intentID); err != nil {
			return err
		}
	}
	o.row, err = tx.q.SetFileMeta(ctx, store.SetFileMetaParams{ID: o.FileID, Mtime: mtime, Exec: o.Exec, Etag: o.ETag})
	if err != nil {
		return err
	}
	t.last[o.at.Key] = o.row.ChangeSeq
	return nil
}
