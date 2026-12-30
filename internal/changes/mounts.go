package changes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Mount is one part of a person's tree as GET /sync/mounts shows it
// (docs/sync-api.md section 4).
type Mount struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Storage  string `json:"storage"`
	Epoch    string `json:"epoch"`
	Root     string `json:"root"`
	RootType string `json:"rootType"`
	Path     string `json:"path"`
	Perms    int    `json:"perms"`
	// Owner is a key for whoever a write here counts against: equal in
	// two mounts exactly when their writes count against one quota, and
	// the owner a 507 names (R35). A person's username, or the storage's
	// key for a library, external or remote storage. Compared
	// only, never shown.
	Owner string `json:"owner"`
	// OwnerName is for showing: a display name, or the library's,
	// library's or storage's name. May change at any time.
	OwnerName string `json:"ownerName"`
	Trash     bool   `json:"trash"`
	Versions  bool   `json:"versions"`
	Prompt    string `json:"prompt"` // "always", or "ask" where changes arrive only by scanning
	Quota     Quota  `json:"quota"`
}

// Quota is the space of whoever a write in the mount counts against; Total
// null when unlimited or not known.
type Quota struct {
	Used  int64  `json:"used"`
	Total *int64 `json:"total"`
}

// Mounts is a person's mounts and their tag.
type Mounts struct {
	// Tag changes whenever anything in Mounts other than a quota changes
	// (a mount appears, goes, moves, changes rights, epoch or prompt).
	Tag    string  `json:"mountsTag"`
	Mounts []Mount `json:"mounts"`
}

// view is a person's mounts as the feed reads them: the API's mounts, and
// for each the storage paths and ids that decide which entries are its.
type view struct {
	Mounts
	// user is whose mounts these are (settle reads their shares again).
	user files.User
	byID map[string]*mountView
	// roots: per storage, the root entry ids of all the person's mounts in
	// it (an entry belongs to the mount whose root is nearest above it).
	roots map[string]map[int64]bool
}

type mountView struct {
	api      Mount
	key      string
	rootID   int64
	rootPath string
	rootDir  bool
	// nested: the root paths of the person's other mounts strictly inside
	// this one's (an overlapping share): their subtrees are theirs.
	nested []string
}

// The mount kinds whose changes Hearth learns of only by scanning the far
// side: a client asks before syncing them (docs/sync-api.md section 4).
var askKinds = map[string]bool{files.MountExternal: true, files.MountRemote: true}

// view reads a person's mounts, making each storage's head row if it has
// none yet. The epochs, the roots' paths and the tag are only those of a
// settled view (settle.go): a view is always settled before it is used.
// quota says whether the quotas are read too (only the mounts answer
// shows them).
func (f *Feed) view(ctx context.Context, u files.User, quota bool) (*view, error) {
	sms, err := f.d.Files.SyncMounts(ctx, u, quota)
	if err != nil {
		return nil, err
	}
	q := store.New(f.d.Pool)
	seen := map[string]bool{}
	for _, m := range sms {
		if !seen[m.Key] {
			seen[m.Key] = true
			if err := q.EnsureHead(ctx, m.Key); err != nil {
				return nil, err
			}
		}
	}
	v := &view{user: u, byID: map[string]*mountView{}, roots: map[string]map[int64]bool{}}
	for _, m := range sms {
		rootType := "folder"
		if !m.RootIsDir {
			rootType = "file"
		}
		prompt := "always"
		if askKinds[m.Kind] {
			prompt = "ask"
		}
		api := Mount{ID: m.ID, Kind: m.Kind, Storage: m.Key, Root: EntryID(m.RootID), RootType: rootType,
			Path: m.Point, Perms: int(m.Perm), Owner: m.Owner, OwnerName: m.OwnerName, Trash: m.Trash, Versions: m.Versions, Prompt: prompt,
			Quota: Quota{Used: max(m.QuotaUsed, 0)}}
		if m.QuotaTotal >= 0 {
			t := m.QuotaTotal
			api.Quota.Total = &t
		}
		v.Mounts.Mounts = append(v.Mounts.Mounts, api)
		v.byID[m.ID] = &mountView{api: api, key: m.Key, rootID: m.RootID, rootPath: m.RootPath, rootDir: m.RootIsDir}
		if v.roots[m.Key] == nil {
			v.roots[m.Key] = map[int64]bool{}
		}
		v.roots[m.Key][m.RootID] = true
	}
	for _, a := range v.byID {
		for _, b := range v.byID {
			if a != b && a.key == b.key && b.rootPath != a.rootPath && within(b.rootPath, a.rootPath) {
				a.nested = append(a.nested, b.rootPath)
			}
		}
		sort.Strings(a.nested)
	}
	sort.Slice(v.Mounts.Mounts, func(i, j int) bool { return v.Mounts.Mounts[i].ID < v.Mounts.Mounts[j].ID })
	v.Tag = tagOf(v.Mounts.Mounts)
	return v, nil
}

