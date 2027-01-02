package files

import (
	"bytes"
	"context"
	"errors"
	"path"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Copying (docs/sync-api.md 9.6; docs/sync-server.md 5.6).
//
// Invariants:
//
//   - A file's copy is a write whose body is the source: the source's
//     bytes are opened together with its row (read.go), then go through
//     the one write path (write.go). So the copy is created under a hold
//     of its name, whole, with the hash of the bytes actually copied; and
//     a copy asked for "these bytes" (IfHash) is made only if the bytes
//     copied are those.
//   - A folder's copy is made on the backend under a hold of the target
//     (and the source held shared, so it is not moved or deleted
//     meanwhile); its rows are then adopted as found, hashes unknown,
//     which the hash job fills.

// CopyOptions refine a copy.
type CopyOptions struct {
	// Overwrite replaces what has the target's name (WebDAV's Overwrite:
	// T): it is deleted first, a step of its own.
	Overwrite bool
	// IfHash, for a file: copy only if the source's bytes hash to this
	// (the sync API's condition, 9.6).
	IfHash []byte
	// EntryID, when not 0: the source must be this entry.
	EntryID int64
	// IfETag, for a file: copy only if the source is still this version.
	IfETag string
	// MTime and Exec set the copy's; nil keeps the source's.
	MTime *time.Time
	Exec  *bool
	// SamePrimary refuses a copy to or from storage outside the primary
	// store (ErrCrossStorage).
	SamePrimary bool
	// ToParent, when not 0: the folder copied into must be this entry.
	ToParent   int64
	LockTokens []string
	// quiet: the caller tells of the change itself.
	quiet bool
}

// Copy copies a file, or a folder with everything in it. The bool answers
// whether the target's name was free.
func (s *Service) Copy(ctx context.Context, u User, from, to string, overwrite bool, lockTokens []string) (Node, bool, error) {
	d, err := s.CopyEntry(ctx, u, from, to, CopyOptions{Overwrite: overwrite, LockTokens: lockTokens})
	return d.Node, d.Created, err
}

// CopyEntry is Copy with conditions, answering the copy's row as recorded.
func (s *Service) CopyEntry(ctx context.Context, u User, from, to string, opt CopyOptions) (Done, error) {
	src, err := s.resolve(ctx, u, from)
	if err != nil {
		return Done{}, err
	}
	dst, err := s.resolve(ctx, u, to)
	if err != nil {
		return Done{}, err
	}
	if !ValidName(storage.Name(dst.user)) || dst.user == "/" {
		return Done{}, ErrInvalid
	}
	if src.user == dst.user {
		return Done{}, ErrForbidden
	}
	if under(dst.user, src.user) {
		return Done{}, ErrIntoItself
	}
	if opt.Overwrite && under(src.user, dst.user) {
		// Without Overwrite the taken name is refused as ever (exists).
		return Done{}, ErrOntoParent
	}
	if dst.isMountRoot() {
		if opt.Overwrite {
			// WebDAV's Overwrite: T would replace the mount itself.
			return Done{}, ErrForbidden
		}
		// The name is the mount's (placement.go).
		return Done{}, s.mountTaken(ctx, dst.m)
	}
	if !src.m.perm.Has(PermRead) {
		return Done{}, noPerm("read")
	}
	if err := samePlace(src, dst, opt.Overwrite); err != nil {
		return Done{}, err
	}
	if opt.SamePrimary && !(src.m.versioned && dst.m.versioned) {
		return Done{}, ErrCrossStorage
	}
	if err := s.checkE2EEMove(ctx, src, dst, true); err != nil {
		return Done{}, err
	}
	se, err := s.ensure(ctx, src.m.key, src.m.backend, src.inner)
	if err != nil {
		return Done{}, err
	}
	if opt.EntryID != 0 && se.ID != opt.EntryID {
		return Done{}, errElsewhere
	}
	// WebDAV's overwriting copy: what is there goes to the trash first,
	// as a delete of its own. Only once the copy can be made, though: a
	// copy refused for its rights or the quota, or whose source cannot be
	// read, leaves what was there (on storage without a trash it would
	// be lost for nothing).
	// There a file takes a file's place in the write itself, so that a copy
	// that fails on its way leaves the old one.
	replaced, over := false, false
	replace := func() error {
		if !opt.Overwrite || over {
			return nil
		}
		switch _, err := s.DeleteEntry(ctx, u, dst.user, DeleteOptions{LockTokens: opt.LockTokens}); {
		case err == nil:
			replaced = true
		case !errors.Is(err, ErrNotFound):
			return err
		}
		return nil
	}
	if opt.Overwrite {
		if !dst.m.perm.Has(PermCreate) {
			return Done{}, noPerm("create")
		}
		occupant, err := s.entry(ctx, dst.m.key, dst.inner)
		if err != nil {
			return Done{}, err
		}
		if occupant == nil && !dst.m.versioned {
			// Perhaps not seen yet: there it would be lost for good.
			have, err := s.ensure(ctx, dst.m.key, dst.m.backend, dst.inner)
			if err == nil {
				occupant = &have
			} else if !errors.Is(err, ErrNotFound) {
				return Done{}, err
			}
		}
		if err := s.read().checkQuota(ctx, dst.m, se.Size-sizeOf(occupant)); err != nil {
			return Done{}, err
		}
		if !dst.m.versioned && occupant != nil {
			if !se.IsDir && !occupant.IsDir {
				over = true
			} else {
				return s.copyInstead(ctx, u, src, dst, opt)
			}
		}
	}
	var done Done
	if se.IsDir {
		if opt.IfHash != nil {
			return Done{}, ErrIsDir.With(Refused{Entry: &se})
		}
		// The folder must still be there to copy.
		if _, err := src.m.backend.Stat(ctx, src.inner); err != nil {
			return Done{}, mapStorageErr(err)
		}
		if err := replace(); err != nil {
			return Done{}, err
		}
		done, err = s.copyFolder(ctx, u, src, dst, se, opt.LockTokens)
	} else {
		done, err = s.copyFile(ctx, u, src, dst, opt, over, replace)
		replaced = replaced || err == nil && over && !done.Created
	}
	if err != nil {
		return Done{}, err
	}
	done.Created = !replaced
	s.afterTransfer(ctx, src, dst)
	if !opt.quiet {
		s.activity(ctx, u, dst, "copied", &done.Row, map[string]any{"from": src.user})
	}
	return done, nil
}

// copyInstead is an overwriting copy where a folder is on either side and
// there is no trash: the copy is made under a name beside the target and
// then moved over it, so one that fails leaves what was there.
func (s *Service) copyInstead(ctx context.Context, u User, src, dst loc, opt CopyOptions) (Done, error) {
	if !dst.m.perm.Has(PermDelete) {
		return Done{}, noPerm("delete")
	}
	// Asked again by the move; here so that no copy is made for nothing.
	if out, err := leavesOut(ctx, dst); err != nil {
		return Done{}, err
	} else if out {
		return Done{}, ErrLeavesOut
	}
	inner := besideName(dst.inner)
	tmp := path.Join(path.Dir(dst.user), storage.Name(inner))
	free := opt
	free.Overwrite, free.quiet = false, true
	if _, err := s.CopyEntry(ctx, u, src.user, tmp, free); err != nil {
		return Done{}, err
	}
	done, err := s.MoveEntry(ctx, u, tmp, dst.user, MoveOptions{Overwrite: true, ToParent: opt.ToParent, LockTokens: opt.LockTokens, quiet: true})
	if err != nil {
		if _, derr := s.DeleteEntry(context.WithoutCancel(ctx), u, tmp, DeleteOptions{LockTokens: opt.LockTokens}); derr != nil {
			s.log.ErrorContext(ctx, "files: a copy that could not take its place was not removed", "storage", dst.m.key, "path", inner, "err", derr)
		}
		return Done{}, err
	}
	s.activity(ctx, u, dst, "copied", &done.Row, map[string]any{"from": src.user})
	return done, nil
}

// copyFile writes the source's bytes, as they are when it is opened, to a
// new file at dst. replace takes away what an overwriting copy replaces,
// once the source is open and judged; over, the write itself does.
func (s *Service) copyFile(ctx context.Context, u User, src, dst loc, opt CopyOptions, over bool, replace func() error) (Done, error) {
	r, se, err := s.openHeld(ctx, src, opt.EntryID, opt.IfETag, 0, -1)
	if err != nil {
		return Done{}, err
	}
	defer r.Close()
	if opt.IfHash != nil {
		switch {
		case se.ContentHash == nil:
			return Done{}, ErrHashUnknown.With(Refused{Entry: &se})
		case !bytes.Equal(se.ContentHash, opt.IfHash):
			return Done{}, failed(FailedIfHash, &se)
		}
	}
	w := WriteOptions{MTime: se.Mtime, IfNoneMatch: "*", Exec: &se.Exec, LockTokens: opt.LockTokens, parentID: opt.ToParent,
		// The bytes copied must be the bytes the source's row names: a
		// copy never records a hash it did not see.
		// The source's storage is judged by the ifHash above alone; the
		// device's epochs are judged by the hold (epochs.go, changelog (m)).
		Hash: se.ContentHash}
	if opt.MTime != nil {
		w.MTime = *opt.MTime
	}
	if opt.Exec != nil {
		w.Exec = opt.Exec
	}
	if over {
		w.IfNoneMatch = ""
	}
	head, body := headOf(r)
	if opt.Overwrite {
		// Judged again by the write; here so that a copy that will be
		// refused leaves what is at dst.
		if inside, err := s.checkE2EEName(ctx, dst); err != nil {
			return Done{}, err
		} else if inside {
			if err := checkSealed(head); err != nil {
				return Done{}, err
			}
		}
	}
	if err := replace(); err != nil {
		return Done{}, err
	}
	d, err := s.writeAs(ctx, u, dst, body, se.Size, w, false)
	if errors.Is(err, ErrPrecondition) {
		// Create only: for a copy a taken name is "exists" (9.6).
		if ref, ok := RefusedOf(err); ok && ref.Failed == FailedIfNoneMatch {
			return Done{}, ErrExists.With(Refused{Entry: ref.Entry})
		}
	}
	return d, err
}

// copyFolder copies a folder's tree on the backend and adopts the copy.
func (s *Service) copyFolder(ctx context.Context, u User, src, dst loc, se store.FsEntry, tokens []string) (Done, error) {
	if !dst.m.perm.Has(PermCreate) {
		return Done{}, ErrForbidden
	}
	known, err := store.New(s.pool).ScansUnder(ctx, store.ScansUnderParams{StorageKey: src.m.key, Path: src.inner})
	if err != nil {
		return Done{}, err
	}
	var e store.FsEntry
	set := section.Set{Excl: []section.Place{place(dst.m.key, dst.inner)}, Shared: []section.Place{place(src.m.key, src.inner)}}
	err = s.holdChange(ctx, set, func(h *held) error {
		if err := s.locks.Check(ctx, dst.m.key, dst.inner, tokens); err != nil {
			return err
		}
		switch have, err := h.adopt(ctx, dst.m.key, dst.m.backend, dst.inner); {
		case err == nil:
			return ErrExists.With(Refused{Entry: &have})
		case !errors.Is(err, ErrNotFound):
			return err
		}
		// Nor a mount's name (placement.go).
		if err := h.mountNamed(ctx, dst.m.key, dst.inner); err != nil {
			return err
		}
		pe, err := h.adopt(ctx, dst.m.key, dst.m.backend, storage.Parent(dst.inner))
		if err != nil {
			return err
		}
		if !pe.IsDir {
			return ErrNotDir.With(Refused{Entry: &pe})
		}
		if err := h.checkQuota(ctx, dst.m, se.Size); err != nil {
			return err
		}
		subA, okA := src.m.backend.(*storage.Sub)
		subB, okB := dst.m.backend.(*storage.Sub)
		switch {
		case src.m.key == dst.m.key:
			err = src.m.backend.Copy(ctx, src.inner, dst.inner)
		case okA && okB && subA.Base() == subB.Base():
			// Into another storage of the store: its folder exists only
			// once something was written to it, so it is made first.
			if err = subB.MakeDir(ctx, ""); err == nil {
				err = subA.Base().Copy(ctx, subA.Full(src.inner), subB.Full(dst.inner))
			}
		default:
			err = copyTree(ctx, src.m.backend, src.inner, dst.m.backend, dst.inner)
		}
		if err != nil {
			s.dropPart(ctx, dst, err)
			return mapStorageErr(err)
		}
		if e, err = h.adopt(ctx, dst.m.key, dst.m.backend, dst.inner); err != nil {
			return err
		}
		return h.s.retryDeadlock(ctx, "the folders above a copied folder", func() error { return h.propagate(ctx, dst.m.key, dst.inner, 0) })
	})
	if err != nil {
		return Done{}, err
	}
	// What is inside is counted and adopted now that the hold is over
	// (each listing takes its own); the sizes add up to the folders above.
	if err := s.recount(ctx, dst.m.key, dst.m.backend, dst.inner); err != nil {
		return Done{}, err
	}
	if cur, err := s.entry(ctx, dst.m.key, dst.inner); err == nil && cur != nil {
		e = *cur
	}
	s.carryScans(ctx, dst, known)
	return Done{Node: node(dst.m, e), Row: e}, nil
}

// dropPart removes what a copy to dst that failed with cause left there,
// under the copy's own hold: half a folder would be taken for a whole
// one. The name was free before, unless cause says it was taken.
func (s *Service) dropPart(ctx context.Context, dst loc, cause error) {
	if errors.Is(cause, storage.ErrExists) {
		return
	}
	if err := dst.m.backend.Remove(context.WithoutCancel(ctx), dst.inner); err != nil && !errors.Is(err, storage.ErrNotFound) {
		s.log.ErrorContext(ctx, "files: part of a failed copy was not removed", "storage", dst.m.key, "path", dst.inner, "err", err)
	}
}

// copyTree copies between two storages by streaming, folders recursively.
func copyTree(ctx context.Context, from storage.Backend, fp string, to storage.Backend, tp string) error {
	info, err := from.Stat(ctx, fp)
	if err != nil {
		return err
	}
	if !info.IsDir {
		r, err := from.Read(ctx, fp, 0, -1)
		if err != nil {
			return err
		}
		defer r.Close()
		_, err = to.Write(ctx, tp, r, info.Size)
		return err
	}
	if err := to.MakeDir(ctx, tp); err != nil {
		return err
	}
	list, err := from.List(ctx, fp)
	if err != nil {
		return err
	}
	for _, c := range list {
		if err := copyTree(ctx, from, c.Path, to, joinPath(tp, c.Name)); err != nil {
			return err
		}
	}
	return nil
}

func joinPath(a, b string) string {
	if a == "" {
		return b
	}
	return a + "/" + b
}
