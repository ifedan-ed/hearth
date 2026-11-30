// Package intent keeps the intents of internal/files: the durable record
// of an operation that has begun changing the primary store and has not
// yet recorded it (docs/sync-server.md section 4). It stores and finds
// them; what an intent means and how it is finished is internal/files'.
//
// Invariants (the callers' half is in internal/files/hold.go):
//
//   - N1. An intent is added, in a statement of its own that commits at
//     once, before the first step on the backend that it describes.
//   - N2. An intent is deleted only inside the transaction that records
//     its operation, or when the operation was undone before anything
//     became visible.
//   - N3. Touching finds every intent that a hold of a set must finish
//     first: those with a place the set's hold excludes (section.Set's
//     Overlaps, the same rule as the locks).
package intent

import (
	"context"
	"encoding/json"
	"time"

	hearthdb "hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files/section"
)

// Kind names an operation.
type Kind string

const (
	Write   Kind = "write"   // a file's content, created or replaced
	Meta    Kind = "meta"    // a file's time or execute bit
	Move    Kind = "move"    // a move or rename, with or without replace
	Trash   Kind = "trash"   // a delete into the trash
	Untrash Kind = "untrash" // a restore from the trash
)

// Intent is one operation not yet recorded.
type Intent struct {
	ID   int64
	Kind Kind
	// A, and for a move or restore B, are the places the operation holds
	// exclusively.
	A section.Place
	B *section.Place
	// Body is the operation's own description (internal/files).
	Body    json.RawMessage
	Created time.Time
}

// Places are the places the intent's operation holds exclusively.
func (i Intent) Places() []section.Place {
	if i.B == nil {
		return []section.Place{i.A}
	}
	return []section.Place{i.A, *i.B}
}

// From is an intent read by another query of fs_intents (internal/files
// finds a session's write by its body).
func From(r store.FsIntent) Intent { return of(r) }

func of(r store.FsIntent) Intent {
	i := Intent{ID: r.ID, Kind: Kind(r.Kind), A: section.Place{Key: r.KeyA, Path: r.PathA}, Body: r.Body, Created: r.CreatedAt}
	if r.KeyB != nil && r.PathB != nil {
		i.B = &section.Place{Key: *r.KeyB, Path: *r.PathB}
	}
	return i
}

// Add stores an intent; db must not be inside a transaction, so that the
// intent is committed when Add returns (N1), except a transaction that
// the caller commits at once and before any step of the operation
// (files' gated begin: a session's gate in the same commit).
func Add(ctx context.Context, db store.DBTX, kind Kind, a section.Place, b *section.Place, body any) (Intent, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return Intent{}, err
	}
	p := store.AddIntentParams{Kind: string(kind), KeyA: a.Key, PathA: a.Path, Body: raw}
	if b != nil {
		p.KeyB, p.PathB = &b.Key, &b.Path
	}
	r, err := store.New(db).AddIntent(ctx, p)
	if err != nil {
		return Intent{}, err
	}
	return of(r), nil
}

// Delete removes an intent and reports whether it was there.
func Delete(ctx context.Context, db store.DBTX, id int64) (bool, error) {
	n, err := store.New(db).DeleteIntent(ctx, id)
	return n > 0, err
}

// Get reads an intent again; ok false when it is gone (its operation was
// recorded meanwhile).
func Get(ctx context.Context, db store.DBTX, id int64) (Intent, bool, error) {
	r, err := store.New(db).GetIntent(ctx, id)
	if err != nil {
		if hearthdb.NotFound(err) {
			return Intent{}, false, nil
		}
		return Intent{}, false, err
	}
	return of(r), true, nil
}

// Touching are the intents a hold of set must finish before it does
// anything (N3), oldest first.
func Touching(ctx context.Context, db store.DBTX, set section.Set) ([]Intent, error) {
	seen := map[string]bool{}
	var keys []string
	for _, ps := range [][]section.Place{set.Excl, set.Shared} {
		for _, p := range ps {
			if !seen[p.Key] {
				seen[p.Key] = true
				keys = append(keys, p.Key)
			}
		}
	}
	rows, err := store.New(db).IntentsOfStorages(ctx, keys)
	if err != nil {
		return nil, err
	}
	var out []Intent
	for _, r := range rows {
		i := of(r)
		for _, p := range i.Places() {
			if set.Overlaps(p) {
				out = append(out, i)
				break
			}
		}
	}
	return out, nil
}

// All are every intent, oldest first: recovery at start-up and the sweep
// of staged bytes read it.
func All(ctx context.Context, db store.DBTX) ([]Intent, error) {
	rows, err := store.New(db).AllIntents(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Intent, len(rows))
	for i, r := range rows {
		out[i] = of(r)
	}
	return out, nil
}