// Mounts lists a person's mounts (GET /sync/mounts).
func (f *Feed) Mounts(ctx context.Context, u files.User) (Mounts, error) {
	var out Mounts
	err := f.settled(ctx, u, true, func(v *view, _ *store.Queries) error {
		out = v.Mounts
		return nil
	})
	return out, err
}

// MountsTag is the person's mounts' tag alone (the event stream's
// `mounts` event: it is sent when this changes).
func (f *Feed) MountsTag(ctx context.Context, u files.User) (string, error) {
	var tag string
	err := f.settled(ctx, u, false, func(v *view, _ *store.Queries) error {
		tag = v.Tag
		return nil
	})
	return tag, err
}

// tagOf is the mounts' tag: a digest of everything in them but the quota.
// Derived from the answer itself rather than kept as a counter bumped by
// every change of shares, libraries and mounts, so no such change can
// ever forget to change it.
func tagOf(ms []Mount) string {
	h := sha256.New()
	for _, m := range ms {
		m.Quota = Quota{}
		b, _ := json.Marshal(m)
		h.Write(b)
		h.Write([]byte{0})
	}
	return "m_" + hex.EncodeToString(h.Sum(nil)[:8])
}

// within: storage path p is base or below it.
func within(p, base string) bool {
	return base == "" || p == base || strings.HasPrefix(p, base+"/")
}

// holds says whether the entry at storage path p belongs to mount m: at or
// below its root, and not strictly inside another of the person's mounts
// nested in it (that mount's root itself belongs to both: to the outer
// one as an empty folder the client does not sync into).
func (m *mountView) holds(p string) bool {
	if !within(p, m.rootPath) {
		return false
	}
	for _, n := range m.nested {
		if strings.HasPrefix(p, n+"/") {
			return false
		}
	}
	return true
}

// inMount says whether an entry whose chain (itself, then the folders
// above, nearest first) is chain was in the mount with root entry root,
// among a person's mount roots of that storage: it is the root, or the
// nearest root strictly above it is root. The id-chain twin of holds, for
// markers, whose entries may no longer be where they were.
func inMount(chain []int64, root int64, roots map[int64]bool) bool {
	if len(chain) == 0 {
		return false
	}
	if chain[0] == root {
		return true
	}
	for _, id := range chain[1:] {
		if roots[id] {
			return id == root
		}
	}
	return false
}

// goneFor decides which of a storage's markers the mount m delivers as
// "gone" (docs/sync-api.md 6.3): those whose entry was in the mount just
// before the change and not just after it, decided from the chains taken
// when the change was made; and also those of a move inside the mount
// whose entry is no longer in the mount now. The second kind closes a gap
// the first leaves: a file moved into a folder of the mount and then
// taken out of the mount with that folder (trashed, moved away) before
// the client read the feed. The folder's own marker removes what the
// client holds below the folder, but the client still holds the file
// where it was before the move, and no other change of the file is left
// to tell it. It reads the present rows of those entries in the page's
// snapshot.
//
// stayed is the present row of each entry, by marker, that moved inside
// the mount and is still in it: a page that ends before the entry's own
// number tells the client of it all the same (Changes).
func goneFor(ctx context.Context, q *store.Queries, m *mountView, roots map[int64]bool, markers []store.FsGone) (out map[int]bool, stayed map[int]store.FsEntry, err error) {
	out, stayed = map[int]bool{}, map[int]store.FsEntry{}
	var inside []int64
	for i, g := range markers {
		if !inMount(g.BeforeChain, m.rootID, roots) {
			continue
		}
		if !inMount(g.AfterChain, m.rootID, roots) {
			out[i] = true
			continue
		}
		inside = append(inside, g.EntryID)
	}
	if len(inside) == 0 {
		return out, stayed, nil
	}
	rows, err := q.EntriesByIDs(ctx, inside)
	if err != nil {
		return nil, nil, err
	}
	here := make(map[int64]store.FsEntry, len(rows))
	for _, e := range rows {
		if e.StorageKey == m.key && m.holds(e.Path) {
			here[e.ID] = e
		}
	}
	for i, g := range markers {
		if out[i] || !inMount(g.BeforeChain, m.rootID, roots) {
			continue
		}
		if e, ok := here[g.EntryID]; ok {
			stayed[i] = e
		} else {
			out[i] = true
		}
	}
	return out, stayed, nil
}
