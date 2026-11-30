package changes

import (
	"context"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Prune drops removal markers older than GoneDays (docs/sync-api.md 6.8),
// and earlier once every device of everyone who can see a storage has
// acknowledged a cursor at or past them (PruneAcked). Each storage
// remembers the highest number it dropped: a cursor below that may have
// missed a marker and is answered "expired, retention". Run daily.
// Correctness never depends on the early drop: a device behind it lists
// its mount again.
func (f *Feed) Prune(ctx context.Context) (int64, error) {
	n, err := store.New(f.d.Pool).PruneGone(ctx, time.Now().AddDate(0, 0, -f.d.GoneDays))
	if err != nil {
		return n, err
	}
	m, err := f.PruneAcked(ctx)
	return n + m, err
}

// PruneAcked drops the markers of each storage at or below the lowest
// number every device that can see the storage has acknowledged for it.
//
// "Can see": for each person with a device, their mounts now (the same
// view the feed answers from); every device of that person must have
// acknowledged every one of their mounts on the storage in its present
// epoch, or nothing of that storage is dropped early. People without a
// device have no cursor to protect; a device connected later starts from
// a listing. A storage nobody with a device sees keeps its markers for
// GoneDays (a share's recipient may connect a device within them).
func (f *Feed) PruneAcked(ctx context.Context) (int64, error) {
	q := store.New(f.d.Pool)
	withGone, err := q.StoragesWithGone(ctx)
	if err != nil || len(withGone) == 0 {
		return 0, err
	}
	devices, err := q.AllSyncDevices(ctx)
	if err != nil || len(devices) == 0 {
		return 0, err
	}
	acks, err := q.AllAcks(ctx)
	if err != nil {
		return 0, err
	}
	// ack[device][mount] is the acknowledged cursor.
	ack := map[int64]map[string]store.SyncAck{}
	for _, a := range acks {
		if ack[a.DeviceID] == nil {
			ack[a.DeviceID] = map[string]store.SyncAck{}
		}
		ack[a.DeviceID][a.Mount] = a
	}
	// low[storage]: the lowest acknowledged number over every device and
	// mount that sees it; blocked: some device has not acknowledged one.
	low := map[string]int64{}
	blocked := map[string]bool{}
	byUser := map[int64][]int64{}
	names := map[int64]store.AllSyncDevicesRow{}
	for _, d := range devices {
		byUser[d.UserID] = append(byUser[d.UserID], d.ID)
		names[d.UserID] = d
	}
	for uid, ids := range byUser {
		who := names[uid]
		err := f.settled(ctx, files.User{ID: uid, Username: who.Username, Guest: who.Kind == "guest"}, false, func(v *view, _ *store.Queries) error {
			for _, m := range v.Mounts.Mounts {
				for _, id := range ids {
					a, ok := ack[id][m.ID]
					if !ok || a.StorageKey != m.Storage || a.Epoch != m.Epoch {
						blocked[m.Storage] = true
						continue
					}
					if cur, seen := low[m.Storage]; !seen || a.Seq < cur {
						low[m.Storage] = a.Seq
					}
				}
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	var dropped int64
	for _, key := range withGone {
		upto, seen := low[key]
		if !seen || blocked[key] || upto <= 0 {
			continue
		}
		n, err := q.PruneGoneUpto(ctx, store.PruneGoneUptoParams{StorageKey: key, Upto: upto})
		if err != nil {
			return dropped, err
		}
		dropped += n
	}
	return dropped, nil
}

// Status is the feed's state for an operator (`hearth sync status`).
type Status struct {
	Storages int   `json:"storages"`
	Markers  int64 `json:"markers"`
	// Unhashed: files of the primary store whose hash is not known yet;
	// no client should sync real files until it is 0 (docs/sync-api.md
	// 18.2).
	Unhashed int64          `json:"unhashed"`
	Heads    []StorageState `json:"heads"`
	// LastNewEpochs is when every storage last got a new epoch, and why
	// (the command or the restore guard, lineage.go); nil: never.
	LastNewEpochs *NewEpochs `json:"lastNewEpochs"`
}

// NewEpochs is one making of new epochs.
type NewEpochs struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// StorageState is one storage's head.
type StorageState struct {
	Storage string `json:"storage"`
	Seq     int64  `json:"seq"`
	Epoch   string `json:"epoch"`
	Pruned  int64  `json:"pruned"`
}

// Status reads the feed's state.
func (f *Feed) Status(ctx context.Context) (Status, error) {
	q := store.New(f.d.Pool)
	heads, err := q.AllHeads(ctx)
	if err != nil {
		return Status{}, err
	}
	st := Status{Storages: len(heads), Heads: make([]StorageState, len(heads))}
	for i, h := range heads {
		st.Heads[i] = StorageState{Storage: h.StorageKey, Seq: h.Seq, Epoch: h.Epoch, Pruned: h.PrunedSeq}
	}
	if st.Markers, err = q.GoneCount(ctx); err != nil {
		return Status{}, err
	}
	if last, err := q.LastNewEpochs(ctx); err == nil {
		st.LastNewEpochs = &NewEpochs{At: last.At, Reason: last.Reason}
	} else if !db.NotFound(err) {
		return Status{}, err
	}
	st.Unhashed, err = f.d.Files.UnhashedCount(ctx)
	return st, err
}
