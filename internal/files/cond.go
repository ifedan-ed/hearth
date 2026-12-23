package files

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/etag"
	"hearth/internal/fault"
)

// The conditions a caller puts on a change (docs/sync-api.md 8.1), and
// what a refusal says (8.4).
//
// Invariant: a condition is judged only by the functions here, on a row
// read under the hold of its place (hold.go), and the row cannot change
// until the hold ends. The same functions judge it once more before a
// body is received, without a hold: that early answer is a courtesy (a
// doomed upload is refused before its bytes are sent) and decides nothing.

// Cond is what the caller believes is at a place. The zero value is no
// condition: WebDAV and the web app may write unconditionally (the last
// writer wins, each write still whole); the sync API's handlers refuse a
// request without one before they come here (428).
type Cond struct {
	// IfMatch: the file's etag must be exactly this; "*": anything must
	// be there (WebDAV's form). Quotes around it are ignored.
	IfMatch string
	// IfHash: the file's stored content hash must be exactly this.
	IfHash []byte
	// IfNoneMatch: nothing may have the name (create only).
	IfNoneMatch bool
	// IfSeq: the folder's own change number must be exactly this, in a
	// storage whose epoch the request names (judgeNumber).
	IfSeq *int64
	// UnchangedSince: nothing at or below the folder may have a change
	// number above this (a folder's delete, 9.7).
	UnchangedSince *int64
	// UnchangedIn is the storage UnchangedSince is a number of. The folder
	// may have been moved to another between the caller's look and the
	// hold, where the number says nothing.
	UnchangedIn string
	// ID, when not 0, is the entry the caller means: the entry at the
	// place must be this one. The doors that address by id (the sync API)
	// resolved the id to a path before the hold; if the entry was moved
	// or replaced meanwhile the place holds another, and the operation
	// answers errElsewhere so the door resolves the id again.
	ID int64
}

// The condition names of 8.4.
const (
	FailedIfMatch        = "ifMatch"
	FailedIfHash         = "ifHash"
	FailedIfNoneMatch    = "ifNoneMatch"
	FailedIfSeq          = "ifSeq"
	FailedUnchangedSince = "unchangedSince"
	FailedReplaceID      = "replace.id"
	FailedReplaceIfMatch = "replace.ifMatch"
	FailedReplaceIfHash  = "replace.ifHash"
)

// Refused is the detail a refusal carries when the present state decides
// it (a 412, a 409 "exists" or "hash_unknown", a 423): which condition
// failed and the entry it was judged on, as read under the hold. Mount
// names the storage the entry is in, for the door that shapes it for its
// caller. The web API shows only Failed.
type Refused struct {
	Failed string         `json:"failed,omitempty"`
	Entry  *store.FsEntry `json:"-"`
}

// ErrHashUnknown answers a hash condition on a file whose hash the server
// does not know yet (8.1): the caller then conditions on the etag.
var ErrHashUnknown = fault.Conflict("hash_unknown", "The file's hash is not known yet")

// ErrHashMismatch answers a body whose bytes are not the bytes announced
// (docs/sync-api.md 9.1, I5). Nothing was stored.
var ErrHashMismatch = fault.Invalid("hash_mismatch", "The bytes received are not the bytes announced")

// errElsewhere: the entry a caller named by id is not (or no longer) at
// the place that was held. Never shown to a client: the by-id doors
// resolve the id again and repeat (byid.go).
var errElsewhere = fault.New(409, "moved_meanwhile", "The entry was moved meanwhile")

// SelectionError is for actions confirmed on a specific listing. Unlike
// by-id clients these callers must not follow a moved entry or expose the
// entry that replaced it through the details of a refused condition.
func SelectionError(err error) error {
	if errors.Is(err, errElsewhere) || errors.Is(err, ErrPrecondition) {
		return fault.Conflict("file_changed", "This item changed. Refresh the list and try again.")
	}
	return err
}

// failed is the 412 for condition which, judged on e (nil when nothing is
// there).
func failed(which string, e *store.FsEntry) error {
	return ErrPrecondition.With(Refused{Failed: which, Entry: e})
}

// RefusedOf finds the detail of a refusal, if it carries one.
func RefusedOf(err error) (Refused, bool) {
	f, ok := fault.As(err)
	if !ok {
		return Refused{}, false
	}
	r, ok := f.Details.(Refused)
	return r, ok
}

// judgeFile judges the conditions a change of a file's content, time,
// place or existence may carry, on the row at its place (nil: nothing is
// there). ifMatchName and ifHashName are the names the failures carry
// (the conditions on a move's occupant have their own).
func (c Cond) judgeFile(e *store.FsEntry) error {
	return c.judge(e, FailedIfMatch, FailedIfHash)
}

func (c Cond) judge(e *store.FsEntry, ifMatchName, ifHashName string) error {
	if c.ID != 0 && (e == nil || e.ID != c.ID) {
		return errElsewhere
	}
	if c.IfNoneMatch && e != nil {
		return failed(FailedIfNoneMatch, e)
	}
	if c.IfMatch != "" {
		want := etag.Bare(c.IfMatch)
		if e == nil || (want != "*" && want != e.Etag) {
			return failed(ifMatchName, e)
		}
	}
	if c.IfHash != nil {
		switch {
		case e == nil:
			return failed(ifHashName, nil)
		case e.ContentHash == nil:
			return ErrHashUnknown.With(Refused{Entry: e})
		case !bytes.Equal(e.ContentHash, c.IfHash):
			return failed(ifHashName, e)
		}
	}
	if c.IfSeq != nil && (e == nil || e.ChangeSeq != *c.IfSeq) {
		return failed(FailedIfSeq, e)
	}
	return nil
}

// ErrEpochUnnamed refuses a folder's number from a device that names no
// epoch at all: nothing says which storage's number it is.
var ErrEpochUnnamed = fault.New(428, "precondition_required", "This change needs the epoch of the folder's storage").
	With(map[string]string{"condition": "epoch"})

// judgeNumber judges which storage a folder's number (IfSeq) is of, once
// it is known to equal the entry's (docs/sync-api.md 8.1). Each storage
// counts its own changes, and an entry moved to another takes a number of
// that one: a folder the web moved from home into a share can carry there
// the very number it had at home, and a device that has not heard would
// move it back out, its condition met by chance. The number is the
// device's only if the device names the epoch of the storage the folder is
// in now. Etags need no such judgment (random, new with every move), nor
// do hashes (they name the bytes, wherever they are).
func (h *held) judgeNumber(ctx context.Context, c Cond, e *store.FsEntry) error {
	if c.IfSeq == nil {
		return nil
	}
	named, ok := epochsOf(ctx)
	if !ok {
		return ErrEpochUnnamed
	}
	head, err := h.q.GetHead(ctx, e.StorageKey)
	if err != nil && !db.NotFound(err) {
		return err
	}
	if err != nil || !slices.Contains(named, head.Epoch) {
		return failed(FailedIfSeq, e)
	}
	return nil
}

// ErrMountRoot refuses moving, renaming, deleting or replacing the top of
// a mount by its id (docs/sync-api.md 5.2): where a mount sits is the
// person's choice, made in the web app.
var ErrMountRoot = fault.New(403, "mount_root", "That is the top of a share or a mounted folder")

// noPerm is ErrForbidden saying which right is missing ("read",
// "update", "create", "delete"; docs/sync-api.md 14.2).
func noPerm(need string) error {
	return ErrForbidden.With(map[string]string{"need": need})
}
