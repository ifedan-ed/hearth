package httpapi

import (
	"context"
	"strings"

	"hearth/internal/files"
)

// The device's epochs on the sync API's writes (docs/sync-api.md 8.1,
// changelog (l), feature `epoch-writes`).
//
// Every write that changes a mount (9.1 to 9.7, the starts and finishes
// of 10 and 21) may carry
//
//	X-Hearth-Epoch: e_4f0c2a9d1b7e[, e_91aa03c5d2f0]
//
// the epochs, as the device last applied them, of the storages its plan
// read: the mount the write is in and, for a move or a copy between two
// storages it knows of, the other one's. internal/files judges them under the hold of
// the change itself (files/epochs.go); this file reads the header, holds
// a device that has sent it once to sending it always, and makes the
// early check.
//
// Why a header of its own, and not one more condition beside If-Match or
// in the JSON bodies: the epoch is not a fact about one entry but about
// the device's whole view of a storage, the same for every operation, and
// it goes on every write the same way whether its body is file content or
// JSON (8.1 puts conditions in the header or the body by the body's kind).
// The values alone are enough: an epoch is a random value that no other
// storage or lineage is ever given (6.8), so naming it names the storage
// and its lineage together, and the server needs no mount to look up.

// syncEpochMax is how many epochs one write may name: the storages of a
// move or a copy are two; a few more cost nothing.
const syncEpochMax = 8

// SyncEpoch is the header every write of this API reads. Exported because
// Huma reads the parameters of an embedded struct only when its type is
// exported.
type SyncEpoch struct {
	Epoch string `header:"X-Hearth-Epoch" maxLength:"600" doc:"The epochs of the storages this change was planned on, as last applied (feature epoch-writes)"`
}

// parseEpochs reads the header: one to syncEpochMax epochs, separated by
// commas, each 1 to 64 characters of [A-Za-z0-9_-] (the form of 1.4's
// opaque ids). Anything else is 400 bad_request, as a malformed etag is.
func parseEpochs(h string) ([]string, error) {
	parts := strings.Split(h, ",")
	if len(parts) > syncEpochMax {
		return nil, errSyncBadRequest
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.Trim(p, " \t")
		if !validOpaque(p) {
			return nil, errSyncBadRequest
		}
		out = append(out, p)
	}
	return out, nil
}

// validOpaque: 1 to 64 characters of [A-Za-z0-9_-].
func validOpaque(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// syncEpochs is the first step of every write: it gives the request's
// context the device's epochs for internal/files to judge, before
// anything is read.
//
//   - No header from a device that has never sent one: the write goes on
//     as it always did (a client built before the feature).
//   - No header from a device that has: 428 precondition_required, with
//     `details.condition` "epoch". A client that announced the feature
//     cannot lose its protection by leaving the header out once.
//   - A header: the device is marked as sending it (once), and every
//     epoch it names must be some storage's present epoch, else 412
//     `epoch` at once; the same is judged again under the write's hold.
//     A storage the write touches whose epoch it did not name is judged
//     by its ordinary conditions only (changelog (m)).
func (s *Server) syncEpochs(ctx context.Context, h string) (context.Context, error) {
	d := syncDevice(ctx)
	if h == "" {
		if d.EpochWrites {
			return ctx, errSyncPrecondRequired.With(map[string]string{"condition": "epoch"})
		}
		return ctx, nil
	}
	epochs, err := parseEpochs(h)
	if err != nil {
		return ctx, err
	}
	if err := s.auth.MarkEpochWrites(ctx, d); err != nil {
		return ctx, err
	}
	if err := s.files.CheckEpochs(ctx, epochs); err != nil {
		return ctx, err
	}
	return files.WithEpochs(ctx, epochs), nil
}
