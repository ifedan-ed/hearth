package files

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/kv"
	"hearth/internal/storage"
)

// Locks are WebDAV locks (and, later, the editors' locks), kept in Valkey
// so every instance honours them. A lock covers one path, or with depth
// infinity a folder and everything in it; changes that do not present a
// covering lock's token are refused (423 Locked). A path holds either one
// exclusive lock or any number of shared ones.
type Locks struct{ kv valkey.Client }

// NewLocks makes the lock manager.
func NewLocks(c valkey.Client) *Locks { return &Locks{kv: c} }

// Lock is one held lock.
type Lock struct {
	Token   string    `json:"token"`
	Key     string    `json:"key"`
	Path    string    `json:"path"`
	Deep    bool      `json:"deep"`
	Shared  bool      `json:"shared"`
	Owner   string    `json:"owner"` // the client's owner element, returned as given
	UserID  int64     `json:"uid"`
	Expires time.Time `json:"expires"`
}

// MaxLockTime bounds how long a lock lasts without a refresh.
const MaxLockTime = time.Hour

func lockKey(key, p string) string    { return kv.Prefix + "lock:" + key + ":" + p }
func lockMutex(key, p string) string  { return kv.Prefix + "lockmu:" + key + ":" + p }
func lockByToken(token string) string { return kv.Prefix + "locktok:" + token }

// lockSet lists the locked paths of one storage (paths whose locks all
// expired are taken out when they are next met, in below).
func lockSet(key string) string { return kv.Prefix + "locks:" + key }

