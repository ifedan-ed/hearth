package changes

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/storage"
)

// Change is one item of a page of the feed: an entry as it is now
// (Upsert), a marker that it left the mount (Gone), or, in the home
// mount only, the person's new encryption policy (Policy).
type Change struct {
	Upsert *Entry  `json:"upsert,omitempty"`
	Gone   *Gone   `json:"gone,omitempty"`
	Policy *Policy `json:"policy,omitempty"`
}

// Policy says the person's effective encryption policy for the folders
// they make at the top of their files changed (docs/sync-api.md 6.3,
// changelog (q)): "off", "default" or "required". It names no entry; a
// device retries once what it holds refused with e2ee_required (6.6
// rule 10). Written by internal/orgpolicy (e2eefeed.go).
type Policy struct {
	Seq  int64  `json:"seq"`
	E2EE string `json:"e2ee" enum:"off,default,required"`
}

// Gone says an entry left the mount: "trashed" (it may come back),
// "deleted" (for good) or "moved" (it still exists, maybe in another of
// the person's mounts).
type Gone struct {
	ID     string `json:"id"`
	Seq    int64  `json:"seq"`
	Reason string `json:"reason"`
}

// ChangesPage answers GET /sync/changes.
type ChangesPage struct {
	Mount     string   `json:"mount"`
	Storage   string   `json:"storage"`
	Epoch     string   `json:"epoch"`
	Changes   []Change `json:"changes"`
	Cursor    string   `json:"cursor"`
	More      bool     `json:"more"`
	MountsTag string   `json:"mountsTag"`
}

// clampLimit applies the page size rule: 1 to PageMax, 0 meaning PageMax.
func clampLimit(n int) int {
	if n <= 0 || n > PageMax {
		return PageMax
	}
	return n
}

// snapshot runs fn in one read-only REPEATABLE READ transaction: every
// statement of a page sees the database at one moment.
func (f *Feed) snapshot(ctx context.Context, fn func(q *store.Queries) error) error {
	return pgx.BeginTxFunc(ctx, f.d.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		func(tx pgx.Tx) error { return fn(store.New(tx)) })
}

// checkCursor compares a cursor with its storage's head: an *ExpiredError
// when the client must list the mount again.
func checkCursor(c cursor, h store.FsFeedHead) error {
	switch {
	case c.Epoch != h.Epoch:
		return &ExpiredError{Reason: ReasonEpoch, Epoch: h.Epoch}
	case c.Seq > h.Seq:
		return &ExpiredError{Reason: ReasonAhead, Epoch: h.Epoch}
	case c.Seq < h.PrunedSeq:
		return &ExpiredError{Reason: ReasonRetention, Epoch: h.Epoch}
	}
	return nil
}

