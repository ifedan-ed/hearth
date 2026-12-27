package shares

import (
	"context"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Who reaches a file or folder, and why (docs/plans/sharing-and-sites.md,
// section 3, "Inheritance"): the owner, the shares of the item itself,
// the shares of every folder above it in the same storage, and, in a
// space's library, the people, groups and teams the space (or the
// library, when restricted) is open to. Access only flows down and is only
// added to, so this list is the whole answer; the details pane's Sharing
// section shows it with the reason on each row.

// Roles, as the share dialog names them (Can view, Can edit). The five
// single rights stay how internal/files enforces them; a share with an
// odd mix of them reads "custom" until someone picks a role.
const (
	RoleOwner  = "owner"
	RoleView   = "view"
	RoleEdit   = "edit"
	RoleManage = "manage" // a space's managers (internal/acl's full control)
	RoleCustom = "custom"
	RoleUpload = "upload" // a link or mail share that only takes uploads
)

// Reasons a row has access.
const (
	ReasonOwner     = "owner"     // whose files these are
	ReasonShared    = "shared"    // a share of this item
	ReasonInherited = "inherited" // a share of a folder above it (Via)
	ReasonSpace     = "space"     // a space's (or its library's) access list (Via)
)

// StorageAccess answers who reaches a storage that is not a person's own
// files: Spaces registers it for its libraries ("lib:", "tf:"), so the
// access list needs no knowledge of spaces. ok is false for a storage it
// does not know.
type StorageAccess interface {
	StorageAccess(ctx context.Context, key string) (rows []Access, ok bool, err error)
}

// SetStorageAccess registers the answer for libraries' storages. Set once
// at start-up (internal/app), before serving.
func (s *Service) SetStorageAccess(sa StorageAccess) { s.storages = sa }

// Access is one row of the list.
type Access struct {
	// Kind of who: owner (a person), user, group, team, team_admins (a
	// team's owners and admins), everyone (every account but guests),
	// link, email, remote.
	Kind string `json:"kind" enum:"owner,user,group,team,team_admins,everyone,link,email,remote"`
	ID   int64  `json:"id,omitempty"`
	// Name is how to show who; Sub a username or address under it.
	Name  string `json:"name"`
	Sub   string `json:"sub,omitempty"`
	Guest bool   `json:"guest,omitempty"`
	Role  string `json:"role" enum:"owner,view,edit,manage,custom,upload"`
	// Reshare: they may share it on.
	Reshare bool   `json:"reshare,omitempty"`
	Reason  string `json:"reason" enum:"owner,shared,inherited,space"`
	// Via names the folder (inherited) or space the access flows from; By
	// who made the share.
	Via string `json:"via,omitempty"`
	By  string `json:"by,omitempty"`
	// ShareID is the share behind the row (shared and inherited); Mine
	// says the viewer made it and may change it.
	ShareID   int64      `json:"shareId,omitempty"`
	Mine      bool       `json:"mine,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// roleOf names a person's or group's rights on an item.
func roleOf(p files.Perm, isDir bool) string {
	write := files.PermUpdate
	if isDir {
		write |= files.PermCreate | files.PermDelete
	}
	switch p & write {
	case 0:
		return RoleView
	case write:
		return RoleEdit
	}
	return RoleCustom
}

// linkRole names what someone holding a link may do.
func linkRole(p files.Perm, isDir bool) string {
	if p == files.PermCreate {
		return RoleUpload
	}
	if p.Has(files.PermUpdate) {
		return RoleEdit
	}
	return RoleView
}

// ancestors are the folders above an entry's path inside its storage
// ("a/b/c" gives "a" and "a/b"; the storage's root "" is never shared).
func ancestors(p string) []string {
	var out []string
	for i := 0; i < len(p); i++ {
		if p[i] == '/' {
			out = append(out, p[:i])
		}
	}
	return out
}

// AccessList is who reaches the item at path, and why. In one's own files
// it is everyone; inside someone else's share or a space's library, the
// owner (or the space's people, groups and teams), the rows that reach
// the viewer, and the shares the viewer made: what others did with a
// shared folder stays theirs. Links show only to who may manage them.
func (s *Service) AccessList(ctx context.Context, actor files.User, p string) ([]Access, error) {
	n, err := s.files.Stat(ctx, actor, p)
	if err != nil {
		return nil, err
	}
	q := store.New(s.pool)
	e, err := q.GetEntryByID(ctx, n.ID)
	if err != nil {
		return nil, files.ErrNotFound
	}
	out := []Access{}
	kind, idText, _ := strings.Cut(e.StorageKey, ":")
	storageID, _ := strconv.ParseInt(idText, 10, 64)
	switch kind {
	case "home":
		if u, err := q.GetUser(ctx, storageID); err == nil {
			out = append(out, Access{Kind: "owner", ID: u.ID, Name: displayOr(u.DisplayName, u.Username), Sub: u.Username,
				Role: RoleOwner, Reason: ReasonOwner})
		}
	case "lib", "tf":
		if s.storages != nil {
			rows, ok, err := s.storages.StorageAccess(ctx, e.StorageKey)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, rows...)
			}
		}
	}

	above, err := q.SharesAbove(ctx, store.SharesAboveParams{StorageKey: e.StorageKey, Paths: ancestors(e.Path)})
	if err != nil {
		return nil, err
	}
	own, err := q.SharesOfFile(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, r := range above {
		if files.RestsOn(r.StorageKey, r.OwnerID) {
			ids = append(ids, r.ID)
		}
	}
	for _, r := range own {
		if files.RestsOn(r.StorageKey, r.OwnerID) {
			ids = append(ids, r.ID)
		}
	}
	// A share its maker no longer has the access for reaches nobody.
	now, err := s.files.Standing(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	add := func(r store.SharesByOwnerRow, reason, via string) {
		if files.RestsOn(r.StorageKey, r.OwnerID) {
			r.Permissions = int32(now[r.ID])
		}
		if r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now()) || !worth(files.Perm(r.Permissions)) {
			return
		}
		out = append(out, s.accessOf(actor, r, n.IsDir, reason, via))
	}
	for _, r := range above {
		add(store.SharesByOwnerRow(r), ReasonInherited, r.ItemName)
	}
	for _, r := range own {
		add(store.SharesByOwnerRow(r), ReasonShared, "")
	}
	if !n.Foreign {
		return out, nil
	}
	return s.concerning(ctx, actor, out)
}

// accessOf is a share as a row of the list.
func (s *Service) accessOf(actor files.User, r store.SharesByOwnerRow, isDir bool, reason, via string) Access {
	sh := s.view(actor, r)
	a := Access{Kind: sh.Type, ID: sh.WithID, Name: sh.WithName, Guest: sh.WithGuest, Reason: reason, Via: via,
		By: sh.OwnerName, ShareID: sh.ID, Mine: sh.Mine, ExpiresAt: sh.ExpiresAt, Reshare: sh.Permissions.Has(files.PermShare)}
	if sh.Type == TypeUser && sh.With != sh.WithName {
		a.Sub = sh.With
	}
	switch sh.Type {
	case TypeLink, TypeEmail:
		a.Role = linkRole(sh.Permissions, isDir)
		if sh.Type == TypeLink {
			a.Name = sh.Label
		}
	default:
		a.Role = roleOf(sh.Permissions, isDir)
	}
	return a
}

// concerning keeps, for a viewer inside someone else's files, the rows
// that do not come from the owner's sharing: the owner and the space's
// rows, the rows that reach the viewer, and what the viewer shared.
func (s *Service) concerning(ctx context.Context, actor files.User, list []Access) ([]Access, error) {
	member, err := store.New(s.pool).MembershipsOf(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, m := range member {
		in[m.Kind+":"+strconv.FormatInt(m.ID, 10)] = true
	}
	out := list[:0]
	for _, a := range list {
		switch {
		case a.Reason == ReasonOwner || a.Reason == ReasonSpace, a.Mine,
			a.Kind == TypeUser && a.ID == actor.ID,
			(a.Kind == TypeGroup || a.Kind == TypeTeam) && in[a.Kind+":"+strconv.FormatInt(a.ID, 10)]:
			out = append(out, a)
		}
	}
	return out, nil
}

// displayOr is a display name, or the username without one.
func displayOr(display, username string) string {
	if display == "" {
		return username
	}
	return display
}