// at reads the live locks held on exactly one path.
func (l *Locks) at(ctx context.Context, key, p string) ([]Lock, error) {
	raw, err := l.kv.Do(ctx, l.kv.B().Get().Key(lockKey(key, p)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all, live []Lock
	if json.Unmarshal(raw, &all) != nil {
		return nil, nil
	}
	now := time.Now()
	for _, lk := range all {
		if now.Before(lk.Expires) {
			live = append(live, lk)
		}
	}
	return live, nil
}

// covering lists the locks that cover p: its own, and deep ones above it.
func (l *Locks) covering(ctx context.Context, key, p string) ([]Lock, error) {
	if l == nil {
		return nil, nil
	}
	var out []Lock
	for i, c := range append([]string{p}, ancestors(p)...) {
		locks, err := l.at(ctx, key, c)
		if err != nil {
			return nil, err
		}
		for _, lk := range locks {
			if i == 0 || lk.Deep {
				out = append(out, lk)
			}
		}
	}
	return out, nil
}

// Find returns a lock covering p (an exclusive one first), or nil.
func (l *Locks) Find(ctx context.Context, key, p string) (*Lock, error) {
	locks, err := l.covering(ctx, key, p)
	if err != nil || len(locks) == 0 {
		return nil, err
	}
	for i := range locks {
		if !locks[i].Shared {
			return &locks[i], nil
		}
	}
	return &locks[0], nil
}

// FindToken returns the covering lock with this token, or nil.
func (l *Locks) FindToken(ctx context.Context, key, p, token string) (*Lock, error) {
	locks, err := l.covering(ctx, key, p)
	if err != nil {
		return nil, err
	}
	for i := range locks {
		if locks[i].Token == token {
			return &locks[i], nil
		}
	}
	return nil, nil
}

// Check refuses a change at p unless no lock covers it or tokens holds the
// token of one that does.
func (l *Locks) Check(ctx context.Context, key, p string, tokens []string) error {
	locks, err := l.covering(ctx, key, p)
	if err != nil || len(locks) == 0 {
		return err
	}
	for _, lk := range locks {
		for _, t := range tokens {
			if t == lk.Token {
				return nil
			}
		}
	}
	return ErrLocked
}

// CheckTree is Check for a folder that goes as a whole (deleted, moved,
// replaced): it is refused too while something below it is locked and
// tokens does not hold that lock's token (RFC 4918 7.4).
func (l *Locks) CheckTree(ctx context.Context, key, p string, tokens []string) error {
	if err := l.Check(ctx, key, p, tokens); err != nil {
		return err
	}
	paths, err := l.below(ctx, key, p)
	if err != nil {
		return err
	}
	for _, c := range paths {
		if err := l.Check(ctx, key, c, tokens); err != nil {
			return err
		}
	}
	return nil
}

// below lists the paths under p that hold a live lock.
func (l *Locks) below(ctx context.Context, key, p string) ([]string, error) {
	if l == nil {
		return nil, nil
	}
	held, err := l.kv.Do(ctx, l.kv.B().Smembers().Key(lockSet(key)).Build()).AsStrSlice()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, h := range held {
		if h == p || !storage.Within(h, p) {
			continue
		}
		locks, err := l.at(ctx, key, h)
		if err != nil {
			return nil, err
		}
		if len(locks) > 0 {
			out = append(out, h)
			continue
		}
		// All ended by themselves: off the list, unless one was made since.
		_ = l.guard(ctx, key, h, func() error {
			if now, err := l.at(ctx, key, h); err != nil || len(now) > 0 {
				return err
			}
			return l.store(ctx, key, h, nil, "")
		})
	}
	return out, nil
}

// Gone drops the locks on p and on everything below it: what they were on
// was deleted or moved away, and its locks do not stay for whatever has
// the name next (RFC 4918 9.6, 9.9).
func (l *Locks) Gone(ctx context.Context, key, p string) error {
	if l == nil {
		return nil
	}
	paths, err := l.below(ctx, key, p)
	if err != nil {
		return err
	}
	for _, c := range append(paths, p) {
		locks, err := l.at(ctx, key, c)
		if err != nil {
			return err
		}
		for _, lk := range locks {
			if err := l.Release(ctx, lk.Token); err != nil && !errors.Is(err, ErrPrecondition) {
				return err
			}
		}
	}
	return nil
}

// guard runs fn while holding a short mutex on one path, so two instances
// changing the locks of a path do not overwrite each other.
func (l *Locks) guard(ctx context.Context, key, p string, fn func() error) error {
	mu := lockMutex(key, p)
	for i := 0; ; i++ {
		err := l.kv.Do(ctx, l.kv.B().Set().Key(mu).Value("1").Nx().Px(2*time.Second).Build()).Error()
		if err == nil {
			break
		}
		if !valkey.IsValkeyNil(err) {
			return err
		}
		if i > 100 {
			return ErrLocked
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer l.kv.Do(context.WithoutCancel(ctx), l.kv.B().Del().Key(mu).Build())
	return fn()
}

// conflicts: two locks may coexist only if both are shared.
func conflicts(a, b bool) bool { return !(a && b) }

// Acquire locks p for timeout (capped at MaxLockTime): ErrLocked when a
// lock that does not allow it covers p, or (deep) sits below it.
func (l *Locks) Acquire(ctx context.Context, uid int64, key, p string, deep, shared bool, owner string, timeout time.Duration) (*Lock, error) {
	if timeout <= 0 || timeout > MaxLockTime {
		timeout = MaxLockTime
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	lk := Lock{Token: "opaquelocktoken:" + hex.EncodeToString(b), Key: key, Path: p, Deep: deep, Shared: shared, Owner: owner,
		UserID: uid, Expires: time.Now().Add(timeout)}
	err := l.guard(ctx, key, p, func() error {
		existing, err := l.covering(ctx, key, p)
		if err != nil {
			return err
		}
		for _, e := range existing {
			if conflicts(e.Shared, shared) {
				return ErrLocked
			}
		}
		if deep {
			held, err := l.below(ctx, key, p)
			if err != nil {
				return err
			}
			for _, h := range held {
				below, err := l.at(ctx, key, h)
				if err != nil {
					return err
				}
				for _, e := range below {
					if conflicts(e.Shared, shared) {
						return ErrLocked
					}
				}
			}
		}
		here, err := l.at(ctx, key, p)
		if err != nil {
			return err
		}
		return l.store(ctx, key, p, append(here, lk), lk.Token)
	})
	if err != nil {
		return nil, err
	}
	return &lk, nil
}

// store writes the locks of one path (removing the key when none are
// left) and the index from added's token back to the path.
func (l *Locks) store(ctx context.Context, key, p string, locks []Lock, added string) error {
	if len(locks) == 0 {
		return l.kv.DoMulti(ctx, l.kv.B().Del().Key(lockKey(key, p)).Build(),
			l.kv.B().Srem().Key(lockSet(key)).Member(p).Build())[0].Error()
	}
	var until time.Time
	for _, lk := range locks {
		if lk.Expires.After(until) {
			until = lk.Expires
		}
	}
	raw, _ := json.Marshal(locks)
	ttl := time.Until(until)
	cmds := valkey.Commands{l.kv.B().Set().Key(lockKey(key, p)).Value(string(raw)).Px(ttl).Build(),
		l.kv.B().Sadd().Key(lockSet(key)).Member(p).Build()}
	for _, lk := range locks {
		if added == "" || lk.Token == added {
			cmds = append(cmds, l.kv.B().Set().Key(lockByToken(lk.Token)).Value(key+"\x00"+p).Px(time.Until(lk.Expires)).Build())
		}
	}
	for _, r := range l.kv.DoMulti(ctx, cmds...) {
		if err := r.Error(); err != nil {
			return err
		}
	}
	return nil
}

// where finds the storage and path a token's lock is on.
func (l *Locks) where(ctx context.Context, token string) (string, string, bool, error) {
	ref, err := l.kv.Do(ctx, l.kv.B().Get().Key(lockByToken(token)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	key, p, _ := strings.Cut(ref, "\x00")
	return key, p, true, nil
}

// Refresh extends a lock by its token.
func (l *Locks) Refresh(ctx context.Context, token string, timeout time.Duration) (*Lock, error) {
	key, p, ok, err := l.where(ctx, token)
	if err != nil || !ok {
		if err == nil {
			err = ErrPrecondition
		}
		return nil, err
	}
	if timeout <= 0 || timeout > MaxLockTime {
		timeout = MaxLockTime
	}
	var out *Lock
	err = l.guard(ctx, key, p, func() error {
		locks, err := l.at(ctx, key, p)
		if err != nil {
			return err
		}
		for i := range locks {
			if locks[i].Token == token {
				locks[i].Expires = time.Now().Add(timeout)
				lk := locks[i]
				out = &lk
				return l.store(ctx, key, p, locks, "")
			}
		}
		return ErrPrecondition
	})
	return out, err
}

// Release removes a lock by its token.
func (l *Locks) Release(ctx context.Context, token string) error {
	key, p, ok, err := l.where(ctx, token)
	if err != nil {
		return err
	}
	if !ok {
		return ErrPrecondition
	}
	return l.guard(ctx, key, p, func() error {
		locks, err := l.at(ctx, key, p)
		if err != nil {
			return err
		}
		kept := locks[:0]
		found := false
		for _, lk := range locks {
			if lk.Token == token {
				found = true
				continue
			}
			kept = append(kept, lk)
		}
		if !found {
			return ErrPrecondition
		}
		if err := l.kv.Do(ctx, l.kv.B().Del().Key(lockByToken(token)).Build()).Error(); err != nil {
			return err
		}
		return l.store(ctx, key, p, kept, "-")
	})
}

// LockPath locks a path in a person's tree for them (WebDAV LOCK). It
// needs the right to change what is there: who may only add things would
// otherwise keep everybody else from theirs.
func (s *Service) LockPath(ctx context.Context, u User, p string, deep, shared bool, owner string, timeout time.Duration) (*Lock, error) {
	if err := s.MayChange(ctx, u, p); err != nil {
		return nil, err
	}
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, err
	}
	return s.locks.Acquire(ctx, u.ID, l.m.key, l.inner, deep, shared, owner, timeout)
}

// MayChange says whether u may change what is, or will be, at p.
func (s *Service) MayChange(ctx context.Context, u User, p string) error {
	l, err := s.resolve(ctx, u, p)
	if err == nil && !l.m.perm.Has(PermUpdate) {
		err = noPerm("update")
	}
	return err
}

// LockOf is the lock covering a path in a person's tree, or nil.
func (s *Service) LockOf(ctx context.Context, u User, p string) (*Lock, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, err
	}
	return s.locks.Find(ctx, l.m.key, l.inner)
}

// LocksOf lists every lock covering a path in a person's tree.
func (s *Service) LocksOf(ctx context.Context, u User, p string) ([]Lock, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, err
	}
	return s.locks.covering(ctx, l.m.key, l.inner)
}

// LockTokenOf is the covering lock of p with this token, or nil.
func (s *Service) LockTokenOf(ctx context.Context, u User, p, token string) (*Lock, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, err
	}
	return s.locks.FindToken(ctx, l.m.key, l.inner, token)
}

// mayRelease says whether u may end or extend lk, a lock covering p:
// it is their own, or they may change what it is on (an Office session's
// editors share one lock). A lock's token alone is no right: everybody who
// can read the file is told it. A link's visitor has the id of the link's
// maker, whose locks are not the visitor's.
func (s *Service) mayRelease(ctx context.Context, u User, p string, lk *Lock) error {
	if !u.Scoped() && u.ID != 0 && lk.UserID == u.ID {
		return nil
	}
	return s.MayChange(ctx, u, p)
}

// UnlockPath removes the lock with token if it covers p.
func (s *Service) UnlockPath(ctx context.Context, u User, p, token string) error {
	lk, err := s.LockTokenOf(ctx, u, p, token)
	if err != nil {
		return err
	}
	if lk == nil {
		return ErrPrecondition
	}
	if err := s.mayRelease(ctx, u, p, lk); err != nil {
		return err
	}
	return s.locks.Release(ctx, token)
}

// RefreshLock extends the lock with token if it covers p.
func (s *Service) RefreshLock(ctx context.Context, u User, p, token string, timeout time.Duration) (*Lock, error) {
	lk, err := s.LockTokenOf(ctx, u, p, token)
	if err != nil {
		return nil, err
	}
	if lk == nil {
		return nil, ErrPrecondition
	}
	if err := s.mayRelease(ctx, u, p, lk); err != nil {
		return nil, err
	}
	return s.locks.Refresh(ctx, token, timeout)
}
