package shares

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"path"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/orgpolicy"
)

// Public links: a visitor with the token sees the shared item alone, at
// "/", through a scoped user that acts as the share's owner (so uploads to
// a drop folder land in the owner's files, counted against their quota).

// Link refusals.
var (
	ErrLinkGone       = fault.New(404, "link_not_found", "This link does not exist or has expired")
	ErrLinkUsedUp     = fault.New(410, "link_used_up", "This link was downloaded as often as allowed")
	ErrPasswordNeeded = fault.New(401, "password_required", "Password needed")
	ErrWrongPassword  = fault.New(403, "wrong_password", "Wrong password")
	ErrNoDownload     = fault.New(403, "download_hidden", "Downloading is switched off for this link")
)

// Link is an opened public share.
type Link struct {
	Share store.Share
	// User is the scoped user who sees the item at "/".
	User files.User
	// Root is the shared item itself.
	Root files.Node
	// Owner names who shared it.
	Owner string
	// Policy is its maker's sharing policy now: whether what the link
	// shows is watermarked (orgpolicy.Sharing.WatermarkLinks, O5).
	Policy orgpolicy.Sharing
	// Notes says the shared folder is a notebook or a section of one
	// ("notebook", "section"; "" for anything else): the link's page
	// shows it as notes, view only (notebooklinks.go).
	Notes string
}

// Perm is what the link allows.
func (l *Link) Perm() files.Perm { return files.Perm(l.Share.Permissions) }

// DropOnly: visitors may upload but see nothing.
func (l *Link) DropOnly() bool { return l.Perm() == files.PermCreate }

// StoredBytesRefused says the link's files are not handed out as they are
// stored: downloading is switched off for it, or its maker's policy
// watermarks what links show. Public WebDAV has only the stored bytes to
// give (a client compares them with the file's version), so it refuses
// GET for such a link. A federated share is no link: neither applies.
func (l *Link) StoredBytesRefused() bool {
	return isLink(l.Share.ShareType) && (l.Share.HideDownload || l.Policy.WatermarkLinks)
}

// Counted says whether downloads through it count (CountDownload): a
// link's and a mailed link's do, a federated share's do not.
func (l *Link) Counted() bool { return isLink(l.Share.ShareType) }

// Limited says the link allows a number of downloads. One is then always
// the whole file, whatever part (Range) was asked for: in parts, a file
// could be fetched without any part being the download that counts.
func (l *Link) Limited() bool { return l.Counted() && l.Share.DownloadLimit != nil }

// deriveKey makes a purpose-bound key from the master key.
func deriveKey(master []byte, purpose string) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte(purpose))
	return m.Sum(nil)
}

// LinkCookie is the cookie that remembers a link's password was given.
func LinkCookie(token string) string { return "hearth_link_" + token }

// cookieValue proves the password of this share, as it is now: changing
// the password makes old cookies worthless.
func (s *Service) cookieValue(sh store.Share) string {
	m := hmac.New(sha256.New, s.linkKey)
	m.Write([]byte(*sh.Token))
	m.Write([]byte{0})
	if sh.PasswordHash != nil {
		m.Write([]byte(*sh.PasswordHash))
	}
	return hex.EncodeToString(m.Sum(nil))
}

// lookup finds a live link or mail share by its token.
func (s *Service) lookup(ctx context.Context, token string) (store.Share, error) {
	if len(token) < 8 || len(token) > 64 {
		return store.Share{}, ErrLinkGone
	}
	sh, err := store.New(s.pool).GetShareByToken(ctx, &token)
	if db.NotFound(err) {
		return store.Share{}, ErrLinkGone
	}
	if err != nil {
		return store.Share{}, err
	}
	if sh.ExpiresAt != nil && time.Now().After(*sh.ExpiresAt) {
		return store.Share{}, ErrLinkGone
	}
	// Its maker's sharing policy now (policy.go): a link it no longer
	// allows is gone, alike.
	if ok, err := s.linkWorks(ctx, sh); err != nil || !ok {
		if err != nil {
			return store.Share{}, err
		}
		return store.Share{}, ErrLinkGone
	}
	return sh, nil
}

// Peek tells about a link before its password: whether one is needed. It
// gives away nothing else.
func (s *Service) Peek(ctx context.Context, token string) (needsPassword bool, err error) {
	sh, err := s.lookup(ctx, token)
	if err != nil || (sh.ShareType != TypeLink && sh.ShareType != TypeEmail) {
		return false, ErrLinkGone
	}
	return sh.PasswordHash != nil, nil
}

