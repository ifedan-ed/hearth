package files

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/quota"
	"hearth/internal/storage"
)

// mount is one part of a person's tree: where it appears (point, "" for
// the home that is the root), which storage it shows (key, backend) from
// which folder of it (root), and with what permissions.
type mount struct {
	point   string // "" (the root) or "Photos", "Team/Shared bits": no leading slash
	key     string
	backend storage.Backend
	root    string // the folder (or file) of the storage it shows
	perm    Perm
	kind    string
	// versioned: on the primary store, so it has versions and trash.
	versioned bool
	shareID   int64
	// otherShares are the further shares of the same item (standing.go,
	// Reaching): they hold no place of their own.
	otherShares []int64
	// remoteID is the remote_shares id of a share from another server.
	remoteID int64
	// itemID is the shared entry of a share (root is where it was when
	// the table was built; the id is what it is).
	itemID int64
	// owner is shown as a file's owner (a share's owner's display name, a
	// remote share's owner); ownerKey and ownerName are the sync API's
	// `owner` and `ownerName` (docs/sync-api.md section 4, R35): a key for
	// whose quota writes here count against, compared only, and what is
	// shown for it.
	owner     string
	ownerKey  string
	ownerName string
	// quotaKey names whose quota a write counts against ("user:5", or a
	// library's storage key)
	// and limit is it (-1: none).
	quotaKey string
	limit    int64
	// space and spaceSlug: a library's space, its title and address (the
	// refusal to delete the mount's top points there; delete.go).
	space, spaceSlug string
	// pending: a share that reaches the person but is not in their files
	// (not added, docs/plans/sharing-and-sites.md "Found before it is
	// added"): reachable at PendingPoint, never listed in a folder or
	// given to a sync client.
	pending bool
	// sawTrash: in a copy for looking back, where nobody may delete, that
	// one could that night, and so saw its trash (trashMounts).
	sawTrash bool
}

// PendingRoot is the top of the places of shares not added to one's files
// ("/:shared/<share id>/<name>"). Nobody can make a name ":shared"
// (ValidName), so nothing of one's own is ever under it.
const PendingRoot = ":shared"

// PendingPoint is where share id's item (named name) is reached before it
// is added to one's files.
func PendingPoint(shareID int64, name string) string {
	return PendingRoot + "/" + strconv.FormatInt(shareID, 10) + "/" + name
}

// IsPending says whether a user path is under PendingRoot.
func IsPending(p string) bool {
	t := strings.Trim(p, "/")
	return t == PendingRoot || strings.HasPrefix(t, PendingRoot+"/")
}

// storage keys
func homeKey(uid int64) string    { return "home:" + strconv.FormatInt(uid, 10) }
func extKey(id int64) string      { return "ext:" + strconv.FormatInt(id, 10) }
func remoteKey(id int64) string   { return "remote:" + strconv.FormatInt(id, 10) }
func homePrefix(uid int64) string { return "users/" + strconv.FormatInt(uid, 10) + "/files" }

// teamPrefix is where a "tf:" storage lives: once a team folder's, now a
// space's library kept on it (sharing step S5 moved no file).
func teamPrefix(id int64) string { return "teamfolders/" + strconv.FormatInt(id, 10) + "/files" }

// backendFor opens the storage behind a key ("home:5", "tf:3", "ext:7").
func (s *Service) backendFor(ctx context.Context, key string) (storage.Backend, bool, error) {
	kind, idText, ok := strings.Cut(key, ":")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || err != nil {
		return nil, false, fmt.Errorf("files: bad storage key %q", key)
	}
	switch kind {
	case "home":
		return storage.NewSub(s.primary, homePrefix(id)), true, nil
	case "tf":
		return storage.NewSub(s.primary, teamPrefix(id)), true, nil
	case "lib":
		return storage.NewSub(s.primary, libraryPrefix(id)), true, nil
	case "ext":
		b, err := s.externalBackend(ctx, id)
		return b, false, err
	case "remote":
		if s.remote == nil {
			return nil, false, ErrNotFound
		}
		b, err := s.remote(ctx, id)
		return b, false, err
	}
	return nil, false, fmt.Errorf("files: unknown storage %q", key)
}

