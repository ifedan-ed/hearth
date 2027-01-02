package office

import (
	"context"
	"net/netip"
	"net/url"
	"slices"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/shares"
)

// Request is what Authorize needs from a WOPI request.
type Request struct {
	FileID int64
	Token  string
	// IP is the caller's address (the engine's server).
	IP netip.Addr
	// RequestURI is the path and query exactly as sent, for the proof.
	RequestURI string
	// The proof headers: X-WOPI-Proof, X-WOPI-ProofOld, X-WOPI-TimeStamp.
	Proof, ProofOld, Stamp string
	// Saving: the request saves the open document, or renews or releases
	// its lock: all an ended token (ended.go) is still good for.
	Saving bool
}

// Access is a WOPI request that passed Authorize: who it acts for, the
// file as they see it, and what they may do now.
type Access struct {
	Grant Grant
	Token string
	// User is the files user: the person, or a link's scoped visitor.
	User files.User
	// Person is the signed-in person; nil for a link's visitor.
	Person *store.User
	// Link is the public link the document was opened through, if any.
	Link *shares.Link
	// Node is the file as User sees it (its path in their tree).
	Node files.Node
	// CanWrite: the token was made for editing and the person may still
	// change the file.
	CanWrite bool
	// Late: the token's access ended longer ago than lastSaves (ended.go):
	// nothing new is saved with it.
	Late     bool
	Settings OfficeSettings
}

var (
	errNotAllowedHere = fault.New(403, "wopi_address", "Requests from this address are refused")
	errProof          = fault.New(500, "wopi_proof", "The request's proof signature does not verify")
	errGone           = fault.New(404, "not_found", "The file is gone or no longer shared with you")
)

// Authorize is the one access check of every WOPI request, in order: the
// signed token for this file; the caller's address against the allow
// list; the engine's proof signature when its discovery carries a key;
// and the person's access to the file as it is now (an account disabled,
// a share or link removed, or a file moved out of reach ends it here).
func (s *Service) Authorize(ctx context.Context, r Request) (*Access, error) {
	g, err := s.grantOf(ctx, r.Token, r.FileID)
	if err != nil {
		return nil, err
	}
	set, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	if !allowed(set.WOPIAllow, r.IP) {
		return nil, errNotAllowedHere
	}
	if err := s.checkSigned(ctx, set, r, g.EndedAt != 0); err != nil {
		return nil, err
	}
	late := false
	if g.EndedAt != 0 {
		if !r.Saving {
			return nil, errGone
		}
		late = s.now().Sub(time.UnixMilli(g.EndedAt)) > lastSaves
		g = Grant{FileID: g.FileID, UserID: g.For, Name: g.Name, Write: true, EndedAt: g.EndedAt}
	}
	a, err := s.reach(ctx, set, g)
	if err != nil {
		return nil, err
	}
	a.Token, a.Late = r.Token, late
	return a, nil
}

// reach is what a grant's person may do with its file now; a refusal
// (fault) when they may no longer open it.
func (s *Service) reach(ctx context.Context, set OfficeSettings, g Grant) (*Access, error) {
	a := &Access{Grant: g, Settings: set}
	switch {
	case g.UserID != 0:
		row, err := s.q.GetUser(ctx, g.UserID)
		if err != nil && !db.NotFound(err) {
			return nil, err
		}
		// For the last save after an access ended the person is only the
		// name it is kept in: the owner, when theirs is the account disabled.
		if err != nil || row.DisabledAt != nil && g.EndedAt == 0 {
			return nil, errToken
		}
		a.Person = &row
		a.User = files.User{ID: row.ID, Username: row.Username, Guest: row.Kind == "guest"}
		if ok, err := s.mayUse(ctx, set, row.ID); err != nil || !ok {
			if err == nil {
				err = ErrNotAllowed
			}
			return nil, err
		}
	case g.ShareID != 0:
		l, err := s.shares.OpenByID(ctx, g.ShareID, g.Pass)
		if err != nil {
			if _, refused := fault.As(err); !refused {
				return nil, err
			}
			return nil, errGone
		}
		if ok, err := s.mayUse(ctx, set, l.Share.OwnerID); err != nil || !ok {
			if err == nil {
				err = ErrNotAllowed
			}
			return nil, err
		}
		a.Link, a.User = l, l.User
	default:
		return nil, errToken
	}
	if g.Approved {
		var err error
		if a.Node, err = s.approvedNode(ctx, a.User, g.FileID); err != nil {
			return nil, errGone
		}
		return a, nil
	}
	nodes, err := s.files.ByIDs(ctx, a.User, []int64{g.FileID})
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 || nodes[0].IsDir {
		return nil, errGone
	}
	a.Node = nodes[0]
	if a.Link != nil && a.Node.Path == "/" {
		// A link to one file: the file is the link's root, which has no
		// name of its own in the visitor's tree.
		a.Node.Name = a.Link.Root.Name
	}
	a.CanWrite = g.Write && a.Node.Perm.Has(files.PermUpdate)
	return a, nil
}

// allowed checks an address against the allow list (empty: any).
func allowed(list []string, ip netip.Addr) bool {
	if len(list) == 0 {
		return true
	}
	ip = ip.Unmap()
	for _, a := range list {
		if p, err := allowPrefix(a); err == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}

// checkSigned verifies the proof of a request when the engine's discovery
// has a key. A failure reads discovery again once (the engine may have new
// keys after a restart) before refusing. must: refused without a key too
// (an ended token, which the person's browser has, is the engine's alone).
func (s *Service) checkSigned(ctx context.Context, set OfficeSettings, r Request, must bool) error {
	d, err := s.discovery(ctx, set)
	if err != nil {
		return ErrUnavailable
	}
	if d.proof.current == nil {
		if must {
			return errGone
		}
		return nil
	}
	full := wopiOrigin(set.WOPIURL) + r.RequestURI
	if checkProof(d.proof, r.Token, full, r.Stamp, r.Proof, r.ProofOld, s.now()) {
		return nil
	}
	if d2, again := s.refetch(ctx, set); again && checkProof(d2.proof, r.Token, full, r.Stamp, r.Proof, r.ProofOld, s.now()) {
		return nil
	}
	s.log.WarnContext(ctx, "office: a WOPI request's proof did not verify", "file", r.FileID)
	return errProof
}

// wopiOrigin is the scheme and host of Hearth's address for the engine:
// the engine signs the address it requested, which is that origin plus
// the path and query Hearth received.
func wopiOrigin(v string) string {
	u, err := url.Parse(v)
	if err != nil {
		return v
	}
	return u.Scheme + "://" + u.Host
}

// mayUse says whether a person may use Office: everyone, or the members
// of the admins' groups.
func (s *Service) mayUse(ctx context.Context, set OfficeSettings, userID int64) (bool, error) {
	if len(set.GroupIDs) == 0 {
		return true, nil
	}
	gs, err := s.q.GroupsOfUser(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, g := range gs {
		if slices.Contains(set.GroupIDs, g.ID) {
			return true, nil
		}
	}
	return false, nil
}

// inGroups says whether a person belongs to any of ids.
func (s *Service) inGroups(ctx context.Context, userID int64, ids []int64) (bool, error) {
	if userID == 0 || len(ids) == 0 {
		return false, nil
	}
	gs, err := s.q.GroupsOfUser(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, g := range gs {
		if slices.Contains(ids, g.ID) {
			return true, nil
		}
	}
	return false, nil
}
