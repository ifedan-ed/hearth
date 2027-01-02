package files

import (
	"context"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/orgpolicy"
)

// The organisation's encryption policy for new folders (docs/plans/
// organisations.md, O4; internal/orgpolicy). Under "required" a folder a
// person makes at the top of their own files must be end to end: the
// person-facing doors (the web's New folder, WebDAV's MKCOL, the sync
// API) make folders through MkdirPerson and MkdirInPerson, which refuse a
// plain one there. Hearth's own modules (Notes, Photos, mail
// attachments) make their folders through Mkdir and are not held to it:
// those folders are theirs, and nothing of a person's goes in them
// without that person.
//
// An end-to-end folder is marked at birth (mode e2ee, no metadata yet),
// in the same hold that makes it: no plain file can be written into it
// from that moment (only the browser's 32-digit names are), and its
// first metadata, signed by its owner, comes next from the browser
// (SetEncryption; until then E2EEMetadata says ErrCryptUnset). So no
// window exists in which the folder is plain.
//
// Under "default" the web's switch starts on and the person may turn it
// off: nothing to refuse. The policy applies to new folders only; what
// is there stays as its owner chose, and is never encrypted behind their
// back.

// Refusals of the encryption policy.
var (
	ErrE2EERequired = fault.New(403, "e2ee_required", "Your organisation requires new folders here to be end-to-end encrypted")
	ErrCryptUnset   = fault.Conflict("crypt_unset", "Turn on end-to-end encryption to use this folder")
)

// SetFolderRule wires in the encryption policy (internal/app, from
// orgpolicy). Called at start-up only.
func (s *Service) SetFolderRule(f func(ctx context.Context, userID int64) (string, error)) {
	s.folderRule = f
}

// MkdirPerson is Mkdir from a person's own request: the encryption
// policy applies, and e2ee makes the folder end to end at birth.
func (s *Service) MkdirPerson(ctx context.Context, u User, p string, e2ee bool) (Done, error) {
	return s.mkdirOpt(ctx, u, p, 0, mkdirOpt{person: true, e2ee: e2ee})
}

// MkdirPersonLocked is MkdirPerson for a request that holds WebDAV locks.
func (s *Service) MkdirPersonLocked(ctx context.Context, u User, p string, lockTokens []string) (Done, error) {
	return s.mkdirOpt(ctx, u, p, 0, mkdirOpt{person: true, tokens: lockTokens})
}

// MkdirLocked is MkdirPersonLocked for a folder in the place of one that
// was there: the encryption policy is for new folders.
func (s *Service) MkdirLocked(ctx context.Context, u User, p string, lockTokens []string) (Done, error) {
	return s.mkdirOpt(ctx, u, p, 0, mkdirOpt{tokens: lockTokens})
}

// MkdirInPerson is MkdirIn from a person's own request (the sync API):
// the encryption policy applies.
func (s *Service) MkdirInPerson(ctx context.Context, u User, parent int64, name string) (Done, error) {
	var done Done
	err := s.ByID(ctx, u, parent, func(p string) error {
		var err error
		done, err = s.mkdirOpt(ctx, u, p+"/"+name, parent, mkdirOpt{person: true})
		return err
	})
	return done, err
}

// mkdirOpt says who asks for a folder: a person (the policy applies),
// whether it is to be end to end, and the lock tokens the request holds.
type mkdirOpt struct {
	person, e2ee bool
	tokens       []string
}

// topOfHome says whether l is a folder directly at the top of the
// asker's own files.
func topOfHome(l loc) bool {
	return l.m.kind == MountHome && l.m.point == "" && l.m.root == "" && l.inner != "" && !strings.Contains(l.inner, "/")
}

// checkFolderRule refuses a plain folder the policy requires to be end
// to end. One statement, only for a person's folder at the top of their
// files.
func (s *Service) checkFolderRule(ctx context.Context, u User, l loc, opt mkdirOpt) error {
	if !opt.person || opt.e2ee || u.Guest || s.folderRule == nil || !topOfHome(l) {
		return nil
	}
	rule, err := s.folderRule(ctx, u.ID)
	if err != nil {
		return err
	}
	if rule == orgpolicy.E2EERequired {
		return ErrE2EERequired
	}
	return nil
}

// checkBornE2EE checks that a folder may be made end to end at l: one's
// own files, not inside another end-to-end folder (inside one, names are
// the browser's and the folder is end to end already).
func (s *Service) checkBornE2EE(ctx context.Context, u User, l loc) error {
	if u.Guest || u.scope != nil || l.m.kind != MountHome || l.m.point != "" || l.m.root != "" {
		return ErrCryptNotHere
	}
	ms, err := markersOf(ctx, store.New(s.pool), l.m.key)
	if err != nil {
		return err
	}
	if nearest(ms, l.inner, CryptE2EE, true) != nil {
		return ErrCryptInside
	}
	return nil
}