// extRow is an external mount's row as its opened backend was made from
// it, and when it was last looked at.
type extRow struct {
	row store.ExternalMount
	at  time.Time
}

// externalBackend opens (once) the backend of an external mount, and
// opens it anew when the mount's settings have changed: the process that
// changed them says so at once (ForgetExternal), every other one (the web
// and the jobs run apart) sees it here within mountTTL.
func (s *Service) externalBackend(ctx context.Context, id int64) (storage.Backend, error) {
	s.extMu.Lock()
	b, ok := s.extBackends[id]
	was := s.extRows[id]
	s.extMu.Unlock()
	if ok && time.Since(was.at) < mountTTL {
		return b, nil
	}
	if s.external == nil {
		return nil, fault404()
	}
	row, err := store.New(s.pool).GetExternalMount(ctx, id)
	if err != nil {
		return nil, err
	}
	if ok {
		if row.ReadOnly == was.row.ReadOnly && bytes.Equal(row.Params, was.row.Params) && bytes.Equal(row.SecretEnc, was.row.SecretEnc) {
			s.extMu.Lock()
			if _, kept := s.extBackends[id]; kept {
				s.extRows[id] = extRow{row: row, at: time.Now()}
			}
			s.extMu.Unlock()
			return b, nil
		}
		s.ForgetExternal(id)
	}
	params := map[string]string{}
	_ = json.Unmarshal(row.Params, &params)
	b, err = s.external(ctx, ExternalMount{ID: row.ID, Kind: row.Kind, Params: params, Secret: row.SecretEnc, ReadOnly: row.ReadOnly})
	if err != nil {
		return nil, err
	}
	s.extMu.Lock()
	s.extBackends[id], s.extRows[id] = b, extRow{row: row, at: time.Now()}
	s.extMu.Unlock()
	return b, nil
}

func fault404() error { return ErrNotFound }

// ForgetExternal drops an opened external backend after its mount changed.
// It is closed an hour later: a download or copy running on it goes on.
func (s *Service) ForgetExternal(id int64) {
	s.extMu.Lock()
	b, ok := s.extBackends[id]
	delete(s.extBackends, id)
	delete(s.extRows, id)
	s.extMu.Unlock()
	if ok {
		time.AfterFunc(time.Hour, func() { _ = storage.Close(b) })
	}
}

// Invalidate drops the cached mount tables of these people (after a share,
// team folder or mount change), or of everyone with none given.
func (s *Service) Invalidate(userIDs ...int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(userIDs) == 0 {
		s.mounts = map[int64]cachedMounts{}
		return
	}
	for _, id := range userIDs {
		delete(s.mounts, id)
	}
}

// mountsOf is a person's mount table, longest point first, so the first
// match of a path is the right mount.
func (s *Service) mountsOf(ctx context.Context, u User) ([]*mount, error) {
	list, err := s.allMountsOf(ctx, u)
	if err != nil || !fromMount(ctx) {
		return list, err
	}
	return nearOnly(list), nil
}

// fromMountKey marks a request made by a Hearth's own external storage
// client (FromMount).
type fromMountKey struct{}

// FromMount marks ctx as a request made by external storage on a Hearth
// (internal/storage/webdav sends its MountHeader): for it, a person's
// files are their storage on this server only, without the folders of
// external storage or of another server's shares. A mount of this same
// Hearth can then never reach a mount again: a write through it holds
// only this server's storage (section.Set.Remote), and a mount that
// points at itself, directly or round a loop, finds nothing instead of
// calling itself until every hold waits.
func FromMount(ctx context.Context) context.Context {
	return context.WithValue(ctx, fromMountKey{}, true)
}

func fromMount(ctx context.Context) bool { v, _ := ctx.Value(fromMountKey{}).(bool); return v }

// nearOnly is list without the mounts of storage on another server.
func nearOnly(list []*mount) []*mount {
	out := make([]*mount, 0, len(list))
	for _, m := range list {
		if !isFarKey(m.key) {
			out = append(out, m)
		}
	}
	return out
}