// Changes is what changed in one of a person's mounts since a cursor
// (docs/sync-api.md 6.3), in ascending number, at most limit (0: PageMax)
// unless the last number is shared by a marker and an entry.
//
// Within the snapshot it reads the entries of the mount numbered after the
// cursor, and the storage's markers numbered after it, each at most
// limit+1. What either read could not see past bounds the page, so the
// page's cursor is never beyond a number the page may have missed.
//
// A page that ends before the head also carries the folders above its
// entries that the client would only be told of after it, and the entries
// that moved inside the mount before its end and changed again after it
// (foldersAhead).
func (f *Feed) Changes(ctx context.Context, u files.User, mountID, cursorText string, limit int) (ChangesPage, error) {
	limit = clampLimit(limit)
	var page ChangesPage
	err := f.settled(ctx, u, false, func(v *view, q *store.Queries) error {
		m := v.byID[mountID]
		if m == nil {
			return ErrNotFound
		}
		c, ok := f.openCursor(cursorText, mountID)
		if !ok || c.Storage != m.key {
			return ErrCursorInvalid
		}
		page = ChangesPage{Mount: mountID, Storage: m.key, MountsTag: v.Tag, Changes: []Change{}}
		h, err := q.GetHead(ctx, m.key)
		if err != nil {
			return err
		}
		page.Epoch = h.Epoch
		if err := checkCursor(c, h); err != nil {
			return err
		}
		entries, err := q.FeedEntries(ctx, store.FeedEntriesParams{StorageKey: m.key, After: c.Seq, Upto: h.Seq,
			RootPath: m.rootPath, Nested: nonNil(m.nested), Lim: int32(limit + 1)})
		if err != nil {
			return err
		}
		markers, err := q.FeedGone(ctx, store.FeedGoneParams{StorageKey: m.key, After: c.Seq, Upto: h.Seq, Lim: int32(limit + 1)})
		if err != nil {
			return err
		}
		policies, err := policiesOf(ctx, q, m, c.Seq, h.Seq, limit+1)
		if err != nil {
			return err
		}
		// bound: every entry, marker and policy item numbered at or below
		// it was read. Numbers within each list are distinct (one per
		// change, a move's entry and marker sharing one across the two
		// lists; a policy item's is its own), so a cut list still has
		// everything below its last number.
		bound := h.Seq
		if len(entries) > limit {
			bound = min(bound, entries[limit].ChangeSeq-1)
		}
		if len(markers) > limit {
			bound = min(bound, markers[limit].Seq-1)
		}
		if len(policies) > limit {
			bound = min(bound, policies[limit].Seq-1)
		}
		crypt, err := cryptOf(ctx, q, entries)
		if err != nil {
			return err
		}
		gone, stayed, err := goneFor(ctx, q, m, v.roots[m.key], markers)
		if err != nil {
			return err
		}
		upto := bound
		i, j, k := 0, 0, 0
		for {
			// The next change in number order, the marker first on a tie
			// (a policy item never shares its number).
			const (
				takeEntry = iota
				takeMarker
				takePolicy
			)
			var next int64 = -1
			take := takeEntry
			if j < len(markers) && markers[j].Seq <= bound {
				next, take = markers[j].Seq, takeMarker
			}
			if i < len(entries) && entries[i].ChangeSeq <= bound && (next < 0 || entries[i].ChangeSeq < next) {
				next, take = entries[i].ChangeSeq, takeEntry
			}
			if k < len(policies) && policies[k].Seq <= bound && (next < 0 || policies[k].Seq < next) {
				next, take = policies[k].Seq, takePolicy
			}
			if next < 0 {
				break
			}
			if len(page.Changes) >= limit && next > upto {
				// Full: end after the last number taken, never inside one.
				break
			}
			switch take {
			case takeMarker:
				g := markers[j]
				if gone[j] {
					page.Changes = append(page.Changes, Change{Gone: &Gone{ID: EntryID(g.EntryID), Seq: g.Seq, Reason: g.Reason}})
				}
				j++
			case takePolicy:
				p := policies[k]
				k++
				page.Changes = append(page.Changes, Change{Policy: &Policy{Seq: p.Seq, E2EE: p.E2ee}})
			default:
				e := entryOf(entries[i], m.rootID, true, crypt)
				i++
				page.Changes = append(page.Changes, Change{Upsert: &e})
			}
			if len(page.Changes) >= limit && upto == bound {
				upto = next
			}
		}
		page.Cursor = f.sealCursor(cursor{Mount: mountID, Storage: m.key, Epoch: h.Epoch, Seq: upto})
		page.More = upto < h.Seq
		if !page.More {
			return nil
		}
		var moved []store.FsEntry
		for n := range markers[:j] {
			if e, ok := stayed[n]; ok && e.ChangeSeq > upto {
				moved = append(moved, e)
			}
		}
		ahead, err := foldersAhead(ctx, q, m.key, m.rootPath, entries[:i], moved, upto, 0)
		if err != nil {
			return err
		}
		if crypt, err = cryptOf(ctx, q, ahead); err != nil {
			return err
		}
		for _, e := range ahead {
			// As it is now, but numbered with the page's end: every later
			// change of the entry, a marker or its own upsert, counts as
			// newer (docs/sync-api.md 6.3).
			up := entryOf(e, m.rootID, true, crypt)
			up.Seq = upto
			page.Changes = append(page.Changes, Change{Upsert: &up})
		}
		return nil
	})
	return page, err
}