// OpenLink opens a link for a visitor; cookie is the value of LinkCookie
// they hold, if any.
func (s *Service) OpenLink(ctx context.Context, token, cookie string) (*Link, error) {
	sh, err := s.lookup(ctx, token)
	if err != nil {
		return nil, err
	}
	if sh.ShareType != TypeLink && sh.ShareType != TypeEmail {
		return nil, ErrLinkGone
	}
	if sh.PasswordHash != nil && !hmac.Equal([]byte(cookie), []byte(s.cookieValue(sh))) {
		return nil, ErrPasswordNeeded
	}
	return s.open(ctx, sh)
}

// OpenByID opens a link by its id, for a document opened through it
// earlier (internal/office checks every request of the editor again): the
// link must still exist, be a link and be live. Its password was given
// when the document was opened: mark is its PasswordMark then, and one set
// or changed since ends what was opened before it ("" asks nothing).
func (s *Service) OpenByID(ctx context.Context, id int64, mark string) (*Link, error) {
	sh, err := store.New(s.pool).GetShare(ctx, id)
	if db.NotFound(err) {
		return nil, ErrLinkGone
	}
	if err != nil {
		return nil, err
	}
	if sh.ShareType != TypeLink && sh.ShareType != TypeEmail || sh.ExpiresAt != nil && time.Now().After(*sh.ExpiresAt) {
		return nil, ErrLinkGone
	}
	if ok, err := s.linkWorks(ctx, sh); err != nil || !ok {
		if err != nil {
			return nil, err
		}
		return nil, ErrLinkGone
	}
	if sh.PasswordHash != nil && mark != "" && mark != PasswordMark(sh) {
		return nil, ErrPasswordNeeded
	}
	return s.open(ctx, sh)
}

// PasswordMark tells one password of a link from the next, and from none.
func PasswordMark(sh store.Share) string {
	if sh.PasswordHash == nil {
		return "none"
	}
	return hashText(*sh.PasswordHash)
}

// open makes the scoped user of a share.
func (s *Service) open(ctx context.Context, sh store.Share) (*Link, error) {
	if sh.DownloadLimit != nil && sh.DownloadCount >= *sh.DownloadLimit {
		return nil, ErrLinkUsedUp
	}
	owner, err := store.New(s.pool).GetUser(ctx, sh.OwnerID)
	if err != nil || owner.DisabledAt != nil {
		return nil, ErrLinkGone
	}
	// A link, as every share, is its maker's word: it opens only while the
	// maker can still reach the item and may still share it, and gives no
	// more than the maker holds now (files.Standing). A link made on a
	// share that has since been taken back or narrowed, or on a file moved
	// out of it, ends with it.
	maker := files.User{ID: owner.ID, Username: owner.Username}
	perm, err := s.files.ShareRights(ctx, sh.ID)
	if err != nil || !worth(perm) {
		return nil, ErrLinkGone
	}
	// What the shared folder is to Notes, read once: its stored name
	// (the maker may see it under another), and whether it is a notebook
	// or a section.
	entry, err := store.New(s.pool).GetEntryByID(ctx, sh.FileID)
	if err != nil {
		return nil, ErrLinkGone
	}
	kind := notes.FolderKind(entry.StorageKey, entry.Path, entry.IsDir)
	// A link to a notebook or a section views only (notebooklinks.go),
	// whatever its row says (a folder moved into /Notebooks with its
	// link); one that could only upload shows nothing.
	if isLink(sh.ShareType) && kind != "" && perm != files.PermRead {
		if !perm.Has(files.PermRead) {
			return nil, ErrLinkGone
		}
		perm = files.PermRead
	}
	sh.Permissions = int32(perm)
	u, root, err := s.files.ScopedUser(ctx, maker, sh.FileID, perm)
	if err != nil {
		return nil, ErrLinkGone
	}
	root.Name = entry.Name
	name := owner.DisplayName
	if name == "" {
		name = owner.Username
	}
	// The maker's policy was read for linkWorks a moment ago: this is
	// the cache's memory, no statement.
	pol, err := s.sharingOf(ctx, sh.OwnerID)
	if err != nil {
		return nil, err
	}
	return &Link{Share: sh, User: u, Root: root, Owner: name, Policy: pol, Notes: kind}, nil
}

