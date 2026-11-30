package changes

import (
	"context"
	"encoding/hex"
	"strconv"

	"hearth/internal/db/store"
)

// Entry is a file or folder as the sync API shows it, everywhere one
// appears: in the feed, in listings, in a write's answer (docs/sync-api.md
// section 5). Folders carry no size, etag or hash (5.1): they are not
// renumbered when something below them changes, so a client would hold
// stale ones by design.
type Entry struct {
	ID     string  `json:"id"`
	Parent *string `json:"parent"`
	Name   string  `json:"name"`
	Type   string  `json:"type"` // "file" or "folder"
	Size   *int64  `json:"size"`
	MTime  int64   `json:"mtime"` // microseconds since 1970
	ETag   *string `json:"etag"`
	Hash   *string `json:"hash"` // "sha256:<hex>", null while not known
	Exec   bool    `json:"exec"`
	// Perms is reserved for rights narrower than the mount's; version 1
	// always sends null.
	Perms *int   `json:"perms"`
	Crypt *Crypt `json:"crypt"`
	Seq   int64  `json:"seq"`
	// List, on a folder in the feed only: it was put here by a move or a
	// restore after the cursor, so what is inside it keeps older numbers;
	// a client that does not hold it lists it (6.3).
	List bool `json:"list,omitempty"`
}

// Crypt marks a folder that is the top of an encrypted folder (section
// 15): mode "rest" or "e2ee", with the end-to-end metadata's counter.
type Crypt struct {
	Mode    string `json:"mode"`
	Counter *int64 `json:"counter,omitempty"`
}

// EntryID is the API's form of an entry id (1.4: a string, safe in
// JavaScript hosts).
func EntryID(id int64) string { return strconv.FormatInt(id, 10) }

// ParseEntryID reads an id the client sent; false for anything that is
// not one this server makes.
func ParseEntryID(s string) (int64, bool) {
	if s == "" || len(s) > 19 || s[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

// HashText is a hash as the API writes it.
func HashText(sum []byte) string { return "sha256:" + hex.EncodeToString(sum) }

// entryOf shapes a cache row seen through a mount whose root entry is
// root; cursorSeq decides "list" (pass -1 in listings, which never set it).
func entryOf(e store.FsEntry, root int64, cursorSeq int64, crypt map[int64]*Crypt) Entry {
	out := Entry{ID: EntryID(e.ID), Name: e.Name, MTime: e.Mtime.UnixMicro(), Exec: e.Exec && !e.IsDir, Seq: e.ChangeSeq}
	if e.ID != root && e.ParentID != nil {
		p := EntryID(*e.ParentID)
		out.Parent = &p
	}
	if e.IsDir {
		out.Type = "folder"
		out.Crypt = crypt[e.ID]
		out.List = cursorSeq >= 0 && e.PlacedSeq > cursorSeq
		return out
	}
	out.Type = "file"
	size, etag := e.Size, e.Etag
	out.Size, out.ETag = &size, &etag
	if e.ContentHash != nil {
		h := HashText(e.ContentHash)
		out.Hash = &h
	}
	return out
}

// cryptOf reads the encryption of the folders among rows (one query, only
// when there are folders).
func cryptOf(ctx context.Context, q *store.Queries, rows []store.FsEntry) (map[int64]*Crypt, error) {
	var dirs []int64
	for _, e := range rows {
		if e.IsDir {
			dirs = append(dirs, e.ID)
		}
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	cs, err := q.CryptOfEntries(ctx, dirs)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*Crypt, len(cs))
	for _, c := range cs {
		cr := &Crypt{Mode: c.Mode}
		if c.Mode == "e2ee" {
			n := c.Counter
			cr.Counter = &n
		}
		out[c.EntryID] = cr
	}
	return out, nil
}