// allMountsOf is mountsOf for every request: a person's whole mount table.
func (s *Service) allMountsOf(ctx context.Context, u User) ([]*mount, error) {
	if u.scope != nil {
		return []*mount{u.scope}, nil
	}
	s.mu.Lock()
	c, ok := s.mounts[u.ID]
	s.mu.Unlock()
	// A table made for a guest is not a member's: one who became a member
	// (internal/users) may write in their own files at once.
	if ok && c.guest == u.Guest && time.Since(c.at) < mountTTL {
		return c.list, nil
	}
	// A copy for looking back gives no mount a place it had not that night,
	// and everything in it is there to read only: Files, Notes and whoever
	// else asks what one may do with a file offer no more.
	list, err := s.buildMounts(ctx, u, !s.lookBack)
	if err != nil {
		return nil, err
	}
	if s.lookBack {
		for _, m := range list {
			m.sawTrash = m.perm.Has(PermDelete)
			m.perm &= PermRead
		}
	}
	s.mu.Lock()
	s.mounts[u.ID] = cachedMounts{at: time.Now(), list: list, guest: u.Guest}
	s.mu.Unlock()
	return list, nil
}

// buildMounts reads a person's mount table from the database. Every mount
// but home sits where its place is recorded (share_mounts, remote_shares,
// mount_points). With placing, a mount not placed yet (just arrived), or
// found on a name a home entry holds (made before changelog (o)), is
// placed now under the first free numbered name (placeMount), and the
// places of libraries and storages the person no longer has are
// dropped. Without placing (inside a hold, where no hold may start) such a
// mount is left out: it holds no name yet.
func (s *Service) buildMounts(ctx context.Context, u User, placing bool) ([]*mount, error) {
	q := store.New(s.pool)
	limit := int64(-1)
	me, err := q.GetUser(ctx, u.ID)
	switch {
	case db.NotFound(err):
		// No account row (an account deleted while its request ran): its
		// files are still named by its storage, without a quota.
		me.Username = u.Username
	case err != nil:
		return nil, err
	}
	if err == nil && !u.Guest {
		// The effective quota: own, the largest group's, the default
		// (internal/quota). Held with the mount table (mountTTL), so a
		// changed group or default reaches every process within it.
		eff, err := quota.Of(ctx, q, u.ID)
		if err != nil {
			return nil, err
		}
		limit = eff.Limit
	}
	home := &mount{point: "", key: homeKey(u.ID), backend: storage.NewSub(s.primary, homePrefix(u.ID)), perm: PermAll,
		kind: MountHome, versioned: true, quotaKey: "user:" + strconv.FormatInt(u.ID, 10), limit: limit,
		ownerKey: me.Username, ownerName: displayOr(me.DisplayName, me.Username)}
	if u.Guest {
		// A guest has no files of their own: only what is shared with them.
		home.perm = PermRead
	}
	list := []*mount{home}

	// Every other mount is an arrival: the name it comes with and how its
	// place is saved. Those with a recorded place free among the mounts
	// keep it (placed); the rest are placed below. The reserved top
	// (PendingRoot) is never a place: an old item so named moves on.
	type arrival struct {
		m    *mount
		name string
		save func(ctx context.Context, q *store.Queries, point string) error
		// now reads where the mount is recorded at the moment (placeMount).
		now placedNow
	}
	var placed, unplaced []arrival
	taken := map[string]bool{PendingRoot: true, SpaceRoot: true}
	keep := func(a arrival, recorded string) {
		a.now.known = strings.Trim(recorded, "/")
		if p := strings.Trim(recorded, "/"); p != "" && !taken[strings.ToLower(p)] {
			a.m.point = p
			taken[strings.ToLower(p)] = true
			placed = append(placed, a)
			return
		}
		unplaced = append(unplaced, a)
	}
	points, err := q.MountPointsOfUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	recorded := make(map[string]string, len(points))
	for _, p := range points {
		recorded[p.StorageKey] = p.Path
	}
	have := map[string]bool{}
	savePoint := func(key string) func(context.Context, *store.Queries, string) error {
		return func(ctx context.Context, q *store.Queries, point string) error {
			return q.SetMountPoint(ctx, store.SetMountPointParams{UserID: u.ID, StorageKey: key, Path: point})
		}
	}
	pointNow := func(key string) placedNow {
		return placedNow{read: func(ctx context.Context, q *store.Queries) (string, error) {
			return q.MountPointOf(ctx, store.MountPointOfParams{UserID: u.ID, StorageKey: key})
		}}
	}

	// Other modules' storages (spaces' libraries), where they say so.
	for _, src := range s.mountSources {
		extra, err := src(ctx, u)
		if err != nil {
			return nil, err
		}
		for _, x := range extra {
			b, versioned, err := s.backendFor(ctx, x.Key)
			if err != nil {
				return nil, err
			}
			have[x.Key] = true
			keep(arrival{m: &mount{key: x.Key, backend: b, perm: x.Perm, kind: MountLibrary, versioned: versioned,
				quotaKey: x.Key, limit: x.Limit, ownerKey: x.Key, ownerName: x.Name, space: x.Space, spaceSlug: x.SpaceSlug}, name: mountName(x.Name), save: savePoint(x.Key), now: pointNow(x.Key)}, recorded[x.Key])
		}
	}

	exts, err := q.ExternalMountsOfUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range exts {
		perm := PermAll &^ PermShare
		if e.ReadOnly {
			perm = PermRead
		}
		key := extKey(e.ID)
		have[key] = true
		// The backend is opened on first use, not for every request.
		keep(arrival{m: &mount{key: key, perm: perm, kind: MountExternal, limit: -1, ownerKey: key, ownerName: e.Name},
			name: mountName(e.Name), save: savePoint(key), now: pointNow(key)}, recorded[key])
	}

	if s.remote != nil {
		remotes, err := q.AcceptedRemoteShares(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range remotes {
			id := r.ID
			keep(arrival{m: &mount{key: remoteKey(r.ID), remoteID: r.ID, perm: Perm(r.Permissions) &^ PermShare, kind: MountRemote, owner: r.Owner, limit: -1,
				ownerKey: remoteKey(r.ID), ownerName: r.Owner}, name: mountName(r.Name),
				save: func(ctx context.Context, q *store.Queries, point string) error {
					return q.SetRemoteMountPath(ctx, store.SetRemoteMountPathParams{ID: id, MountPath: point})
				}, now: placedNow{read: func(ctx context.Context, q *store.Queries) (string, error) { return q.RemoteMountOf(ctx, id) }}}, r.MountPath)
		}
	}

	shares, err := s.SharesFor(ctx, q, u.ID)
	if err != nil {
		return nil, err
	}
	var spare []int64 // shares with a place, of an item another share holds
	for _, sh := range shares {
		if sh.Hidden {
			continue
		}
		var others []int64
		for _, o := range sh.Others {
			others = append(others, o.ID)
			if !o.Hidden && o.MountPath != nil {
				spare = append(spare, o.ID)
			}
		}
		// A share's storage is the primary store's (a person's files, a
		// team folder): opening it asks nothing of a far side, so a
		// failure here is Hearth's own and fails the table rather than
		// leaving the share out (R31: absent means gone to a sync client).
		b, versioned, err := s.backendFor(ctx, sh.StorageKey)
		if err != nil {
			return nil, err
		}
		perm := Perm(sh.Permissions)
		if !sh.IsDir {
			perm &^= PermCreate | PermDelete
		}
		if u.Guest {
			// Guests share nothing (shares.ErrGuest), whatever the share says.
			perm &^= PermShare
		}
		owner := displayOr(sh.OwnerDisplay, sh.OwnerName)
		qk := quotaKeyOf(sh.StorageKey, sh.OwnerID)
		// Writes in a share of a person's files count against that
		// person (the storage's owner, never a reshare's maker): their
		// username, as their own home mount says. Anything else (a
		// library's file shared) against its storage.
		ownerKey, ownerName := sh.StorageKey, owner
		if strings.HasPrefix(qk, "user:") && sh.StorageOwnerName != "" {
			ownerKey, ownerName = sh.StorageOwnerName, displayOr(sh.StorageOwnerDisplay, sh.StorageOwnerName)
		} else if qk != "" {
			ownerKey = qk
		}
		m := &mount{key: sh.StorageKey, backend: b, root: sh.ItemPath, perm: perm, kind: MountShare,
			versioned: versioned, shareID: sh.ID, otherShares: others, itemID: sh.FileID, owner: owner, quotaKey: qk, limit: -1,
			ownerKey: ownerKey, ownerName: ownerName}
		// A share not placed yet goes into the person's files when first
		// seen (2026-12-04), under its name or the first
		// free " (2)" beside it. Only a person who chose to add shares by
		// hand (share_prefs) has it wait under Shared until Add to My
		// files (PlaceShare); never a guest (no files of their own to
		// keep it apart from) or a share from before step S6
		// (auto_place). A waiting share is still reachable, apart from
		// the tree, so search, Recent, References and opening by id find
		// it (pending).
		if (sh.MountPath == nil || *sh.MountPath == "") && sh.AddManually && !sh.AutoPlace && !u.Guest {
			m.point, m.pending = PendingPoint(sh.ID, sh.ItemName), true
			list = append(list, m)
			continue
		}
		id := sh.ID
		at := ""
		if sh.MountPath != nil {
			at = *sh.MountPath
		} else if placing {
			// The share that held the item no longer reaches them: this
			// one holds it in the same place.
			if at, err = q.TakeShareMount(ctx, store.TakeShareMountParams{ShareID: sh.ID, UserID: u.ID, FileID: sh.FileID}); err != nil && !db.NotFound(err) {
				return nil, err
			}
		}
		keep(arrival{m: m, name: mountName(sh.ItemName), save: func(ctx context.Context, q *store.Queries, point string) error {
			return q.SetShareMount(ctx, store.SetShareMountParams{ShareID: id, UserID: u.ID, Path: point})
		}, now: placedNow{read: func(ctx context.Context, q *store.Queries) (string, error) {
			return q.ShareMountOf(ctx, store.ShareMountOfParams{ShareID: id, UserID: u.ID})
		}}}, at)
	}

	if placing {
		if len(spare) > 0 {
			// Their places are free for others to take.
			if err := q.ForgetShareMounts(ctx, store.ForgetShareMountsParams{UserID: u.ID, ShareIds: spare}); err != nil {
				return nil, err
			}
		}
		// A mount on a name a home entry holds gives the name up and is
		// placed again beside it, in the same folder.
		if len(placed) > 0 {
			paths := make([]string, len(placed))
			for i, a := range placed {
				paths[i] = a.m.point
			}
			onEntries, err := q.PathsWithEntries(ctx, store.PathsWithEntriesParams{StorageKey: home.key, Paths: paths})
			if err != nil {
				return nil, err
			}
			if len(onEntries) > 0 {
				shadowing := map[string]bool{}
				for _, p := range onEntries {
					shadowing[p] = true
				}
				kept := placed[:0]
				for _, a := range placed {
					if !shadowing[a.m.point] {
						kept = append(kept, a)
						continue
					}
					delete(taken, strings.ToLower(a.m.point))
					a.name = path.Join(storage.Parent(a.m.point), a.name)
					unplaced = append(unplaced, a)
				}
				placed = kept
			}
		}
		for _, p := range points {
			if !have[p.StorageKey] {
				if err := q.DeleteMountPoint(ctx, store.DeleteMountPointParams{UserID: u.ID, StorageKey: p.StorageKey}); err != nil {
					return nil, err
				}
			}
		}
		for _, a := range unplaced {
			point, err := s.placeMount(ctx, u, storage.Parent(a.name), storage.Name(a.name), true, taken, a.save, a.now)
			if err != nil {
				return nil, err
			}
			a.m.point = point
			placed = append(placed, a)
		}
	}
	for _, a := range placed {
		list = append(list, a.m)
	}
	sortMounts(list)
	return list, nil
}

// sortMounts orders a table for the first match of a path to be the right
// mount (longest point first), with the pending mounts after the placed
// ones and before home: their points never overlap a placed one's, and
// where both show one entry (shared by name and to a group) the placed
// one is found first by seenThrough and mountOfEntry.
func sortMounts(list []*mount) {
	rank := func(m *mount) int {
		switch {
		case m.point == "":
			return 2
		case m.pending:
			return 1
		}
		return 0
	}
	sort.SliceStable(list, func(i, j int) bool {
		if a, b := rank(list[i]), rank(list[j]); a != b {
			return a < b
		}
		return len(list[i].point) > len(list[j].point)
	})
}

// displayOr is a person's display name, or their username without one.
func displayOr(display, username string) string {
	if display == "" {
		return username
	}
	return display
}

// quotaKeyOf names whose quota a storage counts against.
func quotaKeyOf(key string, owner int64) string {
	if strings.HasPrefix(key, "home:") {
		return "user:" + strings.TrimPrefix(key, "home:")
	}
	if strings.HasPrefix(key, "lib:") || strings.HasPrefix(key, "tf:") {
		return key
	}
	return ""
}

// loc is a path resolved to its mount.
type loc struct {
	m     *mount
	inner string // the path inside the storage
	user  string // the user-visible path, "/a/b"
}

// isMountRoot: the path is the top of a mount other than home.
func (l loc) isMountRoot() bool { return l.m.point != "" && strings.Trim(l.user, "/") == l.m.point }

// unseen: the place is inside a tree its user may add to but not look
// into (an upload-only link's visitor): nothing below its top is
// described to them, whether it exists or not, so a guessed name tells
// nothing of other people's uploads. The top itself is the link's own.
func (l loc) unseen() bool {
	return l.m.point == "" && l.m.kind == MountShare && !l.m.perm.Has(PermRead) && l.user != "/"
}

// resolve finds where a user path lives.
func (s *Service) resolve(ctx context.Context, u User, userPath string) (loc, error) {
	m, p, inner, err := s.mountAt(ctx, u, userPath)
	if err != nil {
		return loc{}, err
	}
	if m.backend == nil {
		b, _, err := s.backendFor(ctx, m.key)
		if err != nil {
			return loc{}, err
		}
		// On a copy: m is in the cached table, which other requests read.
		opened := *m
		opened.backend = b
		m = &opened
	}
	return loc{m: m, inner: inner, user: p}, nil
}

// mountAt finds the mount a user path is in, with the path cleaned and its
// place inside the storage, without opening the storage (which, for a far
// side that is down, would fail).
func (s *Service) mountAt(ctx context.Context, u User, userPath string) (m *mount, p, inner string, err error) {
	p, err = CleanUserPath(userPath)
	if err != nil {
		return nil, "", "", err
	}
	rel := strings.TrimPrefix(p, "/")
	if underSpaceRoot(rel) && u.scope == nil {
		// A library outside one's Files, asked for by its own place.
		key, inner, ok := SpacePlace(rel)
		if !ok {
			return nil, "", "", ErrNotFound
		}
		if m, err = s.reached(ctx, u, key); err != nil {
			return nil, "", "", err
		}
		if u.refused(m.key, inner) {
			return nil, "", "", ErrNotFound
		}
		return m, p, inner, nil
	}
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, "", "", err
	}
	for _, m := range ms {
		if m.point != "" && rel != m.point && !strings.HasPrefix(rel, m.point+"/") {
			continue
		}
		if m.point == "" && IsPending(rel) {
			// Under the reserved top but in no share: never one's own
			// files (nothing may be made there).
			return nil, "", "", ErrNotFound
		}
		rest := strings.TrimPrefix(strings.TrimPrefix(rel, m.point), "/")
		inner := m.root
		if rest != "" {
			if inner != "" {
				inner += "/" + rest
			} else {
				inner = rest
			}
		}
		if u.refused(m.key, inner) {
			// Kept from this user (Hiding): not there, as far as they
			// are told.
			return nil, "", "", ErrNotFound
		}
		return m, p, inner, nil
	}
	return nil, "", "", ErrNotFound
}

