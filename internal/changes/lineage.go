package changes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
// places: the database (sync_lineage) and an outside place apart from the
// database and the primary store, which no backup holds and no restore
// writes (outside.go: a file in SYNC_LINEAGE_DIR, or in a cluster a
// ConfigMap). Each check compares the two and, when they agree, writes a
// new value to both. A restored database brings back a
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
//   - G4: processes of one instance share the outside place and renew
//     one at a time, under its lock (flock on a file of the folder, or a
//     Postgres advisory lock beside the ConfigMap). Every outside write
//     names the version the check read, so even a writer outside the
//     lock never overwrites a value it did not compare
//     (errOutsideMoved: the check reads again).
//
// The guard does not count numbers: a restore of one change is found as
// surely as one of a million. It replaces the restore mark of every 1000
// numbers once kept in the primary store, which a restore of fewer numbers
// passed, and a restore of database and files together brought back.

// LineageEvery is how often a serving process checks the lineage: twice
// within the contract's 60 seconds, so one slow check still leaves it
// inside them.
const LineageEvery = 30 * time.Second

// withdrawnMark is where the restore mark this guard replaces was kept in
// the primary store; the first check of a process removes it.
const withdrawnMark = "sync/restore-mark.json"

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
	place := f.d.Outside
	unlock, err := place.Lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	f.dropWithdrawnMark(ctx)

	renewed, moved := false, errLineageMoved
	for try := 0; try < lineageTries; try++ {
		out, version, present, err := place.Read(ctx)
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
			reason = "the restore guard's outside value is missing (" + place.Where() + ")"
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
		err = f.renewLineage(ctx, place, version, inDB)
		if errors.Is(err, errLineageMoved) || errors.Is(err, errOutsideMoved) {
			// The database or the outside value changed since it was
			// read: read both again, and judge what they hold now.
			moved = err
			continue
		}
		if err == nil {
			f.alarmed = false
		}
		return renewed, err
	}
	return renewed, moved
}

// lineageTries bounds the checks of one CheckLineage when the database's
// or the outside value keeps changing under it.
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
// (errLineageMoved otherwise). version is the outside value's as the
// check read it: each outside write names the one before it
// (errOutsideMoved when the place moved on).
func (f *Feed) renewLineage(ctx context.Context, place Outside, version, current string) error {
	b := make([]byte, 16)
	rand.Read(b)
	v := "l_" + hex.EncodeToString(b)
	if f.lineageStop != nil && f.lineageStop("write") {
		return errStopped
	}
	version, err := place.Write(ctx, outside{Current: current, Next: v}, version)
	if err != nil {
		return err
	}
	if f.lineageStop != nil && f.lineageStop("next") {
		return errStopped
	}
	q := store.New(f.d.Pool)
	var n int64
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
	_, err = place.Write(ctx, outside{Current: v}, version)
	return err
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
		if err := q.MoveTalkNumbers(ctx); err != nil {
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
