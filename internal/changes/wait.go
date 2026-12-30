package changes

import (
	"context"
	"errors"
	"sort"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// WaitResult answers POST /sync/wait.
type WaitResult struct {
	// Changed names the mounts with something above their cursor, or
	// whose cursor is expired or invalid (the client learns which from
	// /sync/changes). Never null.
	Changed       []string `json:"changed"`
	MountsChanged bool     `json:"mountsChanged"`
	MountsTag     string   `json:"mountsTag"`
}

// How often an open wait looks again by itself. The event stream wakes it
// at once for changes made through Hearth; these bound the rest (the
// scanner, the background hashing, an event lost with a Valkey
// reconnect): F7 promises an answer within 2 seconds of a change.
const (
	waitLook       = time.Second
	waitMountsLook = 5 * time.Second
	// LiveEvery is how often an open wait, and a sync token's event
	// stream, ask whether their device still exists: well inside the 5
	// seconds within which both end after the device does (R36).
	LiveEvery = 2 * time.Second
	// probeMarkers bounds the markers one look reads per mount; more than
	// that counts as a change (the client reads the feed and moves on).
	probeMarkers = 200
)

// Wait answers at once when any of the person's named mounts has a change
// above its cursor, a cursor is expired or invalid, or the mounts' tag is
// not tag; otherwise it waits up to wait (at most WaitMax seconds) for one
// of those, and answers with nothing changed (docs/sync-api.md 6.7). It
// also ends, with nothing changed, when ctx ends or the instance is
// draining.
//
// live, when not nil, says whether whoever waits may still be answered
// (the device was not removed, its token did not end): it is asked at
// least every LiveEvery while the wait is open, and its error ends the
// wait (R36: within 5 seconds of the device's end).
func (f *Feed) Wait(ctx context.Context, u files.User, cursors map[string]string, tag string, wait time.Duration,
	live func(context.Context) error) (WaitResult, error) {
	wait = min(max(wait, 0), WaitMax*time.Second)
	res := WaitResult{Changed: []string{}}
	// One look: the view settled in the look's snapshot (settle.go), its
	// tag compared, the cursors probed in the same snapshot. The view is
	// kept between looks and built again when a snapshot contradicts it
	// and every few seconds (for what settling does not read: rights,
	// names, quotas).
	var v *view
	lookOnce := func(rebuild bool) (bool, error) {
		for try := 0; try < viewTries; try++ {
			if v == nil || rebuild {
				var err error
				if v, err = f.view(ctx, u, false); err != nil {
					return false, err
				}
			}
			var changed []string
			err := f.snapshot(ctx, func(q *store.Queries) error {
				if err := f.settle(ctx, q, v); err != nil {
					return err
				}
				if v.Tag != tag {
					return nil
				}
				var err error
				changed, err = f.changedMounts(ctx, q, v, cursors)
				return err
			})
			if errors.Is(err, errViewChanged) {
				rebuild = true
				continue
			}
			if err != nil {
				return false, err
			}
			res.MountsTag = v.Tag
			if v.Tag != tag {
				res.MountsChanged = true
				return true, nil
			}
			res.Changed = changed
			return len(changed) > 0, nil
		}
		return false, errViewUnsettled
	}
	if done, err := lookOnce(true); err != nil || done || wait == 0 {
		return res, err
	}
	// Wake on the person's file events; look again every second whatever
	// happens, and at the mounts every few.
	var wake <-chan struct{}
	if f.d.Hub != nil {
		sub := f.d.Hub.Subscribe(u.ID, "")
		defer f.d.Hub.Unsubscribe(sub)
		ch := make(chan struct{}, 1)
		go func() {
			for range sub.C {
				select {
				case ch <- struct{}{}:
				default:
				}
			}
			close(ch) // the stream ended: this instance is draining
		}()
		wake = ch
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	look := time.NewTicker(waitLook)
	defer look.Stop()
	lastMounts, lastLive := time.Now(), time.Now()
	for {
		select {
		case <-ctx.Done():
			return res, nil
		case <-deadline.C:
			return res, nil
		case _, ok := <-wake:
			if !ok {
				return res, nil
			}
		case <-look.C:
		}
		if live != nil && time.Since(lastLive) >= LiveEvery {
			lastLive = time.Now()
			if err := live(ctx); err != nil {
				return WaitResult{}, err
			}
		}
		rebuild := time.Since(lastMounts) >= waitMountsLook
		if rebuild {
			lastMounts = time.Now()
		}
		if done, err := lookOnce(rebuild); err != nil || done {
			return res, err
		}
	}
}

// changedMounts names, in the snapshot q of the settled view v, the mounts
// of cursors with something for the client (in name order): an unknown mount or a cursor that does not open (the
// client hears why from /sync/changes), a cursor its storage's head no
// longer accepts, or an entry or a marker of the mount above it.
func (f *Feed) changedMounts(ctx context.Context, q *store.Queries, v *view, cursors map[string]string) ([]string, error) {
	out := []string{}
	err := func() error {
		keys := make([]string, 0, len(cursors))
		for id := range cursors {
			if m := v.byID[id]; m != nil {
				keys = append(keys, m.key)
			}
		}
		heads, err := q.HeadsOf(ctx, keys)
		if err != nil {
			return err
		}
		head := make(map[string]store.FsFeedHead, len(heads))
		for _, h := range heads {
			head[h.StorageKey] = h
		}
		for id, text := range cursors {
			m := v.byID[id]
			c, ok := f.openCursor(text, id)
			if m == nil || !ok || c.Storage != m.key {
				out = append(out, id)
				continue
			}
			h, ok := head[m.key]
			if !ok || checkCursor(c, h) != nil {
				out = append(out, id)
				continue
			}
			if h.Seq == c.Seq {
				continue
			}
			has, err := f.hasChanges(ctx, q, v, m, c.Seq, h.Seq)
			if err != nil {
				return err
			}
			if has {
				out = append(out, id)
			}
		}
		return nil
	}()
	sort.Strings(out)
	return out, err
}

// hasChanges says whether mount m has an entry, a marker or (the home
// mount) a policy item numbered in (after, upto]: a cheap probe, not a
// page.
func (f *Feed) hasChanges(ctx context.Context, q *store.Queries, v *view, m *mountView, after, upto int64) (bool, error) {
	es, err := q.FeedEntries(ctx, store.FeedEntriesParams{StorageKey: m.key, After: after, Upto: upto, RootPath: m.rootPath,
		Nested: nonNil(m.nested), Lim: 1})
	if err != nil || len(es) > 0 {
		return len(es) > 0, err
	}
	ps, err := policiesOf(ctx, q, m, after, upto, 1)
	if err != nil || len(ps) > 0 {
		return len(ps) > 0, err
	}
	gs, err := q.FeedGone(ctx, store.FeedGoneParams{StorageKey: m.key, After: after, Upto: upto, Lim: probeMarkers + 1})
	if err != nil {
		return false, err
	}
	if len(gs) > probeMarkers {
		return true, nil
	}
	gone, _, err := goneFor(ctx, q, m, v.roots[m.key], gs)
	return len(gone) > 0, err
}

// Ack records how far a device has durably applied each of the person's
// mounts (POST /sync/ack). Advice only: nothing in the feed depends on it.
// Cursors that do not open, or name a mount the person no longer has, are
// skipped: a device may ack just as a share goes. It needs only the
// mounts' ids and storages, so its view is not settled.
func (f *Feed) Ack(ctx context.Context, u files.User, deviceID int64, cursors map[string]string) error {
	v, err := f.view(ctx, u, false)
	if err != nil {
		return err
	}
	q := store.New(f.d.Pool)
	for id, text := range cursors {
		m := v.byID[id]
		c, ok := f.openCursor(text, id)
		if m == nil || !ok || c.Storage != m.key {
			continue
		}
		if err := q.UpsertAck(ctx, store.UpsertAckParams{DeviceID: deviceID, Mount: id, StorageKey: c.Storage,
			Epoch: c.Epoch, Seq: c.Seq}); err != nil {
			return err
		}
	}
	return nil
}