// Unlock checks a link's password and returns the cookie value that
// remembers it. Wrong passwords are counted per link and visitor's
// network, by sign-in's ladder (internal/auth/tries, BeginLink), so a
// stranger's wrong tries never lock out the people the link was sent to.
func (s *Service) Unlock(ctx context.Context, ip netip.Addr, token, password string) (string, error) {
	sh, err := s.lookup(ctx, token)
	if err != nil || (sh.ShareType != TypeLink && sh.ShareType != TypeEmail) {
		return "", ErrLinkGone
	}
	if sh.PasswordHash == nil {
		return s.cookieValue(sh), nil
	}
	try, err := s.tries.BeginLink(ctx, token, ip)
	if err != nil {
		return "", err
	}
	ok, _, err := s.hasher.Verify(password, *sh.PasswordHash)
	if err != nil {
		try.Void(ctx)
		return "", err
	}
	if !ok {
		return "", try.Wrong(ctx, ErrWrongPassword)
	}
	try.Right(ctx)
	return s.cookieValue(sh), nil
}

// CountDownload counts one full download of a link, refusing once its
// limit is reached; a link without a limit counts too (shown to the owner).
// The last one allowed ends the link, for a document open through it too.
func (s *Service) CountDownload(ctx context.Context, l *Link) error {
	n, err := store.New(s.pool).CountDownload(ctx, l.Share.ID)
	if db.NotFound(err) {
		return ErrLinkUsedUp
	}
	if err == nil && l.Share.DownloadLimit != nil && n >= *l.Share.DownloadLimit {
		s.ended(l.Share)
	}
	return err
}

// DropName picks where an upload through a link goes: in folder dir of the
// shared folder ("/" for its top), under the visitor's own name, with
// " (2)", " (3)"... when it is taken (a visitor never overwrites or even
// learns what is there). Only the last part of name counts: a name never
// chooses the folder.
func (s *Service) DropName(ctx context.Context, l *Link, dir, name string) (string, error) {
	name = strings.TrimSpace(path.Base("/" + name))
	if name == "/" || name == "." || name == "" || len(name) > 250 {
		return "", files.ErrInvalid
	}
	dir, err := files.CleanUserPath(dir)
	if err != nil {
		return "", err
	}
	if dir != "/" {
		// A folder of the shared folder, as the visitor sees it.
		switch n, err := s.files.Stat(ctx, l.User, dir); {
		case err != nil:
			return "", err
		case !n.IsDir:
			return "", files.ErrNotDir
		}
	}
	free, err := s.files.FreeName(ctx, l.User, dir, name)
	if err != nil {
		return "", err
	}
	return path.Join(dir, free), nil
}

// davCache remembers, for a few minutes, the link passwords a WebDAV
// client gave correctly: a client sends them on every request, and argon2
// on each would cost 60 ms and 64 MiB a time.
type davEntry struct {
	cookie  string
	expires time.Time
}

// OpenDAV opens a link, mail or federated share for public WebDAV
// (internal/webdav.LinkOpener). A federated share's token is its shared
// secret and has no password. The link comes back whole: WebDAV honours
// its download limit and what it refuses (StoredBytesRefused) as the
// link's page does.
func (s *Service) OpenDAV(ctx context.Context, ip netip.Addr, token, password string) (*Link, error) {
	sh, err := s.lookup(ctx, token)
	if err != nil {
		return nil, err
	}
	switch sh.ShareType {
	case TypeLink, TypeEmail, TypeRemote:
	default:
		return nil, ErrLinkGone
	}
	if sh.PasswordHash != nil {
		key := token + "\x00" + hashText(password)
		want := s.cookieValue(sh)
		s.davMu.Lock()
		e, ok := s.davOK[key]
		s.davMu.Unlock()
		if !ok || e.cookie != want || time.Now().After(e.expires) {
			got, err := s.Unlock(ctx, ip, token, password)
			if err != nil {
				return nil, err
			}
			s.davMu.Lock()
			if len(s.davOK) > 10000 {
				s.davOK = map[string]davEntry{}
			}
			s.davOK[key] = davEntry{cookie: got, expires: time.Now().Add(5 * time.Minute)}
			s.davMu.Unlock()
		}
	}
	return s.open(ctx, sh)
}

func hashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
