package changes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// The restore guard (docs/sync-api.md 6.8, rulings R29 and R22).
//
// A database put back from a backup without `hearth sync new-epoch` would
// hand out again, for other changes, numbers that clients already saw. The
// guard finds such a database by a random lineage value kept in two
// places: the database (sync_lineage) and a file in a folder outside the
// database and the primary store (SYNC_LINEAGE_DIR), which no backup
// holds and no restore writes. Each check compares the two and, when they
// agree, writes a new value to both. A restored database brings back a
// value the outside file has moved on from; so does one put back under a
// running server, at the next check. Either way every storage gets a new
// epoch and the id sequences move on (newEpochs) before the check
// returns.
//
//   - G1: checked before the first request of the sync API after a start
//     (cmd/hearth serve) and every 30 seconds while serving (RunLineage).
//   - G2: different values, or the outside value missing while the
//     database has feed rows: new epochs, logged as an error and recorded
//     in sync_new_epochs. In doubt, new epochs: they cost each device a
//     listing, never data.
//   - G3: a renewal writes the new value outside as "next", then to the
//     database, then outside as "current"; a check accepts either outside
//     value, so a process killed between any two writes raises no false
//     alarm at the next start.
//   - G4: processes of one instance share the folder and renew one at a
//     time, under a lock on a file in it (flock).
//
// The guard does not count numbers: a restore of one change is found as
// surely as one of a million. It replaces the restore mark of every 1000
// numbers once kept in the primary store, which a restore of fewer numbers
// passed, and a restore of database and files together brought back.

// lineageFile and lineageLock are the guard's files in SYNC_LINEAGE_DIR.
const (
	lineageFile = "lineage.json"
	lineageLock = "lineage.lock"
)

// LineageEvery is how often a serving process checks the lineage: twice
// within the contract's 60 seconds, so one slow check still leaves it
// inside them.
const LineageEvery = 30 * time.Second

// withdrawnMark is where the restore mark this guard replaces was kept in
// the primary store; the first check of a process removes it.
const withdrawnMark = "sync/restore-mark.json"

// outside is the lineage file's content.
type outside struct {
	Current string `json:"current"`
	// Next is set while a renewal is under way (G3).
	Next string `json:"next,omitempty"`
}

// errStopped ends a renewal at a point a test chose (lineageStop).
var errStopped = errors.New("sync: lineage renewal stopped for a test")

// CheckLineage compares the database's lineage value with the outside one
// and renews both; on a difference it first gives every storage a new
// epoch and moves the id sequences on. It reports whether it did.
//
// Each restored value alarms once per process: when new epochs were made
// for a value and the renewal then failed (the outside file could not be
// written), the checks that follow finish the renewal without making new
// epochs again. A restart forgets it and alarms once more, which costs a
// listing, never data.
func (f *Feed) CheckLineage(ctx context.Context) (bool, error) {
	dir := f.d.LineageDir
	unlock, err := lockLineage(dir)
	if err != nil {
		return false, err
	}
	defer unlock()
	f.dropWithdrawnMark(ctx)

	renewed := false
	for try := 0; try < lineageTries; try++ {
		out, present, err := readOutside(dir)
		if err != nil {
			return renewed, err
		}
		q := store.New(f.d.Pool)
		inDB, err := q.GetLineage(ctx)
		if err != nil && !db.NotFound(err) {
			return renewed, err
		}
		hasRows, err := q.HasFeedRows(ctx)
		if err != nil {
			return renewed, err
		}
		reason := ""
		switch {
		case !hasRows:
			// A first start: no storage has numbers yet, so nothing a
			// client holds can be contradicted.
		case !present:
			reason = "the restore guard's outside value is missing (" + filepath.Join(dir, lineageFile) + ")"
		case inDB == "" || inDB != out.Current && inDB != out.Next:
			reason = "the database's lineage value is not the one this server last wrote: the database was put back from a backup"
		}
		if f.lineageStop != nil && f.lineageStop("compared") {
			return renewed, errStopped
		}
		if reason != "" && !(f.alarmed && f.alarmedOn == inDB) {
			f.d.Log.ErrorContext(ctx, "sync: new epochs for every storage; sync clients list their folders again", "reason", reason)
			if err := f.newEpochs(ctx, reason); err != nil {
				return renewed, err
			}
			f.alarmed, f.alarmedOn, renewed = true, inDB, true
		}
		err = f.renewLineage(ctx, dir, inDB)
		if errors.Is(err, errLineageMoved) {
			// The database changed since it was read: read again, and
			// judge what it holds now.
			continue
		}
		if err == nil {
			f.alarmed = false
		}
		return renewed, err
	}
	return renewed, errLineageMoved
}

// lineageTries bounds the checks of one CheckLineage when the database's
// value keeps changing under it.
const lineageTries = 3

// errLineageMoved: the database's lineage value is no longer the one the
// check compared.
var errLineageMoved = errors.New("sync: the database's lineage value changed during the check")

