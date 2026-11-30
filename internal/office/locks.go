package office

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/files"
	"hearth/internal/kv"
)

// WOPI's lock is one string per file that the engine holds on behalf of
// everyone editing it. Hearth keeps it in Valkey (so every instance sees
// it) under the file's id, with a thirty-minute life that REFRESH_LOCK
// renews, and holds an ordinary exclusive file lock (internal/files, owner
// "Office") beside it: WebDAV and the sync clients then get 423 Locked on
// a document open in the editor instead of overwriting it, and Hearth's
// own writes for the editor present that lock's token.

// lockTTL is the WOPI lock's life without a refresh (the specification's
// thirty minutes).
const lockTTL = 30 * time.Minute

// lockOwner is the owner the file lock shows (WebDAV lock discovery).
const lockOwner = "Office"

// wopiLock is a held lock.
type wopiLock struct {
	// ID is the engine's lock string.
	ID string `json:"id"`
	// Dav is the token of the file lock held beside it.
	Dav string `json:"dav"`
}

func lockKeyOf(fileID int64) string { return kv.Prefix + "office:lock:" + itoa(fileID) }
func lockMuOf(fileID int64) string  { return kv.Prefix + "office:lockmu:" + itoa(fileID) }

// readLock is a file's live lock, or nil.
func (s *Service) readLock(ctx context.Context, fileID int64) (*wopiLock, error) {
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(lockKeyOf(fileID)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l wopiLock
	if json.Unmarshal(raw, &l) != nil {
		return nil, nil
	}
	return &l, nil
}

func (s *Service) writeLock(ctx context.Context, fileID int64, l wopiLock) error {
	raw, _ := json.Marshal(l)
	return s.kv.Do(ctx, s.kv.B().Set().Key(lockKeyOf(fileID)).Value(string(raw)).Ex(lockTTL).Build()).Error()
}

// withLockMutex runs fn while holding a short mutex on one file's lock, so
// two requests (two instances) never interleave a read and a write of it.
func (s *Service) withLockMutex(ctx context.Context, fileID int64, fn func() error) error {
	mu := lockMuOf(fileID)
	for i := 0; ; i++ {
		err := s.kv.Do(ctx, s.kv.B().Set().Key(mu).Value("1").Nx().Px(5*time.Second).Build()).Error()
		if err == nil {
			break
		}
		if !valkey.IsValkeyNil(err) {
			return err
		}
		if i > 200 {
			return errors.New("office lock busy")
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer s.kv.Do(context.WithoutCancel(ctx), s.kv.B().Del().Key(mu).Build())
	return fn()
}

// lockResult is the answer to a lock operation: ok, or a conflict with
// the lock that is held ("" when something other than Office holds the
// file, with the reason).
type lockResult struct {
	ok      bool
	current string
	reason  string
}

// lock takes the file's lock for want, or (old set) swaps old for want,
// as LOCK and UnlockAndRelock do. Locking again with the lock already held
// refreshes it.
func (s *Service) lock(ctx context.Context, a *Access, want, old string) (lockResult, error) {
	var res lockResult
	err := s.withLockMutex(ctx, a.Node.ID, func() error {
		held, err := s.readLock(ctx, a.Node.ID)
		if err != nil {
			return err
		}
		switch {
		case old != "" && (held == nil || held.ID != old):
			res = lockResult{current: idOf(held), reason: "The lock is not the one named"}
			return nil
		case old == "" && held != nil && held.ID != want:
			res = lockResult{current: held.ID, reason: "Locked by another editing session"}
			return nil
		case held != nil:
			// The same session again, or a swap: keep the file lock.
			if _, err := s.files.RefreshLock(ctx, a.User, a.Node.Path, held.Dav, lockTTL); err != nil && !errors.Is(err, files.ErrPrecondition) {
				return err
			}
			held.ID = want
			res.ok = true
			return s.writeLock(ctx, a.Node.ID, *held)
		}
		fl, err := s.files.LockPath(ctx, a.User, a.Node.Path, false, false, lockOwner, lockTTL)
		if errors.Is(err, files.ErrLocked) {
			res = lockResult{reason: "The file is locked by another program"}
			return nil
		}
		if err != nil {
			return err
		}
		res.ok = true
		return s.writeLock(ctx, a.Node.ID, wopiLock{ID: want, Dav: fl.Token})
	})
	return res, err
}

// refreshLock renews the lock if want is the one held.
func (s *Service) refreshLock(ctx context.Context, a *Access, want string) (lockResult, error) {
	var res lockResult
	err := s.withLockMutex(ctx, a.Node.ID, func() error {
		held, err := s.readLock(ctx, a.Node.ID)
		if err != nil {
			return err
		}
		if held == nil || held.ID != want {
			res = lockResult{current: idOf(held), reason: "The lock is not held"}
			return nil
		}
		if _, err := s.files.RefreshLock(ctx, a.User, a.Node.Path, held.Dav, lockTTL); err != nil && !errors.Is(err, files.ErrPrecondition) {
			return err
		}
		res.ok = true
		return s.writeLock(ctx, a.Node.ID, *held)
	})
	return res, err
}

// unlock releases the lock if want is the one held.
func (s *Service) unlock(ctx context.Context, a *Access, want string) (lockResult, error) {
	var res lockResult
	err := s.withLockMutex(ctx, a.Node.ID, func() error {
		held, err := s.readLock(ctx, a.Node.ID)
		if err != nil {
			return err
		}
		if held == nil || held.ID != want {
			res = lockResult{current: idOf(held), reason: "The lock is not held"}
			return nil
		}
		if err := s.files.UnlockPath(ctx, a.User, a.Node.Path, held.Dav); err != nil && !errors.Is(err, files.ErrPrecondition) {
			return err
		}
		res.ok = true
		return s.kv.Do(ctx, s.kv.B().Del().Key(lockKeyOf(a.Node.ID)).Build()).Error()
	})
	return res, err
}

func idOf(l *wopiLock) string {
	if l == nil {
		return ""
	}
	return l.ID
}