// userPathOf is where a storage path appears in the tree of mount m.
func userPathOf(m *mount, inner string) string {
	rest := inner
	if m.root != "" {
		rest = strings.TrimPrefix(strings.TrimPrefix(inner, m.root), "/")
	}
	parts := []string{}
	if m.point != "" {
		parts = append(parts, m.point)
	}
	if rest != "" {
		parts = append(parts, rest)
	}
	return "/" + strings.Join(parts, "/")
}

// childMounts are the mounts that appear directly inside user folder p.
func (s *Service) childMounts(ms []*mount, p string) []*mount {
	rel := strings.Trim(p, "/")
	var out []*mount
	for _, m := range ms {
		if m.point == "" || m.pending {
			continue
		}
		parent := path.Dir(m.point)
		if parent == "." {
			parent = ""
		}
		if parent == rel {
			out = append(out, m)
		}
	}
	return out
}

// storageKeys lists every storage a person can see (search, recent,
// trash), with the folder of it each mount shows.
func (s *Service) storageKeys(ctx context.Context, u User) ([]*mount, error) {
	return s.mountsOf(ctx, u)
}

// ScopedUser is a user who sees only one item, at "/": a public link's
// visitor, or a federated server reading a share. Changes they make are
// recorded as by actor (the share's owner, so uploads through a link
// are the owner's). fileID is the shared item; perm what the share allows.
func (s *Service) ScopedUser(ctx context.Context, actor User, fileID int64, perm Perm) (User, Node, error) {
	e, err := store.New(s.pool).GetEntryByID(ctx, fileID)
	if err != nil {
		return User{}, Node{}, ErrNotFound
	}
	b, versioned, err := s.backendFor(ctx, e.StorageKey)
	if err != nil {
		return User{}, Node{}, err
	}
	if _, err := b.Stat(ctx, e.Path); err != nil {
		return User{}, Node{}, mapStorageErr(err)
	}
	if !e.IsDir {
		perm &^= PermCreate | PermDelete
	}
	m := &mount{point: "", key: e.StorageKey, backend: b, root: e.Path, perm: perm, kind: MountShare, versioned: versioned,
		quotaKey: quotaKeyOf(e.StorageKey, actor.ID), limit: -1}
	actor.scope = m
	return actor, node(m, e), nil
}