// foldersAhead gives the folders below root and above a page's entries
// that the client has yet to be told of: numbered after upto (a page of
// the feed), with an id after afterID (a page of a listing, which goes by
// id). A folder comes before what is in it. The page carries them too, so
// whatever the client holds after any page, it holds the folders above it.
//
// Without them the client keeps such an entry aside until its folder comes
// in a later page. When a folder further up leaves the mount before that
// page is read, the entry's folder never comes, and the one marker names
// a folder the client cannot connect with the entry: the entry stays with
// the client for good.
//
// It gives the entries in moved too, with the folders above them: those
// whose move inside the mount the page passes, but whose own number is
// after its end because they changed again. The client holds such an entry
// at its old place; if the folder it moved into leaves before the next
// page is read, that folder's marker does not reach it there, the move's
// marker is behind the cursor, and it would stay for good too.
func foldersAhead(ctx context.Context, q *store.Queries, key, root string, entries, moved []store.FsEntry, upto, afterID int64) ([]store.FsEntry, error) {
	seen := map[string]bool{}
	paths := []string{}
	// add takes p and the folders above it, below root.
	add := func(p string) {
		for ; p != root && !seen[p]; p = storage.Parent(p) {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for _, e := range entries {
		if e.Path != root {
			add(storage.Parent(e.Path))
		}
	}
	for _, e := range moved {
		add(e.Path)
	}
	if len(paths) == 0 {
		return nil, nil
	}
	return q.FeedFoldersAhead(ctx, store.FeedFoldersAheadParams{StorageKey: key, Paths: paths, Upto: upto, AfterID: afterID})
}

// policiesOf reads the policy items numbered in (after, upto], at most
// lim, for the person's own home mount; every other mount (a share of the
// same storage among them) carries none (docs/sync-api.md 6.3).
func policiesOf(ctx context.Context, q *store.Queries, m *mountView, after, upto int64, lim int) ([]store.FeedPolicyRow, error) {
	if m.api.Kind != files.MountHome {
		return nil, nil
	}
	return q.FeedPolicy(ctx, store.FeedPolicyParams{StorageKey: m.key, After: after, Upto: upto, Lim: int32(lim)})
}

// nonNil gives sqlc an empty array rather than NULL.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// TreePage answers GET /sync/tree.
type TreePage struct {
	Mount   string `json:"mount"`
	Storage string `json:"storage"`
	Epoch   string `json:"epoch"`
	Root    string `json:"root"`
	// RootSize is the bytes below the root as last counted: advice for
	// asking before a large folder syncs, never a condition (6.4).
	RootSize  int64   `json:"rootSize"`
	Entries   []Entry `json:"entries"`
	Page      *string `json:"page"`
	Cursor    string  `json:"cursor"`
	MountsTag string  `json:"mountsTag"`
}

// Tree lists a mount, or a folder in it (rootID; "" for the mount's
// root), in pages of at most limit entries in id order (docs/sync-api.md
// 6.4). pageText continues a listing ("" starts one). Every page carries
// the cursor read with the first: the entries of all pages, then the feed
// from that cursor, give exactly the subtree (F6), because anything that
// changed, came or went while the pages were read has a number above it.
// A page that is not the last also carries the folders above its entries
// that come in later pages (foldersAhead).
func (f *Feed) Tree(ctx context.Context, u files.User, mountID, rootID, pageText string, limit int) (TreePage, error) {
	limit = clampLimit(limit)
	var page TreePage
	err := f.settled(ctx, u, false, func(v *view, q *store.Queries) error {
		m := v.byID[mountID]
		if m == nil {
			return ErrNotFound
		}
		root := m.rootID
		if rootID != "" {
			id, ok := ParseEntryID(rootID)
			if !ok {
				return ErrNotFound
			}
			root = id
		}
		var tok pageToken
		if pageText != "" {
			var ok bool
			if tok, ok = f.openPage(pageText, mountID, time.Now()); !ok || tok.Root != root || tok.Storage != m.key {
				return ErrPageInvalid
			}
		}
		page = TreePage{Mount: mountID, Storage: m.key, Root: EntryID(root), MountsTag: v.Tag, Entries: []Entry{}}
		h, err := q.GetHead(ctx, m.key)
		if err != nil {
			return err
		}
		if pageText == "" {
			tok = pageToken{Mount: mountID, Root: root, Storage: m.key, Epoch: h.Epoch, Cursor: h.Seq}
		} else if tok.Epoch != h.Epoch {
			// Restored between two pages: the listing starts again.
			return ErrPageInvalid
		}
		re, err := q.GetEntryByID(ctx, root)
		if db.NotFound(err) || (err == nil && (re.StorageKey != m.key || !m.holds(re.Path))) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !re.IsDir && (rootID != "" || m.rootDir) {
			return ErrNotFolder
		}
		page.RootSize = re.Size
		nested := []string{}
		for _, n := range m.nested {
			if within(n, re.Path) && n != re.Path {
				nested = append(nested, n)
			}
		}
		rows, err := q.TreeEntries(ctx, store.TreeEntriesParams{StorageKey: m.key, AfterID: tok.After, RootPath: re.Path,
			Nested: nested, Lim: int32(limit)})
		if err != nil {
			return err
		}
		more, last := len(rows) == limit, int64(0)
		if more {
			last = rows[len(rows)-1].ID
			ahead, err := foldersAhead(ctx, q, m.key, re.Path, rows, nil, -1, last)
			if err != nil {
				return err
			}
			rows = append(rows, ahead...)
		}
		crypt, err := cryptOf(ctx, q, rows)
		if err != nil {
			return err
		}
		for _, e := range rows {
			page.Entries = append(page.Entries, entryOf(e, m.rootID, false, crypt))
		}
		page.Epoch = tok.Epoch
		page.Cursor = f.sealCursor(cursor{Mount: mountID, Storage: m.key, Epoch: tok.Epoch, Seq: tok.Cursor})
		if more {
			next := tok
			next.After, next.Issued = last, time.Now().Unix()
			s := f.sealPage(next)
			page.Page = &s
		}
		return nil
	})
	return page, err
}

// Located is one entry and the mount it is in for a person.
type Located struct {
	Mount string `json:"mount"`
	Entry Entry  `json:"entry"`
}

// Locate finds an entry by id among a person's mounts (GET
// /sync/files/{id}, without the lock, which the HTTP layer adds). An entry
// that does not exist, is in the trash, or that the person cannot see is
// ErrNotFound alike.
func (f *Feed) Locate(ctx context.Context, u files.User, id string) (Located, error) {
	n, ok := ParseEntryID(id)
	if !ok {
		return Located{}, ErrNotFound
	}
	var out Located
	err := f.settled(ctx, u, false, func(v *view, q *store.Queries) error {
		e, err := q.GetEntryByID(ctx, n)
		if db.NotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// The mount whose root is nearest above it: the deepest root path.
		var best *mountView
		for _, m := range v.byID {
			if m.key == e.StorageKey && m.holds(e.Path) && (best == nil || len(m.rootPath) > len(best.rootPath)) {
				best = m
			}
		}
		if best == nil {
			return ErrNotFound
		}
		crypt, err := cryptOf(ctx, q, []store.FsEntry{e})
		if err != nil {
			return err
		}
		out = Located{Mount: best.api.ID, Entry: entryOf(e, best.rootID, false, crypt)}
		return nil
	})
	return out, err
}
