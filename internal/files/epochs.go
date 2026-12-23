package files

import (
	"context"
	"slices"

	"hearth/internal/fault"
)

// The device's epochs on a write (docs/sync-api.md 8.1, changelogs (l)
// and (m)).
//
// A sync client plans each write on its view of a mount, and that view
// belongs to one restore epoch of the mount's storage (6.8). After the
// server's database is put back from a backup, the storage has a new
// epoch, and the restored entry may carry the very etag the client's
// plan conditions on (the backup holds that version): the etag passes,
// and the write would overwrite the restored content. So a client that
// knows the feature `epoch-writes` sends, with every write, the epochs of
// the storages its plan read, and the write is refused (412 `epoch`)
// when one of them is no longer its storage's present epoch.
//
// What is judged is the epochs named, not the storages touched
// (changelog (m), the simulator's C1). A storage the write touches whose
// epoch the device did not name is not evidence of a restore: the device
// planned a move inside its home mount while the web moved the file into
// a share, so the move now also touches the share's storage, which the
// plan never read. Judged per storage touched, that was 412 `epoch`, the
// device resynced as after a lost database and uploaded the file a second
// time. Such a storage is judged by its ordinary conditions alone (the
// renewed etag of the moved file, a copy's ifHash), which answer the
// ordinary 412 with the entry, and the device plans again from the feed.
// One condition does need the storage named: a folder's own number, which
// means nothing outside its storage (judgeNumber in cond.go).
// An epoch is a random value no other storage or lineage is given (6.8),
// so "a named epoch is not its storage's present one" is "a named epoch
// is no storage's present epoch": new epochs are made on every storage
// at once, and after a restore every epoch a device holds is gone.
//
// Invariants:
//
//   - The epochs are the request's: a door puts them on the request's
//     context (WithEpochs) and every hold that changes something on its
//     behalf (holdChange) judges them, first, on the hold's connection.
//     A door that names none (WebDAV, the web app, Office, a client built
//     before the feature) is judged on nothing, as before.
//   - The judgment and the change are one critical section with respect
//     to new epochs: such a hold holds the fence shared (section.Set.Fence)
//     from before it judges until its change is recorded, and new epochs
//     are made only under the fence held exclusively (internal/changes
//     newEpochs). A write is therefore either recorded before the new
//     epochs, or judged against them and refused.
//   - Adding only: epochs added to a context that has some are kept beside
//     them (an upload session's, fixed at its start, and the finishing
//     request's), and every one must still be present, so a later layer
//     can never lift what an earlier one requires.

// ErrEpoch refuses a write whose device's view of a storage belongs to an
// epoch that is no longer the storage's: the server was restored since
// the plan was made. Nothing changed; the client resyncs the mounts whose
// epochs it sent (6.8) before it plans again.
var ErrEpoch = fault.New(412, "epoch", "This server was restored from a backup since this change was planned")

// epochsKey holds a request's epochs on its context.
type epochsKey struct{}

// WithEpochs gives ctx the epochs a device sent with a write: each must
// still be its storage's present epoch when the write is judged. On a
// context that has epochs already, the new ones are added to them (both
// lists must hold). An empty list names nothing and leaves ctx as it is
// (an upload session started without epochs adds no requirement).
func WithEpochs(ctx context.Context, epochs []string) context.Context {
	if len(epochs) == 0 {
		return ctx
	}
	have, _ := epochsOf(ctx)
	return context.WithValue(ctx, epochsKey{}, distinct(append(slices.Clone(have), epochs...)))
}

// epochsOf is the epochs on ctx, and whether there are any to judge.
func epochsOf(ctx context.Context) ([]string, bool) {
	e, ok := ctx.Value(epochsKey{}).([]string)
	return e, ok
}

// EpochsOf is the epochs on ctx, for what a session keeps of its start
// (nil: none).
func EpochsOf(ctx context.Context) []string {
	e, _ := epochsOf(ctx)
	return e
}

// CheckEpochs is a door's early check, before anything else is read:
// every epoch named must be the present epoch of some storage. A stale
// one (a restore since) is ErrEpoch. It decides nothing for good: the
// same judgment under the hold, with the fence, does (judgeEpochs).
func (s *Service) CheckEpochs(ctx context.Context, epochs []string) error {
	return s.read().epochsPresent(ctx, epochs)
}

// judgeEpochs judges ctx's epochs, if it carries any, through r (under a
// hold that has the fence, the hold's connection).
func (r rows) judgeEpochs(ctx context.Context) error {
	want, ok := epochsOf(ctx)
	if !ok {
		return nil
	}
	return r.epochsPresent(ctx, want)
}

// epochsPresent is ErrEpoch unless every epoch of epochs is some storage's
// present epoch (an index scan of fs_feed_heads by epoch). Which storages
// the write touches does not enter: one whose epoch was not named is
// judged by its ordinary conditions (the head of this file).
func (r rows) epochsPresent(ctx context.Context, epochs []string) error {
	if len(epochs) == 0 {
		return nil
	}
	want := distinct(epochs)
	n, err := r.q.CountPresentEpochs(ctx, want)
	if err != nil {
		return err
	}
	if int(n) != len(want) {
		return ErrEpoch
	}
	return nil
}

// distinct is the list without repeats.
func distinct(l []string) []string {
	out := make([]string, 0, len(l))
	for _, v := range l {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