// RunLineage checks the lineage at each tick until ctx ends (G1;
// cmd/hearth serve gives it a ticker of LineageEvery). A failed check is
// logged and tried again at the next tick.
func (f *Feed) RunLineage(ctx context.Context, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		if _, err := f.CheckLineage(ctx); err != nil && ctx.Err() == nil {
			f.d.Log.ErrorContext(ctx, "sync: restore guard check failed", "err", err)
		}
	}
}

// renewLineage writes a new value: outside as next, in the database,
// outside as current (G3). current is the database's value the check
// compared: it stays the outside "current" while "next" is written, so
// whichever of the two the database holds after a cut, the file names it;
// and the database's write takes effect only over that value
// (errLineageMoved otherwise).
func (f *Feed) renewLineage(ctx context.Context, dir, current string) error {
	b := make([]byte, 16)
	rand.Read(b)
	v := "l_" + hex.EncodeToString(b)
	if f.lineageStop != nil && f.lineageStop("write") {
		return errStopped
	}
	if err := writeOutside(dir, outside{Current: current, Next: v}); err != nil {
		return err
	}
	if f.lineageStop != nil && f.lineageStop("next") {
		return errStopped
	}
	q := store.New(f.d.Pool)
	var n int64
	var err error
	if current == "" {
		n, err = q.FirstLineage(ctx, v)
	} else {
		n, err = q.RenewLineage(ctx, store.RenewLineageParams{Value: v, Compared: current})
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return errLineageMoved
	}
	if f.lineageStop != nil && f.lineageStop("database") {
		return errStopped
	}
	return writeOutside(dir, outside{Current: v})
}

// newEpochs gives every storage a new epoch and moves the id sequences
// on by 2^32 (R22), with the reason recorded, in one transaction.
//
// It first takes the fence of internal/files/section exclusively: a sync
// client's write holds it shared from the judgment of the device's epochs
// to the record of its change (docs/sync-api.md 8.1, internal/files
// epochs.go), so this waits for every such write in progress, and those
// that come after it are judged against the new epochs. No write can be
// judged on the old epoch and recorded after the new one.
func (f *Feed) newEpochs(ctx context.Context, reason string) error {
	return pgx.BeginFunc(ctx, f.d.Pool, func(tx pgx.Tx) error {
		if err := section.LockFence(ctx, tx); err != nil {
			return err
		}
		q := store.New(tx)
		if _, err := q.NewEpochs(ctx); err != nil {
			return err
		}
		if err := q.MoveIDSequences(ctx); err != nil {
			return err
		}
		return q.RecordNewEpochs(ctx, reason)
	})
}

// NewEpoch gives every storage a new random epoch and moves the id
// sequences on (`hearth sync new-epoch`, run by the restore playbook after
// a database restore and by an operator after restoring by hand). It needs
// only the database and works with the server stopped.
func (f *Feed) NewEpoch(ctx context.Context) error {
	return f.newEpochs(ctx, "hearth sync new-epoch")
}

// dropWithdrawnMark removes the old restore mark from the primary store,
// once per process.
func (f *Feed) dropWithdrawnMark(ctx context.Context) {
	if f.markGone {
		return
	}
	if err := f.d.Store.Remove(ctx, withdrawnMark); err != nil && !errors.Is(err, storage.ErrNotFound) {
		f.d.Log.WarnContext(ctx, "sync: the withdrawn restore mark was not removed", "path", withdrawnMark, "err", err)
		return
	}
	f.markGone = true
}

// lockLineage takes the folder's lock (G4); the returned function
// releases it.
func lockLineage(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("sync: restore guard folder (SYNC_LINEAGE_DIR): %w", err)
	}
	l, err := os.OpenFile(filepath.Join(dir, lineageLock), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sync: restore guard folder (SYNC_LINEAGE_DIR): %w", err)
	}
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		l.Close()
		return nil, fmt.Errorf("sync: restore guard lock: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(l.Fd()), syscall.LOCK_UN)
		l.Close()
	}, nil
}

// readOutside reads the outside value; present is false when there is
// none. An unreadable file is an error, never "missing": a damaged file
// is for a person to look at, not a reason for new epochs at every check.
func readOutside(dir string) (outside, bool, error) {
	name := filepath.Join(dir, lineageFile)
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return outside{}, false, nil
	}
	if err != nil {
		return outside{}, false, err
	}
	var o outside
	if err := json.Unmarshal(raw, &o); err != nil {
		return outside{}, false, fmt.Errorf("sync: restore guard file %s: %w", name, err)
	}
	return o, o.Current != "" || o.Next != "", nil
}

// writeOutside replaces the file durably: a new file, flushed, renamed
// over the old one, and the folder flushed.
func writeOutside(dir string, o outside) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, lineageFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	_, werr := tmp.Write(raw)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, lineageFile)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