// MountArea is a part of a person's tree in one storage, as the photo
// timeline reads it: where it appears (Point, a user path), the storage
// and the folder of it shown there (Root, "" for the storage's top), what
// kind of mount it is and its name.
type MountArea struct {
	Point, Key, Root, Kind, Name string
}

// MountsAt gives the areas a user folder shows, as listing does: first
// the folder itself (in the mount that holds it), then every mount placed
// anywhere below it. It reads the mount table only and opens no storage,
// so an external storage that is down or slow costs nothing here.
// Shares not added to one's files are not in it.
func (s *Service) MountsAt(ctx context.Context, u User, userPath string) ([]MountArea, error) {
	m, p, inner, err := s.mountAt(ctx, u, userPath)
	if err != nil {
		return nil, err
	}
	out := []MountArea{{Point: p, Key: m.key, Root: inner, Kind: m.kind, Name: mountLabel(m)}}
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return nil, err
	}
	rel := strings.Trim(p, "/")
	for _, x := range ms {
		if x == m || x.point == "" || x.pending {
			continue
		}
		if rel != "" && !strings.HasPrefix(x.point, rel+"/") {
			continue
		}
		out = append(out, MountArea{Point: "/" + x.point, Key: x.key, Root: x.root, Kind: x.kind, Name: mountLabel(x)})
	}
	return out, nil
}

// mountLabel is what a mount is called where it is placed: the last part
// of its point (the home has none).
func mountLabel(m *mount) string {
	if m.point == "" {
		return ""
	}
	return path.Base(m.point)
}
